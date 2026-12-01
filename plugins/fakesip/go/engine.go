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
	mu       sync.Mutex
	cfg      Config
	cap      *Capture
	flow     *FlowTable
	provider *PayloadProvider
	running  bool
	lastErr  string
	log      *RingLog

	seen     atomic.Uint64
	udp      atomic.Uint64
	injected atomic.Uint64
	errs     atomic.Uint64

	stopCh chan struct{}
	wg     sync.WaitGroup
}

func NewEngine(cfg Config, log *RingLog) *Engine {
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
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.running {
		return nil
	}
	cfg := e.cfg
	p, err := NewPayloadProvider(cfg)
	if err != nil {
		e.lastErr = err.Error()
		return err
	}
	c := NewCapture(e.handle)
	if err := c.Open(cfg.Interfaces); err != nil {
		e.lastErr = err.Error()
		return err
	}
	e.provider = p
	e.flow = NewFlowTable(cfg.MaxPackets)
	e.cap = c
	e.stopCh = make(chan struct{})
	e.running = true
	e.lastErr = ""
	e.log.Infof("引擎启动: ifaces=%v dir=%s ipv4=%v ipv6=%v ttl=%d repeat=%d max_packets=%d",
		cfg.Interfaces, cfg.Direction, cfg.IPv4, cfg.IPv6, cfg.TTL, cfg.Repeat, cfg.MaxPackets)
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		c.Run()
	}()
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-e.stopCh:
				return
			case <-t.C:
				if e.flow != nil {
					e.flow.GC()
				}
			}
		}
	}()
	return nil
}

func (e *Engine) Stop() {
	e.mu.Lock()
	if !e.running {
		e.mu.Unlock()
		return
	}
	e.running = false
	close(e.stopCh)
	if e.cap != nil {
		e.cap.Close()
	}
	e.mu.Unlock()
	e.wg.Wait()
	e.log.Infof("引擎停止")
}

// Reload 保存新配置后热重载（重启抓包 socket，不重启进程）。
func (e *Engine) Reload(cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	e.Stop()
	e.mu.Lock()
	e.cfg = cfg
	e.mu.Unlock()
	if cfg.Enabled {
		return e.Start()
	}
	return nil
}

func (e *Engine) handle(frame []byte, pkttype uint8, ifindex int) {
	e.seen.Add(1)
	e.mu.Lock()
	cfg, cap, flow, provider := e.cfg, e.cap, e.flow, e.provider
	e.mu.Unlock()
	if !cfg.Enabled || cap == nil || flow == nil || provider == nil {
		return
	}

	p, err := ParseFrame(frame, cfg.IPv4, cfg.IPv6)
	if err != nil {
		return // 非 IP / 非 UDP / 未启用的协议族，静默跳过
	}
	e.udp.Add(1)

	// 上游只处理 PACKET_HOST(入站) / PACKET_OUTGOING(出站)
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

	// 对齐上游 nft 排除规则：入站看源、出站看目的
	if inbound && IsExcluded(p.SrcIP) {
		return
	}
	if !inbound && IsExcluded(p.DstIP) {
		return
	}

	// 跳过自己注入的包：低 TTL + payload 与我们生成的任一份完全一致
	if p.TTL == uint8(cfg.TTL) && provider.IsOurs(p.Payload) {
		return
	}

	if !flow.Allow(p) {
		return
	}

	payload := provider.Next()
	fake, err := BuildFrame(p, payload, uint8(cfg.TTL), inbound /* 入站注入反向包 */)
	if err != nil {
		e.errs.Add(1)
		e.log.Debugf("构造注入包失败: %v", err)
		return
	}
	for i := 0; i < cfg.Repeat; i++ {
		if err := cap.Send(fake, ifindex); err != nil {
			e.errs.Add(1)
			e.log.Debugf("发送注入包失败: %v", err)
			continue
		}
		e.injected.Add(1)
	}
	e.log.Debugf("FAKE %s:%d -> %s:%d ttl=%d x%d",
		p.SrcIP, p.SrcPort, p.DstIP, p.DstPort, cfg.TTL, cfg.Repeat)
}

func (e *Engine) Status() map[string]any {
	e.mu.Lock()
	cfg, running, lastErr := e.cfg, e.running, e.lastErr
	e.mu.Unlock()
	flows := 0
	if e.flow != nil {
		flows = e.flow.Len()
	}
	return map[string]any{
		"running":      running,
		"enabled":      cfg.Enabled,
		"version":      Version,
		"interfaces":   cfg.Interfaces,
		"direction":    cfg.Direction,
		"ipv4":         cfg.IPv4,
		"ipv6":         cfg.IPv6,
		"ttl":          cfg.TTL,
		"repeat":       cfg.Repeat,
		"max_packets":  cfg.MaxPackets,
		"last_error":   lastErr,
		"packets_seen": e.seen.Load(),
		"udp_packets":  e.udp.Load(),
		"injected":     e.injected.Load(),
		"errors":       e.errs.Load(),
		"flows":        flows,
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
