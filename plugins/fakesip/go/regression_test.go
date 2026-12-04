package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestCaptureOpenMissingInterfaceDoesNotDeadlock(t *testing.T) {
	c := NewCapture(nil)
	done := make(chan error, 1)
	go func() {
		done <- c.Open([]string{"fakesip-no-such-interface"})
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("不存在的接口应返回错误")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Open 在不存在的接口上死锁")
	}
	c.Close()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closed || len(c.fds) != 0 {
		t.Fatalf("失败后未完整清理: closed=%v fds=%v", c.closed, c.fds)
	}
}

func TestCaptureOpenPartialFailureCleanup(t *testing.T) {
	for _, tc := range []struct {
		name  string
		names []string
	}{
		{name: "second open fails", names: []string{"eth0", "eth1"}},
		{name: "second lookup fails", names: []string{"eth0", "missing"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewCapture(nil)
			var opened, closed []int
			c.ops.lookup = func(name string) (int, error) {
				switch name {
				case "eth0":
					return 1, nil
				case "eth1":
					return 2, nil
				default:
					return 0, errors.New("interface not found")
				}
			}
			c.ops.open = func(idx int) (int, error) {
				if idx == 2 {
					return -1, errors.New("injected open failure")
				}
				opened = append(opened, idx)
				return 100 + idx, nil
			}
			c.ops.close = func(fd int) error {
				closed = append(closed, fd)
				return nil
			}
			if err := c.Open(tc.names); err == nil {
				t.Fatal("部分接口打开失败应返回错误")
			}
			if len(opened) != 1 || opened[0] != 1 {
				t.Fatalf("打开调用不符合预期: %v", opened)
			}
			if len(closed) != 1 || closed[0] != 101 {
				t.Fatalf("已打开 fd 未完整清理: %v", closed)
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			if !c.closed || len(c.fds) != 0 {
				t.Fatalf("失败后状态未复位: closed=%v fds=%v", c.closed, c.fds)
			}
		})
	}
}

func TestCaptureReceiveErrorDiagnostics(t *testing.T) {
	t.Run("ENOBUFS is diagnosed and receive stops after close", func(t *testing.T) {
		c := NewCapture(nil)
		c.ops.close = func(int) error { return nil }
		calls := 0
		c.ops.recv = func(int, []byte) (int, int, uint8, error) {
			calls++
			if calls == 1 {
				return 0, 0, 0, syscall.ENOBUFS
			}
			return 0, 0, 0, syscall.EBADF
		}
		var diagnostics []string
		c.setErrorHandler(func(err error) {
			diagnostics = append(diagnostics, err.Error())
			c.Close()
		})
		if err := c.receive(42); err != nil {
			t.Fatalf("Close 后的收包退出不应再报错: %v", err)
		}
		if len(diagnostics) != 1 || !strings.Contains(diagnostics[0], "ENOBUFS") ||
			!strings.Contains(diagnostics[0], "可能丢包") {
			t.Fatalf("ENOBUFS 缺少可诊断日志: %v", diagnostics)
		}
	})

	t.Run("fatal receive error is reported and closes capture", func(t *testing.T) {
		c := NewCapture(nil)
		c.ops.close = func(int) error { return nil }
		c.ops.recv = func(int, []byte) (int, int, uint8, error) {
			return 0, 0, 0, syscall.EBADF
		}
		var diagnostic error
		c.setErrorHandler(func(err error) { diagnostic = err })
		err := c.receive(7)
		if err == nil || diagnostic == nil || !strings.Contains(diagnostic.Error(), "收包异常") {
			t.Fatalf("致命收包错误未上报: run err=%v diagnostic=%v", err, diagnostic)
		}
		if !c.isClosed() {
			t.Fatal("致命收包错误后 Capture 未关闭")
		}
	})
}

func TestPayloadFileIsExclusive(t *testing.T) {
	custom := []byte{0x00, 0x01, 0xfe, 0xff, 'S', 'I', 'P'}
	path := filepath.Join(t.TempDir(), "payload.bin")
	if err := os.WriteFile(path, custom, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.PayloadFile = path
	cfg.SIPURI = "sip:alice@example.com"
	p, err := NewPayloadProvider(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.items) != 1 {
		t.Fatalf("自定义 payload 不应混入默认 SIP，items=%d", len(p.items))
	}
	for i := 0; i < 3; i++ {
		if got := p.Next(); !bytes.Equal(got, custom) {
			t.Fatalf("第 %d 次 Next 返回了其它内容: %q", i+1, got)
		}
	}
	if !p.IsOurs(custom) || p.IsOurs([]byte("INVITE sip:alice@example.com")) {
		t.Fatal("自定义 payload 的自造包识别不符合预期")
	}
}

func TestPayloadProviderNextConcurrent(t *testing.T) {
	p, err := NewPayloadProvider(DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	const goroutines = 16
	const iterations = 100
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				if len(p.Next()) == 0 {
					t.Error("Next 返回空 payload")
					return
				}
			}
		}()
	}
	wg.Wait()
	p.mu.Lock()
	idx := p.idx
	p.mu.Unlock()
	if idx != goroutines*iterations {
		t.Fatalf("Next 计数丢失: got=%d want=%d", idx, goroutines*iterations)
	}
}

