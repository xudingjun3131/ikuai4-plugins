package main

// 引擎：抓包 → 解析 → 过滤 → 每流前 N 包 → 注入低 TTL SIP INVITE 伪装包。
// 语义对齐上游 src/rawsend.c fs_rawsend_handle()，差异见 README「与上游差异」。

import (
	"bytes"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

type Engine struct {
	lifecycle sync.Mutex
	mu        sync.Mutex
	cfg       Config
	cap       *Capture
	flow      *FlowTable
	provider  *PayloadProvider
	running   bool
	lastErr   string
	log       *RingLog

	seen     atomic.Uint64
	udp      atomic.Uint64
	injected atomic.Uint64
	errs     atomic.Uint64

	stopCh chan struct{}
	wg     sync.WaitGroup
}

func NewEngine(cfg Config, log *RingLog) *Engine {
	log.SetLevel(cfg.LogLevel)
	return &Engine{cfg: cfg, log: log}
}

func (e *Engine) Running() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running
}

func (e *Engine) Config() Config {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg
}

func (e *Engine) Start() error {
	e.lifecycle.Lock()
	defer e.lifecycle.Unlock()
	return e.start()
}

// start 启动数据面；调用方必须持有 e.lifecycle。
func (e *Engine) start() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.running {
		return nil
	}
	cfg := e.cfg
	e.log.SetLevel(cfg.LogLevel)
	p, err := NewPayloadProvider(cfg)
	if err != nil {
		e.running = false
		e.lastErr = err.Error()
		return err
	}
	c := NewCapture(e.handle)
	c.setErrorHandler(func(err error) {
		e.onCaptureError(c, err)
	})
	if err := c.Open(cfg.Interfaces); err != nil {
		e.running = false
		e.lastErr = err.Error()
		return err
	}
	flow := NewFlowTable(cfg.MaxPackets)
	stopCh := make(chan struct{})
	e.provider = p
	e.flow = flow
	e.cap = c
	e.stopCh = stopCh
	e.running = true
	e.lastErr = ""
	e.log.Infof("引擎启动: ifaces=%v dir=%s ipv4=%v ipv6=%v ttl=%d repeat=%d max_packets=%d exclude_ports=%v",
		cfg.Interfaces, cfg.Direction, cfg.IPv4, cfg.IPv6, cfg.TTL, cfg.Repeat, cfg.MaxPackets, cfg.ExcludePorts)
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		e.captureDone(c, c.Run())
	}()
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-t.C:
				flow.GC()
			}
		}
	}()
	return nil
}

func (e *Engine) onCaptureError(c *Capture, err error) {
	e.errs.Add(1)
	e.mu.Lock()
	if e.cap == c {
		e.lastErr = err.Error()
	}
	e.mu.Unlock()
	e.log.Warnf("抓包运行异常: %v", err)
}

func (e *Engine) captureDone(c *Capture, err error) {
	e.mu.Lock()
	if e.cap != c || !e.running {
		e.mu.Unlock()
		return
	}
	e.running = false
	close(e.stopCh)
	if err == nil {
		err = fmt.Errorf("抓包数据面已退出")
	}
	e.lastErr = err.Error()
	e.mu.Unlock()
	e.log.Warnf("引擎数据面停止: %v", err)
}

func (e *Engine) Stop() {
	e.lifecycle.Lock()
	defer e.lifecycle.Unlock()
	e.stop()
}

// stop 停止数据面并等待收包与 GC goroutine 退出；调用方必须持有 e.lifecycle。
func (e *Engine) stop() {
	e.mu.Lock()
	c := e.cap
	stopCh := e.stopCh
	wasActive := c != nil
	if e.running && stopCh != nil {
		close(stopCh)
	}
	e.running = false
	e.mu.Unlock()

	if c != nil {
		c.Close()
	}
	e.wg.Wait()
	if !wasActive {
		return
	}
	e.mu.Lock()
	if e.cap == c {
		e.cap = nil
		e.stopCh = nil
	}
	e.mu.Unlock()
	e.log.Infof("引擎停止")
}

// Reload 保存新配置后热重载（重启抓包 socket，不重启进程）。
func (e *Engine) Reload(cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	e.lifecycle.Lock()
	defer e.lifecycle.Unlock()
	e.stop()
	e.mu.Lock()
	e.cfg = cfg
	e.mu.Unlock()
	e.log.SetLevel(cfg.LogLevel)
	if cfg.Enabled {
		return e.start()
	}
	return nil
}

