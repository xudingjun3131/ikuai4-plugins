package protocol

// TCP/UDP 真实数据面：把 StreamRegistry / FrameRelay / QUIC 接入点接到透明代理监听，
// 默认不启用，按需通过 /api/protocol/dataplane 开启，不影响现有 HTTP(S) 主链路。

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"

	"encoding/binary"
	"syscall"
	"unsafe"
)

// DataPlaneStats 数据面运行统计。
type DataPlaneStats struct {
	Enabled     bool   `json:"enabled"`
	TCPListen   string `json:"tcpListen,omitempty"`
	UDPListen   string `json:"udpListen,omitempty"`
	TCPConns    uint64 `json:"tcpConns"`
	TCPPassthru uint64 `json:"tcpPassthru"`
	UDPPackets  uint64 `json:"udpPackets"`
	QUICHandled uint64 `json:"quicHandled"`
	QUICBlocked uint64 `json:"quicBlocked"`
	Errors      uint64 `json:"errors"`
	LastError   string `json:"lastError,omitempty"`
}

type DataPlane struct {
	mu       sync.Mutex
	dataDir  string
	Streams  *StreamRegistry
	QUIC     *QUICRegistry
	config   StreamConfig
	stats    DataPlaneStats
	tcpLn    net.Listener
	udpPc    net.PacketConn
	cancel   context.CancelFunc
}

func NewDataPlane(dataDir string, streams *StreamRegistry, quic *QUICRegistry) *DataPlane {
	dp := &DataPlane{dataDir: dataDir, Streams: streams, QUIC: quic}
	dp.config = LoadStreamConfig(dataDir)
	dp.stats.Enabled = dp.config.Enabled
	dp.stats.TCPListen = dp.config.TCPListen
	dp.stats.UDPListen = dp.config.UDPListen
	return dp
}

// Config 扩展 StreamConfig，增加 TCP/UDP 透明监听地址与开关。
type DataPlaneConfig struct {
	Enabled   bool   `json:"enabled"`
	TCPListen string `json:"tcpListen,omitempty"`
	UDPListen string `json:"udpListen,omitempty"`
	QUIC      QUICPolicy `json:"quic"`
	Upstreams map[string]string `json:"upstreams,omitempty"`
}

func (d *DataPlane) Config() DataPlaneConfig {
	d.mu.Lock()
	defer d.mu.Unlock()
	return DataPlaneConfig{
		Enabled: d.config.Enabled, TCPListen: d.config.TCPListen,
		UDPListen: d.config.UDPListen, QUIC: d.config.QUIC, Upstreams: d.config.Upstreams,
	}
}

func (d *DataPlane) Stats() DataPlaneStats {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stats
}

// SetConfig 热更新数据面配置；监听地址变化或开关切换时重启监听。
func (d *DataPlane) SetConfig(cfg DataPlaneConfig) error {
	d.mu.Lock()
	old := d.config
	newCfg := StreamConfig{
		Enabled: cfg.Enabled, TCPListen: cfg.TCPListen, UDPListen: cfg.UDPListen,
		QUIC: cfg.QUIC, Upstreams: cfg.Upstreams,
	}
	d.mu.Unlock()
	if err := SaveStreamConfig(d.dataDir, newCfg); err != nil {
		return err
	}
	d.mu.Lock()
	d.config = newCfg
	d.stats.Enabled = newCfg.Enabled
	d.stats.TCPListen = newCfg.TCPListen
	d.stats.UDPListen = newCfg.UDPListen
	d.mu.Unlock()
	needRestart := old.Enabled != newCfg.Enabled || old.TCPListen != newCfg.TCPListen || old.UDPListen != newCfg.UDPListen
	if needRestart {
		d.Stop()
		if newCfg.Enabled {
			return d.Start()
		}
	}
	return nil
}

