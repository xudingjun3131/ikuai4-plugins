package proxy

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 本地 socks5 服务器桩: 模拟 OpenClash 的 socks5 入站, 握手后转发到真实目标,
// 并把客户端请求的目标地址记下来用于断言。
func startSocks5Stub(t *testing.T) (addr string, gotTarget chan string) {
	t.Helper()
	return startSocks5StubAt(t, "127.0.0.1:0")
}

func startSocks5StubAt(t *testing.T, addr string) (string, chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	gotTarget := make(chan string, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handleSocks5(c, gotTarget)
		}
	}()
	return ln.Addr().String(), gotTarget
}

func handleSocks5(c net.Conn, gotTarget chan string) {
	defer c.Close()
	br := bufio.NewReader(c)
	if _, err := br.ReadByte(); err != nil { // VER
		return
	}
	n, err := br.ReadByte() // NMETHODS
	if err != nil {
		return
	}
	if _, err := io.ReadFull(br, make([]byte, int(n))); err != nil {
		return
	}
	_, _ = c.Write([]byte{0x05, 0x00}) // 无认证
	hdr := make([]byte, 4)             // VER CMD RSV ATYP
	if _, err := io.ReadFull(br, hdr); err != nil {
		return
	}
	var host string
	switch hdr[3] {
	case 0x01:
		b := make([]byte, 4)
		_, _ = io.ReadFull(br, b)
		host = net.IP(b).String()
	case 0x03:
		l, _ := br.ReadByte()
		b := make([]byte, int(l))
		_, _ = io.ReadFull(br, b)
		host = string(b)
	case 0x04:
		b := make([]byte, 16)
		_, _ = io.ReadFull(br, b)
		host = net.IP(b).String()
	}
	pb := make([]byte, 2)
	_, _ = io.ReadFull(br, pb)
	target := net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(pb))))
	gotTarget <- target
	up, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		_, _ = c.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	defer up.Close()
	_, _ = c.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	go func() { _, _ = io.Copy(up, br) }()
	_, _ = io.Copy(c, up)
}

// echo 目标服务器
func startEcho(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(c, c); _ = c.Close() }()
		}
	}()
	return ln.Addr().String()
}

// [组合修复] bypass 经本机 socks5(OpenClash)出站: 数据真的通过 socks5 到达目标。
func TestDialBypassViaSocks5(t *testing.T) {
	echoAddr := startEcho(t)
	socksAddr, gotTarget := startSocks5Stub(t)
	d, _, err := socks5Dialer("socks5://" + socksAddr)
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{bypassDial: d}
	conn, err := e.dialBypass(echoAddr)
	if err != nil {
		t.Fatalf("经 socks5 出站失败: %v", err)
	}
	defer conn.Close()
	select {
	case tgt := <-gotTarget:
		if tgt != echoAddr {
			t.Errorf("socks5 收到的目标 = %s, want %s", tgt, echoAddr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("socks5 桩未收到连接")
	}
	// 数据通路
	msg := []byte("ping-through-openclash")
	if _, err := conn.Write(msg); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != string(msg) {
		t.Errorf("echo 返回 = %q, want %q", buf, msg)
	}
}

// [回退] 上游 socks5 拨号失败时回退引擎直连, 国内流量在代理不可用时仍可达。
func TestDialBypassFallbackDirect(t *testing.T) {
	echoAddr := startEcho(t)
	e := &Engine{bypassDial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		return nil, errors.New("socks5 上游不可用")
	}}
	conn, err := e.dialBypass(echoAddr)
	if err != nil {
		t.Fatalf("回退直连也失败: %v", err)
	}
	defer conn.Close()
	msg := []byte("direct-fallback")
	_, _ = conn.Write(msg)
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != string(msg) {
		t.Errorf("echo = %q, want %q", buf, msg)
	}
}

// [默认] 无 bypassDial 时直连(历史行为)。
func TestDialBypassNilDirect(t *testing.T) {
	echoAddr := startEcho(t)
	e := &Engine{}
	conn, err := e.dialBypass(echoAddr)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
}

// [解析] socks5 URL 带/不带认证都能构造拨号器。
func TestSocks5DialerParse(t *testing.T) {
	for _, raw := range []string{"socks5://127.0.0.1:7891", "socks5://user:pass@127.0.0.1:7891"} {
		if _, _, err := socks5Dialer(raw); err != nil {
			t.Errorf("%s: %v", raw, err)
		}
	}
}

// [探测] 上游端口不可达时不启用(返回 nil), 避免无代理环境每条 bypass 白等超时。
func TestDiscoverUnreachableDisabled(t *testing.T) {
	t.Setenv("RUNHOOKS_BYPASS_PROXY", "socks5://127.0.0.1:1") // 几乎不可达
	if d := DiscoverBypassUpstream(nil); d != nil {
		t.Error("不可达时应返回 nil(回退直连)")
	}
}

// [探测] 上游端口可达时启用。
func TestDiscoverReachableEnabled(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	t.Setenv("RUNHOOKS_BYPASS_PROXY", "socks5://"+ln.Addr().String())
	if d := DiscoverBypassUpstream(nil); d == nil {
		t.Error("端口可达时应启用 socks5 拨号器")
	}
}

// OpenClash 后启动时，订阅 client 必须从直连自动恢复到 SOCKS，而非启动时一次定死。
func TestUpstreamHTTPClientLateSocksRecovery(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	socksAddr := ln.Addr().String()
	_ = ln.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("subscription-ok"))
	}))
	defer origin.Close()
	t.Setenv("RUNHOOKS_BYPASS_PROXY", "socks5://"+socksAddr)
	client := NewUpstreamHTTPClient(4*time.Second, nil)
	// 初始 SOCKS 不存在，直连成功。
	resp, err := client.Get(origin.URL)
	if err != nil {
		t.Fatalf("初始直连失败: %v", err)
	}
	_ = resp.Body.Close()
	// OpenClash 后出现，超过短重探周期后必须实际经 SOCKS 到达同一源站。
	_, gotTarget := startSocks5StubAt(t, socksAddr)
	time.Sleep(2100 * time.Millisecond)
	resp, err = client.Get(origin.URL)
	if err != nil {
		t.Fatalf("SOCKS 恢复后的请求失败: %v", err)
	}
	_ = resp.Body.Close()
	select {
	case got := <-gotTarget:
		if got != origin.Listener.Addr().String() {
			t.Errorf("SOCKS target=%s want %s", got, origin.Listener.Addr())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OpenClash 后启动但请求仍未经过 SOCKS")
	}
}