func (e *Engine) runtimeError(format string, args ...any) {
	err := fmt.Errorf(format, args...)
	e.errs.Add(1)
	e.mu.Lock()
	e.lastErr = err.Error()
	e.mu.Unlock()
	e.log.Warnf("%v", err)
}

func (e *Engine) handle(frame []byte, pkttype uint8, ifindex int) {
	e.seen.Add(1)
	e.mu.Lock()
	cfg, cap, flow, provider, running := e.cfg, e.cap, e.flow, e.provider, e.running
	e.mu.Unlock()
	if !running || !cfg.Enabled || cap == nil || flow == nil || provider == nil {
		return
	}

	p, err := ParseFrame(frame, cfg.IPv4, cfg.IPv6)
	if err != nil {
		return // 非 IP / 非 UDP / 未启用的协议族及畸形报文不触发注入。
	}
	e.udp.Add(1)

	// [quic-split 1.0.7.8] 排除端口（如 UDP/443 留给 NetLoom QUIC 降级）不触发注入。
	if cfg.PortExcluded(p.SrcPort, p.DstPort) {
		return
	}

	// 上游只处理 PACKET_HOST(入站) / PACKET_OUTGOING(出站)。
	var inbound bool
	switch pkttype {
	case packetHost:
		inbound = true
	case packetOutgoing:
		inbound = false
	default:
		return
	}
	if cfg.Direction == "inbound" && !inbound {
		return
	}
	if cfg.Direction == "outbound" && inbound {
		return
	}

	// 对齐上游 nft 排除规则：入站看源、出站看目的。
	if inbound && IsExcluded(p.SrcIP) {
		return
	}
	if !inbound && IsExcluded(p.DstIP) {
		return
	}

	// 跳过自己注入的包：低 TTL + payload 与我们生成的任一份完全一致。
	if p.TTL == uint8(cfg.TTL) && provider.IsOurs(p.Payload) {
		return
	}

	p.IfIndex = ifindex
	if !flow.Allow(p) {
		return
	}

	payload := provider.Next()
	fake, err := BuildFrame(p, payload, uint8(cfg.TTL), inbound /* 入站注入反向包 */)
	if err != nil {
		e.runtimeError("构造注入包失败: %v", err)
		return
	}
	for i := 0; i < cfg.Repeat; i++ {
		if err := cap.Send(fake, ifindex); err != nil {
			e.runtimeError("发送注入包失败(ifindex=%d): %v", ifindex, err)
			continue
		}
		e.injected.Add(1)
	}
	e.log.Debugf("FAKE %s:%d -> %s:%d ttl=%d x%d",
		p.SrcIP, p.SrcPort, p.DstIP, p.DstPort, cfg.TTL, cfg.Repeat)
}

func (e *Engine) Status() map[string]any {
	e.mu.Lock()
	cfg, running, lastErr, flow := e.cfg, e.running, e.lastErr, e.flow
	e.mu.Unlock()
	flows := 0
	if flow != nil {
		flows = flow.Len()
	}
	return map[string]any{
		"running":       running,
		"enabled":       cfg.Enabled,
		"version":       Version,
		"interfaces":    cfg.Interfaces,
		"direction":     cfg.Direction,
		"ipv4":          cfg.IPv4,
		"ipv6":          cfg.IPv6,
		"ttl":           cfg.TTL,
		"repeat":        cfg.Repeat,
		"max_packets":   cfg.MaxPackets,
		"exclude_ports": cfg.ExcludePorts,
		"last_error":    lastErr,
		"packets_seen":  e.seen.Load(),
		"udp_packets":   e.udp.Load(),
		"injected":      e.injected.Load(),
		"errors":        e.errs.Load(),
		"flows":         flows,
	}
}

// IsOurs 判断 payload 是否由本引擎注入（用于跳过自造包，防止递归注入）。
func (p *PayloadProvider) IsOurs(b []byte) bool {
	for _, it := range p.items {
		if bytes.Equal(it, b) {
			return true
		}
	}
	return false
}

func (e *Engine) String() string {
	return fmt.Sprintf("running=%v seen=%d udp=%d injected=%d", e.Running(),
		e.seen.Load(), e.udp.Load(), e.injected.Load())
}