// Start 按配置拉起 TCP/UDP 透明监听。
func (d *DataPlane) Start() error {
	cfg := d.Config()
	if !cfg.Enabled {
		return nil
	}
	d.mu.Lock()
	if d.tcpLn != nil || d.udpPc != nil {
		d.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	d.mu.Unlock()

	if cfg.TCPListen != "" {
		ln, err := net.Listen("tcp", cfg.TCPListen)
		if err != nil {
			d.recordErr(err)
			return fmt.Errorf("dataplane tcp listen %s: %w", cfg.TCPListen, err)
		}
		d.mu.Lock(); d.tcpLn = ln; d.mu.Unlock()
		go d.serveTCP(ctx, ln)
	}
	if cfg.UDPListen != "" {
		pc, err := net.ListenPacket("udp", cfg.UDPListen)
		if err != nil {
			d.recordErr(err)
			return fmt.Errorf("dataplane udp listen %s: %w", cfg.UDPListen, err)
		}
		d.mu.Lock(); d.udpPc = pc; d.mu.Unlock()
		go d.serveUDP(ctx, pc)
	}
	return nil
}

func (d *DataPlane) Stop() {
	d.mu.Lock()
	cancel := d.cancel
	ln, pc := d.tcpLn, d.udpPc
	d.cancel, d.tcpLn, d.udpPc = nil, nil, nil
	d.mu.Unlock()
	if cancel != nil { cancel() }
	if ln != nil { _ = ln.Close() }
	if pc != nil { _ = pc.Close() }
}

func (d *DataPlane) recordErr(err error) {
	if err == nil { return }
	d.mu.Lock()
	d.stats.Errors++
	d.stats.LastError = err.Error()
	d.mu.Unlock()
	log.Printf("protocol dataplane: %v", err)
}

// originalDst 读取 iptables REDIRECT / TPROXY 保存的原始目标地址（SO_ORIGINAL_DST=80）。
func originalDst(c net.Conn) (string, error) {
	tc, ok := c.(*net.TCPConn)
	if !ok {
		return "", errors.New("not tcp conn")
	}
	f, err := tc.File()
	if err != nil {
		return "", err
	}
	defer f.Close()
	var buf [16]byte // struct sockaddr_in
	size := uint32(len(buf))
	_, _, errno := syscall.Syscall6(syscall.SYS_GETSOCKOPT, f.Fd(), syscall.IPPROTO_IP, 80,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0)
	if errno != 0 {
		return "", errno
	}
	if buf[0] != 2 { // AF_INET
		return "", errors.New("unsupported sockaddr family")
	}
	port := binary.BigEndian.Uint16(buf[2:4])
	ip := net.IP(buf[4:8]).String()
	return net.JoinHostPort(ip, strconv.Itoa(int(port))), nil
}

func (d *DataPlane) serveTCP(ctx context.Context, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil { return }
			d.recordErr(err)
			continue
		}
		d.mu.Lock(); d.stats.TCPConns++; d.mu.Unlock()
		go d.handleTCP(ctx, conn)
	}
}

func (d *DataPlane) handleTCP(ctx context.Context, client net.Conn) {
	defer client.Close()
	upstream, err := originalDst(client)
	if err != nil || upstream == "" {
		atomic.AddUint64(&d.stats.TCPPassthru, 1)
		return
	}
	host, portStr, _ := net.SplitHostPort(upstream)
	port, _ := strconv.Atoi(portStr)
	if h := d.Streams.Match("tcp", host, port); h != nil {
		if err := h.OnStream(ctx, client, upstream); err == nil {
			d.Streams.Record(h.Name(), nil)
			return
		}
		d.Streams.Record(h.Name(), err)
	}
	// 默认透明转发（被动观测，不破坏现有链路）
	srv, err := net.DialTimeout("tcp", upstream, 8e9)
	if err != nil { d.recordErr(err); return }
	defer srv.Close()
	atomic.AddUint64(&d.stats.TCPPassthru, 1)
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(srv, client); done <- struct{}{} }()
	go func() { _, _ = io.Copy(client, srv); done <- struct{}{} }()
	select { case <-done: case <-ctx.Done(): }
}

func (d *DataPlane) serveUDP(ctx context.Context, pc net.PacketConn) {
	buf := make([]byte, 65535)
	for {
		n, addr, err := pc.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil { return }
			d.recordErr(err)
			continue
		}
		cfg := d.Config()
		d.mu.Lock(); d.stats.UDPPackets++; d.mu.Unlock()
		pkt := append([]byte(nil), buf[:n]...)
		go func() {
			if h := d.QUIC.Match("", 443); h != nil && cfg.QUIC.Intercept {
				if err := h.OnPacket(ctx, pc, addr, pkt, ""); err == nil {
					d.mu.Lock(); d.stats.QUICHandled++; d.mu.Unlock()
					d.QUIC.Record(h.Name(), nil)
					return
				}
				d.QUIC.Record(h.Name(), err)
			}
			if cfg.QUIC.ShouldBlockQUIC("", 443) {
				d.mu.Lock(); d.stats.QUICBlocked++; d.mu.Unlock()
				d.QUIC.Record("quic-block", nil)
				return
			}
		}()
	}
}

// EnsureDataDir 确保状态目录存在。
func EnsureDataDir(dir string) error { return os.MkdirAll(filepath.Join(dir, "protocol"), 0755) }
