package proxy

import (
	"bufio"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/elazarl/goproxy"

	"github.com/GitterBois/runhooks/internal/capture"
	"github.com/GitterBois/runhooks/internal/store"
)

// newOffPolicy 造一个带设备表的需求组策略(off 组 = 10.0.0.1 + youban.com)。
func newOffPolicy(t *testing.T) *capture.Policy {
	t.Helper()
	dir := t.TempDir()
	devicesPath := filepath.Join(dir, "devices.json")
	if err := os.WriteFile(devicesPath, []byte(`[{"ip":"10.0.0.1","mac":"aa:bb:cc:dd:ee:01"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := capture.NewPolicy(dir, devicesPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Set(capture.Config{Enabled: true, Groups: []capture.GroupCondition{
		{Devices: []capture.Device{{IP: "10.0.0.1"}}, DomainMode: "only", Domains: []string{"*.youban.com"}, CaptureMode: "off"},
		{Devices: []capture.Device{{IP: "10.0.0.1"}}, DomainMode: "only", Domains: []string{"record.com"}, CaptureMode: "proxy_record"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// [v1.7.2.24] 显式代理 CONNECT: 命中 off 组的 (客户端IP, 域名) 必须直连不 MITM。
func TestConnectDecisionGroupOffBypass(t *testing.T) {
	p := newOffPolicy(t)
	e := &Engine{sink: store.New(10), attributor: p}

	mkCtx := func(remoteAddr string) *goproxy.ProxyCtx {
		return &goproxy.ProxyCtx{Req: &http.Request{RemoteAddr: remoteAddr}}
	}
	// off 组设备 + off 组域名 → OkConnect(直连, 不解密)
	action, _ := e.connectDecision("xbluser.youban.com:443", mkCtx("10.0.0.1:5555"))
	if action != goproxy.OkConnect {
		t.Fatalf("off 组命中应直连不 MITM, got action=%v", action.Action)
	}
	// off 组设备 + 非 off 组域名 → 正常 MITM
	action, _ = e.connectDecision("record.com:443", mkCtx("10.0.0.1:5555"))
	if action.Action != goproxy.ConnectMitm {
		t.Fatalf("非 off 域名应正常 MITM, got action=%v", action.Action)
	}
	// 其他设备 + off 组域名 → 正常 MITM
	action, _ = e.connectDecision("xbluser.youban.com:443", mkCtx("10.0.0.9:5555"))
	if action.Action != goproxy.ConnectMitm {
		t.Fatalf("非 off 设备应正常 MITM, got action=%v", action.Action)
	}
}

// [v1.7.2.24] 没有 attributor 时行为不变(不因接口缺失而误伤普通连接)。
func TestConnectDecisionNoAttributor(t *testing.T) {
	e := &Engine{sink: store.New(10)}
	action, _ := e.connectDecision("xbluser.youban.com:443",
		&goproxy.ProxyCtx{Req: &http.Request{RemoteAddr: "10.0.0.1:5555"}})
	if action.Action != goproxy.ConnectMitm {
		t.Fatalf("无 attributor 时应正常 MITM, got action=%v", action.Action)
	}
}

// [v1.7.2.24] 明文 HTTP 的 Host 探测: 只看不消费, 命中 off 组时请求字节
// 必须原样留在缓冲区里(否则隧道直通会丢掉请求头)。
func TestPeekHostHeader(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"常规请求", "GET /a HTTP/1.1\r\nHost: xbluser.youban.com\r\nUser-Agent: curl\r\n\r\n", "xbluser.youban.com"},
		{"带端口", "GET /a HTTP/1.1\r\nHost: xbluser.youban.com:8080\r\n\r\n", "xbluser.youban.com"},
		{"大写头名", "GET /a HTTP/1.1\r\nhost: xbluser.youban.com\r\n\r\n", "xbluser.youban.com"},
		{"无 Host(HTTP/1.0)", "GET /a HTTP/1.0\r\nUser-Agent: curl\r\n\r\n", ""},
		{"头未读完", "GET /a HTTP/1.1\r\nHo", ""},
	}
	for _, c := range cases {
		br := bufio.NewReaderSize(strings.NewReader(c.raw), 32*1024)
		got := peekHostHeader(br)
		if got != c.want {
			t.Errorf("%s: peekHostHeader = %q, want %q", c.name, got, c.want)
		}
		// 关键: Peek 不得消费字节 —— 缓冲里还留着原始请求
		rest, _ := br.Peek(br.Buffered())
		if !strings.HasPrefix(c.raw, string(rest)) {
			t.Errorf("%s: peek 消费了字节, 隧道直通会丢请求头", c.name)
		}
	}
}

// [v1.7.2.24] 请求头分片到达(真实客户端常把请求行与头分开发): Peek 循环要
// 能等到 Host 出现, 且全程不消费字节。
func TestPeekHostHeaderFragmented(t *testing.T) {
	pr, pw := io.Pipe()
	br := bufio.NewReaderSize(pr, 32*1024)
	go func() {
		_, _ = pw.Write([]byte("GET /a HTTP/1.1\r\n"))
		time.Sleep(30 * time.Millisecond)
		_, _ = pw.Write([]byte("Host: xbluser.youban.com\r\n"))
		time.Sleep(30 * time.Millisecond)
		_, _ = pw.Write([]byte("User-Agent: curl\r\n\r\n"))
		_ = pw.Close()
	}()
	got := peekHostHeader(br)
	if got != "xbluser.youban.com" {
		t.Fatalf("分片到达时 peekHostHeader = %q, want xbluser.youban.com", got)
	}
	// 字节仍未被消费: 后续 http.ReadRequest 必须能读回完整请求
	rest, _ := br.Peek(br.Buffered())
	if !strings.HasPrefix(string(rest), "GET /a HTTP/1.1\r\nHost: xbluser.youban.com") {
		t.Fatalf("peek 消费了字节, 隧道直通会丢请求头; rest=%q", string(rest))
	}
}

// [v1.7.2.24] hostOnly: 去掉端口/IPv6 方括号。
func TestHostOnly(t *testing.T) {
	cases := map[string]string{
		"10.0.0.1:5555":     "10.0.0.1",
		"10.0.0.1":          "10.0.0.1",
		"example.com:8080":  "example.com",
		"example.com":       "example.com",
		"[::1]:80":          "::1",
		"[2401:db8::1]:443": "2401:db8::1",
	}
	for in, want := range cases {
		if got := hostOnly(in); got != want {
			t.Errorf("hostOnly(%q) = %q, want %q", in, got, want)
		}
	}
}
