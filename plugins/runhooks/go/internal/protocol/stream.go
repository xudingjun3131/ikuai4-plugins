package protocol

// TCP/UDP 流处理层：承接 HTTP 之外的私有长连接与 QUIC/HTTP3。
// 默认只提供框架与策略，不自动接管现有透明代理端口；按需配置启用，
// 避免影响现有 HTTP(S) 抓包主链路。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

type StreamHandler interface {
	Name() string
	Proto() string // tcp / udp
	Enabled() bool
	SetEnabled(bool)
	MatchHost(host string, port int) bool
	// OnStream 接管单条流；返回 error 表示未处理/失败，调用方回退默认转发。
	OnStream(ctx context.Context, client net.Conn, upstream string) error
}

type StreamStat struct {
	Name  string `json:"name"`
	Proto string `json:"proto"`
	Hits  uint64 `json:"hits"`
	Errs  uint64 `json:"errors"`
}

type StreamRegistry struct {
	mu       sync.RWMutex
	handlers []StreamHandler
	stats    map[string]*StreamStat
}

func NewStreamRegistry() *StreamRegistry {
	return &StreamRegistry{stats: map[string]*StreamStat{}}
}

func (r *StreamRegistry) Register(h StreamHandler) {
	if h == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, old := range r.handlers {
		if old.Name() == h.Name() {
			r.handlers[i] = h
			return
		}
	}
	r.handlers = append(r.handlers, h)
	r.stats[h.Name()] = &StreamStat{Name: h.Name(), Proto: h.Proto()}
}

func (r *StreamRegistry) SetEnabled(name string, v bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, h := range r.handlers {
		if h.Name() == name {
			h.SetEnabled(v)
			return true
		}
	}
	return false
}

func (r *StreamRegistry) Match(proto, host string, port int) StreamHandler {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, h := range r.handlers {
		if h.Enabled() && strings.EqualFold(h.Proto(), proto) && h.MatchHost(host, port) {
			return h
		}
	}
	return nil
}

func (r *StreamRegistry) Record(name string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.stats[name]
	if st == nil {
		st = &StreamStat{Name: name}
		r.stats[name] = st
	}
	atomic.AddUint64(&st.Hits, 1)
	if err != nil {
		atomic.AddUint64(&st.Errs, 1)
	}
}

func (r *StreamRegistry) Stats() []StreamStat {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]StreamStat, 0, len(r.stats))
	for _, st := range r.stats {
		out = append(out, *st)
	}
	return out
}

// FrameCodec 是私有 TCP 帧的解码/编码器，供 FrameRelay 使用。
type FrameCodec interface {
	Decode(r io.Reader) ([]byte, error)
	Encode(payload []byte) ([]byte, error)
}

// LengthPrefixCodec 适用于 [4字节大端长度][payload] 的私有 TCP 帧。
type LengthPrefixCodec struct {
	MaxFrame int
	Mutate   func([]byte) ([]byte, bool)
}

func (c *LengthPrefixCodec) Decode(r io.Reader) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := int(uint32(hdr[0])<<24 | uint32(hdr[1])<<16 | uint32(hdr[2])<<8 | uint32(hdr[3]))
	max := c.MaxFrame
	if max <= 0 {
		max = 1 << 20
	}
	if n <= 0 || n > max {
		return nil, fmt.Errorf("frame: invalid length %d", n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	if c.Mutate != nil {
		if out, changed := c.Mutate(payload); changed {
			return out, nil
		}
	}
	return payload, nil
}

func (c *LengthPrefixCodec) Encode(payload []byte) ([]byte, error) {
	if len(payload) == 0 || len(payload) > 1<<20 {
		return nil, errors.New("frame: invalid payload size")
	}
	out := make([]byte, 4+len(payload))
	out[0] = byte(len(payload) >> 24)
	out[1] = byte(len(payload) >> 16)
	out[2] = byte(len(payload) >> 8)
	out[3] = byte(len(payload))
	copy(out[4:], payload)
	return out, nil
}

// FrameRelay 在客户端与上游之间双向按帧转发并改写。
func FrameRelay(ctx context.Context, client, upstream net.Conn, codec FrameCodec) error {
	defer client.Close()
	defer upstream.Close()
	var wg sync.WaitGroup
	wg.Add(2)
	var firstErr error
	var once sync.Once
	copyFrames := func(dst, src net.Conn) {
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}
			payload, err := codec.Decode(src)
			if err != nil {
				once.Do(func() { firstErr = err })
				return
			}
			out, err := codec.Encode(payload)
			if err != nil {
				once.Do(func() { firstErr = err })
				return
			}
			if _, err := dst.Write(out); err != nil {
				once.Do(func() { firstErr = err })
				return
			}
		}
	}
	go copyFrames(upstream, client)
	go copyFrames(client, upstream)
	wg.Wait()
	return firstErr
}