// fake-ip 在 SOCKS 缺失/失败时必须明确失败，禁止回退 net.Dialer 直连。
func TestUpstreamHTTPClientFakeIPNoDirectFallback(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := ln.Addr().String()
	_ = ln.Close()
	t.Setenv("RUNHOOKS_BYPASS_PROXY", "socks5://"+dead)
	client := NewUpstreamHTTPClient(3*time.Second, nil)
	tr := client.Transport.(*http.Transport)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := tr.DialContext(ctx, "tcp", "198.18.0.8:443")
	if conn != nil {
		_ = conn.Close()
		t.Fatal("fake-ip 不应建立直连")
	}
	if err == nil || !strings.Contains(err.Error(), "direct fallback forbidden") {
		t.Fatalf("want explicit fake-ip direct rejection, got %v", err)
	}
}

// HTTP 域名必须原样交给 SOCKS(ATYP=DOMAIN)，不能先在 NetLoom 本地解析成 IP。
func TestUpstreamHTTPClientPreservesDomain(t *testing.T) {
	socksAddr, gotTarget := startSocks5Stub(t)
	t.Setenv("RUNHOOKS_BYPASS_PROXY", "socks5://"+socksAddr)
	client := NewUpstreamHTTPClient(time.Second, nil)
	tr := client.Transport.(*http.Transport)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		conn, err := tr.DialContext(ctx, "tcp", "subscription.invalid:80")
		if conn != nil {
			_ = conn.Close()
		}
		done <- err
	}()
	select {
	case got := <-gotTarget:
		if got != "subscription.invalid:80" {
			t.Errorf("SOCKS target=%q, 域名被提前解析或改写", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SOCKS 未收到域名目标")
	}
	cancel()
	<-done
}

// 代理 egress 不能为求订阅成功而关闭系统 TLS 校验。
func TestUpstreamHTTPClientKeepsTLSVerification(t *testing.T) {
	t.Setenv("RUNHOOKS_BYPASS_PROXY", "direct")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	client := NewUpstreamHTTPClient(2*time.Second, nil)
	resp, err := client.Get(srv.URL)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err == nil {
		t.Fatal("不可信测试 CA 必须仍校验失败")
	}
}
