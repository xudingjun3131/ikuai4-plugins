package main

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestSanitizeDNSMap_RedirHostPersistable(t *testing.T) {
	cfg := map[string]any{"dns": map[string]any{"listen": "127.0.0.1:17874"}}
	d := map[string]any{"enhanced-mode": "redir-host", "enable": true, "nameserver": []any{"223.5.5.5"}}
	sanitizeDNSMap(d, cfg)
	if d["enhanced-mode"] != "redir-host" {
		t.Fatalf("enhanced-mode 被改写: %v", d["enhanced-mode"])
	}
	if d["listen"] != "127.0.0.1:17874" {
		t.Fatalf("listen 没保留落盘值: %v", d["listen"])
	}
	for _, k := range []string{"default-nameserver", "proxy-server-nameserver"} {
		if _, ok := d[k]; !ok {
			t.Fatalf("缺 %s，域名节点会解析失败", k)
		}
	}
	if _, ok := d["fake-ip-filter"]; ok {
		t.Fatal("redir-host 模式不应注入 fake-ip-filter")
	}
}

func TestSanitizeDNSMap_FakeIPFilter(t *testing.T) {
	d := map[string]any{"enhanced-mode": "fake-ip", "enable": true}
	sanitizeDNSMap(d, map[string]any{})
	if _, ok := d["fake-ip-filter"]; !ok {
		t.Fatal("fake-ip 模式缺 fake-ip-filter")
	}
}

func TestSanitizeTunMap_InvalidStackAndAutoDetect(t *testing.T) {
	tun := map[string]any{
		"enable": true, "stack": "Mips",
		"auto-detect-interface": true, "auto-route": false,
	}
	sanitizeTunMap(tun)
	if tun["stack"] != "gvisor" {
		t.Fatalf("非法 stack 未被纠正: %v", tun["stack"])
	}
	if tun["auto-detect-interface"] != false || tun["auto-route"] != true {
		t.Fatal("TUN 路由开关未按多网口路由器消毒")
	}
	for _, k := range []string{"dns-hijack", "route-exclude-address"} {
		if _, ok := tun[k]; !ok {
			t.Fatalf("缺 %s", k)
		}
	}
}

func TestInjectDashboardBootstrap_HidesRulesAndDisablesPanelUpdateCheck(t *testing.T) {
	b := injectDashboardBootstrap([]byte("<html><head></head><body></body></html>"), "1.278.1")
	s := string(b)
	for _, needle := range []string{
		"hide-rules", "__IKUAI_OPENCLASH_PANEL_VERSION__", "1.278.1",
		`api\.github\.com\/repos\/`, `new Response("[]"`, `a[href$="/rules"]`,
		// v1.0.21 面板与内核解耦: 内核停机时面板仍提供拉起内核的入口
		"ikuai-openclash-core-guard", "/api/health", "/api/core/restart",
		"启动 / 重启内核", "core_running",
	} {
		if !strings.Contains(s, needle) {
			t.Fatalf("bootstrap 缺 %q", needle)
		}
	}
	if !strings.Contains(s, "<head><style") {
		t.Fatal("注入位置不在 <head>")
	}
}

func TestHGetConfigs_MergesConfigOnlyKeys(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"mode":"rule","tun":{"enable":false,"stack":"Mips"}}`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/config.yaml", []byte("dns:\n  enable: true\n  enhanced-mode: redir-host\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	core := NewCore("", dir, 0, log.New(io.Discard, "", 0))
	core.CtrlAddr = strings.TrimPrefix(srv.URL, "http://")
	app := &App{DataDir: dir, Core: core}
	rec := httptest.NewRecorder()
	app.hGetConfigs(rec, httptest.NewRequest("GET", "/clash/configs", nil))
	if gotPath != "/configs" {
		t.Fatalf("转发路径错误: %s", gotPath)
	}
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	d, ok := m["dns"].(map[string]any)
	if !ok || d["enhanced-mode"] != "redir-host" {
		t.Fatalf("dns 未回显落盘值: %v", m["dns"])
	}
	tm, _ := m["tun"].(map[string]any)
	if tm["stack"] != "gvisor" {
		t.Fatalf("运行时非法 tun.stack 未消毒: %v", tm)
	}
}