// QUICPolicy 控制 UDP/443（QUIC/HTTP3）的处理策略。
type QUICPolicy struct {
	Enabled     bool `json:"enabled"`     // 是否启用 QUIC 管理
	Block       bool `json:"block"`       // 丢弃 UDP/443，逼客户端回退 TCP/TLS，使 MITM 可解密
	ListenAddr  string `json:"listenAddr,omitempty"` // 可选 UDP 接管监听地址
	Intercept   bool `json:"intercept"`   // 是否启用自定义 UDP 流处理器
}

type StreamConfig struct {
	Enabled   bool              `json:"enabled"`              // 是否启用 TCP/UDP 透明数据面
	TCPListen string            `json:"tcpListen,omitempty"`  // TCP 透明监听地址，如 0.0.0.0:18070
	UDPListen string            `json:"udpListen,omitempty"`  // UDP 透明监听地址，如 0.0.0.0:18071
	QUIC      QUICPolicy        `json:"quic"`
	Upstreams map[string]string `json:"upstreams,omitempty"` // "tcp:host:port" -> "host:port"
}

func LoadStreamConfig(dir string) StreamConfig {
	b, err := os.ReadFile(filepath.Join(dir, "stream.json"))
	if err != nil {
		return StreamConfig{}
	}
	var cfg StreamConfig
	_ = json.Unmarshal(b, &cfg)
	return cfg
}

func SaveStreamConfig(dir string, cfg StreamConfig) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "stream.json"), b, 0644)
}

// ShouldBlockQUIC 判断给定 UDP 目标是否应按策略阻断以回退 TCP。
func (p QUICPolicy) ShouldBlockQUIC(host string, port int) bool {
	return p.Enabled && p.Block && port == 443
}

// UDPProxy 是按需启用的 UDP 流接管入口（非默认开启）。
type UDPProxy struct {
	Addr   string
	Reg    *StreamRegistry
	Policy QUICPolicy
	mu     sync.Mutex
	conn   *net.UDPConn
	closed bool
}

func (u *UDPProxy) Start() error {
	if u.Addr == "" {
		return errors.New("udp: empty listen addr")
	}
	addr, err := net.ResolveUDPAddr("udp", u.Addr)
	if err != nil {
		return err
	}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		return err
	}
	u.mu.Lock()
	u.conn = conn
	u.closed = false
	u.mu.Unlock()
	go u.loop()
	return nil
}

func (u *UDPProxy) Stop() {
	u.mu.Lock()
	u.closed = true
	if u.conn != nil {
		_ = u.conn.Close()
	}
	u.mu.Unlock()
}

func (u *UDPProxy) loop() {
	buf := make([]byte, 65535)
	for {
		n, src, err := u.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		// 无目标信息时仅统计；按 QUIC 策略丢弃 UDP/443 首包，令客户端回退 TCP。
		if u.Policy.ShouldBlockQUIC("", 443) {
			u.Reg.Record("quic-block", nil)
			continue
		}
		if u.Policy.Intercept {
			// 自定义 UDP 流处理器可在此按源地址派生上游并注入。
			u.Reg.Record("udp-intercept", nil)
		}
		_, _ = n, src
	}
}
