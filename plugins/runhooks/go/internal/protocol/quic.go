package protocol

// QUIC/HTTP3 可插拔解密接入点：QUIC 跑在 UDP + TLS1.3 + 连接 ID 上，
// 常规 HTTP MITM 覆盖不到。这里定义标准 QUICHandler 接口与注册表，
// 任何基于 quic-go/自研 TLS1.3 的 QUIC MITM 实现只需 Register 即可接管 UDP/443；
// 未注册处理器时按 QUICPolicy.Block 丢弃首包逼客户端回退 TCP/TLS。

import (
	"context"
	"net"
	"sync"
)

type QUICHandler interface {
	Name() string
	Enabled() bool
	SetEnabled(bool)
	// Match 按目标主机（可为空，表示 UDP/443 泛匹配）与端口决定是否接管。
	Match(host string, port int) bool
	// OnPacket 接管单个 QUIC 数据报，实现可解密、转发、重签与记账。
	OnPacket(ctx context.Context, pc net.PacketConn, from net.Addr, packet []byte, dst string) error
}

type QUICStat struct {
	Name  string `json:"name"`
	Hits  uint64 `json:"hits"`
	Errs  uint64 `json:"errors"`
}

type QUICRegistry struct {
	mu       sync.RWMutex
	handlers []QUICHandler
	stats    map[string]*QUICStat
}

func NewQUICRegistry() *QUICRegistry {
	return &QUICRegistry{stats: map[string]*QUICStat{}}
}

func (r *QUICRegistry) Register(h QUICHandler) {
	if h == nil { return }
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, old := range r.handlers {
		if old.Name() == h.Name() { r.handlers[i] = h; return }
	}
	r.handlers = append(r.handlers, h)
}

func (r *QUICRegistry) SetEnabled(name string, v bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, h := range r.handlers {
		if h.Name() == name { h.SetEnabled(v); return true }
	}
	return false
}

func (r *QUICRegistry) Match(host string, port int) QUICHandler {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, h := range r.handlers {
		if h.Enabled() && h.Match(host, port) { return h }
	}
	return nil
}

func (r *QUICRegistry) Record(name string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.stats[name]
	if st == nil { st = &QUICStat{Name: name}; r.stats[name] = st }
	if err != nil { st.Errs++ } else { st.Hits++ }
}

func (r *QUICRegistry) Stats() []QUICStat {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]QUICStat, 0, len(r.stats))
	for _, st := range r.stats { out = append(out, *st) }
	return out
}