func TestRingLogLevelFiltering(t *testing.T) {
	log := NewRingLog(10)
	log.Debugf("hidden-debug")
	log.Infof("visible-info")
	if got := log.Text(0); strings.Contains(got, "hidden-debug") || !strings.Contains(got, "visible-info") {
		t.Fatalf("默认 info 级别过滤错误: %q", got)
	}
	log.SetLevel("debug")
	log.Debugf("visible-debug")
	if got := log.Text(0); !strings.Contains(got, "[DEBUG] visible-debug") {
		t.Fatalf("debug 级别未记录 DEBUG: %q", got)
	}
	log.SetLevel("info")
	log.Debugf("hidden-again")
	if got := log.Text(0); strings.Contains(got, "hidden-again") {
		t.Fatalf("切回 info 后仍记录 DEBUG: %q", got)
	}

	cfg := DefaultConfig()
	cfg.Enabled = false
	cfg.LogLevel = "debug"
	NewEngine(cfg, log)
	log.Debugf("engine-config-debug")
	if got := log.Text(0); !strings.Contains(got, "engine-config-debug") {
		t.Fatal("Engine 未应用 config.log_level")
	}
}

func testRegressionIPv4Frame(t *testing.T, payload []byte) []byte {
	t.Helper()
	frame, err := buildIPv4(
		[6]byte{0, 1, 2, 3, 4, 5},
		[6]byte{6, 7, 8, 9, 10, 11},
		net.IPv4(203, 0, 113, 1).To4(),
		net.IPv4(198, 51, 100, 2).To4(),
		5060, 5061, 64, payload,
	)
	if err != nil {
		t.Fatal(err)
	}
	return frame
}

func TestParseIPv4RejectsInvalidLengthsAndNonFirstFragments(t *testing.T) {
	base := testRegressionIPv4Frame(t, []byte("payload"))
	tests := []struct {
		name   string
		mutate func([]byte)
	}{
		{name: "wrong version", mutate: func(f []byte) { f[14] = 0x65 }},
		{name: "total length below IP header", mutate: func(f []byte) {
			binary.BigEndian.PutUint16(f[16:18], 19)
		}},
		{name: "total length below UDP header", mutate: func(f []byte) {
			binary.BigEndian.PutUint16(f[16:18], 27)
		}},
		{name: "total length exceeds captured packet", mutate: func(f []byte) {
			binary.BigEndian.PutUint16(f[16:18], uint16(len(f)-14+1))
		}},
		{name: "non-first fragment", mutate: func(f []byte) {
			binary.BigEndian.PutUint16(f[20:22], 1)
		}},
		{name: "UDP length below header", mutate: func(f []byte) {
			binary.BigEndian.PutUint16(f[38:40], 7)
		}},
		{name: "UDP length exceeds IP payload", mutate: func(f []byte) {
			ipPayloadLen := int(binary.BigEndian.Uint16(f[16:18])) - 20
			binary.BigEndian.PutUint16(f[38:40], uint16(ipPayloadLen+1))
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			frame := append([]byte(nil), base...)
			tc.mutate(frame)
			if _, err := ParseFrame(frame, true, false); err == nil {
				t.Fatal("畸形报文应被拒绝")
			}
		})
	}
}

func TestParsePacketHonorsLengthsAndPadding(t *testing.T) {
	base := testRegressionIPv4Frame(t, []byte("abcdefgh"))
	frame := append(append([]byte(nil), base...), 0, 0, 0, 0) // 以太网尾部 padding
	p, err := ParseFrame(frame, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if string(p.Payload) != "abcdefgh" {
		t.Fatalf("IPv4 total length 未隔离 padding: %q", p.Payload)
	}

	frame = append([]byte(nil), base...)
	binary.BigEndian.PutUint16(frame[38:40], 11) // UDP 头 8 字节 + payload 3 字节
	p, err = ParseFrame(frame, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if string(p.Payload) != "abc" {
		t.Fatalf("UDP length 未限制 payload 边界: %q", p.Payload)
	}
}

func TestParseIPv6RejectsInvalidPayloadLength(t *testing.T) {
	frame, err := buildIPv6(
		[6]byte{0, 1, 2, 3, 4, 5},
		[6]byte{6, 7, 8, 9, 10, 11},
		net.ParseIP("2001:db8::1"), net.ParseIP("2001:db8::2"),
		5060, 5061, 64, []byte("payload"),
	)
	if err != nil {
		t.Fatal(err)
	}
	for _, length := range []int{7, len(frame) - 14 - 40 + 1} {
		bad := append([]byte(nil), frame...)
		binary.BigEndian.PutUint16(bad[18:20], uint16(length))
		if _, err := ParseFrame(bad, false, true); err == nil {
			t.Fatalf("IPv6 payload length=%d 应被拒绝", length)
		}
	}
}

func TestFlowTableSeparatesInterfaces(t *testing.T) {
	flow := NewFlowTable(1)
	p := &Packet{
		Version: 4, IfIndex: 1,
		SrcIP: net.IPv4(8, 8, 8, 8), DstIP: net.IPv4(1, 1, 1, 1),
		SrcPort: 53, DstPort: 12345,
	}
	if !flow.Allow(p) {
		t.Fatal("接口 1 的首包应允许")
	}
	other := *p
	other.IfIndex = 2
	if !flow.Allow(&other) {
		t.Fatal("相同五元组在接口 2 应是独立流")
	}
	reverse := other
	reverse.SrcIP, reverse.DstIP = other.DstIP, other.SrcIP
	reverse.SrcPort, reverse.DstPort = other.DstPort, other.SrcPort
	if flow.Allow(&reverse) {
		t.Fatal("接口 2 的反向包仍应属于同一流并超过 max=1")
	}
	if flow.Len() != 2 {
		t.Fatalf("流表数量 got=%d want=2", flow.Len())
	}
}

func TestAPIConfigBodyLimit(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = false
	log := NewRingLog(20)
	engine := NewEngine(cfg, log)
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	a := &API{engine: engine, cfgPath: cfgPath, log: log}
	body := []byte(`{"enabled":false,"interfaces":["` + strings.Repeat("x", int(maxConfigBodyBytes)) + `"]}`)
	req := httptest.NewRequest(http.MethodPut, "/api/config", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超限请求状态码 got=%d want=%d body=%s", rec.Code, http.StatusRequestEntityTooLarge, rec.Body.String())
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("超限请求不应写配置，stat err=%v", err)
	}
}

func TestAPIConfigAppliesLogLevel(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = false
	log := NewRingLog(20)
	engine := NewEngine(cfg, log)
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	a := &API{engine: engine, cfgPath: cfgPath, log: log}
	cfg.LogLevel = "debug"
	body, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/config", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("配置更新失败: code=%d body=%s", rec.Code, rec.Body.String())
	}
	log.Debugf("api-debug-enabled")
	if got := log.Text(0); !strings.Contains(got, "api-debug-enabled") {
		t.Fatal("PUT 配置后 log_level 未生效")
	}
}

func TestHTTPServerTimeouts(t *testing.T) {
	srv := newHTTPServer("127.0.0.1:0", http.NotFoundHandler())
	if srv.ReadHeaderTimeout != 5*time.Second || srv.ReadTimeout != 15*time.Second ||
		srv.WriteTimeout != 30*time.Second || srv.IdleTimeout != 60*time.Second {
		t.Fatalf("HTTP 超时配置不完整: %+v", srv)
	}
}

func TestCaptureDonePublishesErrorState(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = false
	log := NewRingLog(20)
	engine := NewEngine(cfg, log)
	capture := NewCapture(nil)
	stopCh := make(chan struct{})
	engine.mu.Lock()
	engine.cap = capture
	engine.stopCh = stopCh
	engine.running = true
	engine.mu.Unlock()

	engine.captureDone(capture, errors.New("injected receive failure"))
	status := engine.Status()
	if status["running"] != false || !strings.Contains(fmt.Sprint(status["last_error"]), "injected receive failure") {
		t.Fatalf("数据面退出状态不可靠: %+v", status)
	}
	select {
	case <-stopCh:
	default:
		t.Fatal("数据面退出后 GC 未收到停止信号")
	}
}

func TestPIDFileContentAndOwnedCleanup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "fakesip.pid")
	pid := os.Getpid()
	if err := writePIDFile(path, pid); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != strconv.Itoa(pid)+"\n" {
		t.Fatalf("PID 文件内容错误: %q", content)
	}
	if err := removeOwnedPIDFile(path, pid); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("本进程 PID 文件未清理: %v", err)
	}
	if err := removeOwnedPIDFile(path, pid); err != nil {
		t.Fatalf("重复清理应安全成功: %v", err)
	}
}

func TestPIDFileCleanupPreservesReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fakesip.pid")
	pid := os.Getpid()
	if err := writePIDFile(path, pid); err != nil {
		t.Fatal(err)
	}
	replacement := []byte(strconv.Itoa(pid+1) + "\n")
	if err := os.WriteFile(path, replacement, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := removeOwnedPIDFile(path, pid); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("新进程 PID 文件被误删: %v", err)
	}
	if !bytes.Equal(content, replacement) {
		t.Fatalf("新进程 PID 文件被修改: %q", content)
	}
}

func TestAPIHealthIncludesPIDAndExistingFields(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Enabled = false
	log := NewRingLog(20)
	engine := NewEngine(cfg, log)
	a := &API{engine: engine, log: log}
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("health 状态码=%d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		OK      bool   `json:"ok"`
		Version string `json:"version"`
		Running bool   `json:"running"`
		PID     int    `json:"pid"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if !body.OK || body.Version != Version || body.Running || body.PID != os.Getpid() {
		t.Fatalf("health 字段不符合预期: %+v, want pid=%d", body, os.Getpid())
	}
}

func TestWritePortFileUsesBoundAddress(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	path := filepath.Join(t.TempDir(), "nested", "port")
	if err := writePortFile(path, ln.Addr().String()); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := strconv.Atoi(strings.TrimSpace(string(content)))
	if err != nil {
		t.Fatal(err)
	}
	want := portFromAddr(ln.Addr().String())
	if got != want || got == 0 {
		t.Fatalf("端口文件 got=%d want=%d", got, want)
	}
}
