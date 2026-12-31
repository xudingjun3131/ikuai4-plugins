package main

import (
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// [v1.0.34.18] lan1 绑定: mihomo 的 bind-address / dns.listen 必须固定为 lan1
// 真实内网 IP(与 plugin_lan_bind.sh 的 lan_bind_addr 同口径), 绝不监听 0.0.0.0。

func withLanBindIP(t *testing.T, ip string) {
	t.Helper()
	old := lanBindIP
	lanBindIP = func() string { return ip }
	t.Cleanup(func() { lanBindIP = old })
}

func TestPickLanBindAddr(t *testing.T) {
	ip := func(s string) net.IP { return net.ParseIP(s) }
	empty := func(string) []string { return nil }
	mk := func(m map[string][]net.IP) func(string) []net.IP {
		return func(name string) []net.IP { return m[name] }
	}

	// ① lan1 自身 IPv4 优先(跳过 169.254 / 127 开头)
	got := pickLanBindAddr("lan1", mk(map[string][]net.IP{
		"lan1": {ip("169.254.1.2"), ip("127.0.0.1"), ip("192.168.9.1")},
	}), empty)
	if got != "192.168.9.1" {
		t.Fatalf("lan1 自身 IP 应为 192.168.9.1, got %s", got)
	}

	// ② lan1 取不到 -> bridge 成员物理网卡取内网 IPv4
	members := func(string) []string { return []string{"eth0", "eth1"} }
	got = pickLanBindAddr("lan1", mk(map[string][]net.IP{
		"eth0": {ip("203.0.113.7")}, // 公网 IP 不能当 LAN 绑定目标
		"eth1": {ip("192.168.9.1")},
	}), members)
	if got != "192.168.9.1" {
		t.Fatalf("bridge 成员内网 IP 应为 192.168.9.1, got %s", got)
	}

	// ③ 成员只有公网/无地址 -> 兜底 127.0.0.1, 绝不回 0.0.0.0
	got = pickLanBindAddr("lan1", mk(map[string][]net.IP{
		"eth0": {ip("203.0.113.7")},
	}), func(string) []string { return []string{"eth0"} })
	if got != "127.0.0.1" {
		t.Fatalf("无可用 LAN 地址时应兜底 127.0.0.1, got %s", got)
	}
	if got = pickLanBindAddr("lan1", mk(nil), empty); got != "127.0.0.1" {
		t.Fatalf("空环境应兜底 127.0.0.1, got %s", got)
	}
}

func TestNormalizeDNSListen(t *testing.T) {
	cases := []struct{ cur, want string }{
		{"0.0.0.0:7874", "192.168.9.1:7874"},
		{":7874", "192.168.9.1:7874"},
		{"[::]:7874", "192.168.9.1:7874"},
		{"127.0.0.1:15353", "192.168.9.1:15353"}, // 端口保留
		{"", "192.168.9.1:7874"},                 // 缺省 7874
		{"192.168.9.1:7874", "192.168.9.1:7874"},
		{"7874", "192.168.9.1:7874"},
	}
	for _, c := range cases {
		if got := normalizeDNSListen(c.cur, "192.168.9.1"); got != c.want {
			t.Fatalf("normalizeDNSListen(%q) = %q, want %q", c.cur, got, c.want)
		}
	}
	// 空 bindIP 兜底 loopback, 绝不 0.0.0.0
	if got := normalizeDNSListen("0.0.0.0:7874", ""); got != "127.0.0.1:7874" {
		t.Fatalf("空 bindIP 应兜底 127.0.0.1, got %s", got)
	}
}

func TestEnforceLanBindYAML(t *testing.T) {
	m := map[string]any{
		"bind-address": "*",
		"mixed-port":   7890,
		"dns":          map[string]any{"listen": "0.0.0.0:7874", "enable": true},
	}
	if !enforceLanBindYAML(m, "192.168.9.1") {
		t.Fatal("首次收敛应返回 changed")
	}
	if m["bind-address"] != "192.168.9.1" {
		t.Fatalf("bind-address 未收敛: %v", m["bind-address"])
	}
	d := m["dns"].(map[string]any)
	if d["listen"] != "192.168.9.1:7874" {
		t.Fatalf("dns.listen 未收敛: %v", d["listen"])
	}
	if m["mixed-port"] != 7890 || d["enable"] != true {
		t.Fatal("收敛不应改动其它字段")
	}
	if enforceLanBindYAML(m, "192.168.9.1") {
		t.Fatal("已是目标值时第二次应幂等返回 false")
	}

	// 缺 bind-address / dns 时补全; dns 端口保留
	m2 := map[string]any{"dns": map[string]any{"listen": "0.0.0.0:15353"}}
	if !enforceLanBindYAML(m2, "10.0.0.1") {
		t.Fatal("缺 bind-address 时应收敛并返回 changed")
	}
	if m2["bind-address"] != "10.0.0.1" || m2["dns"].(map[string]any)["listen"] != "10.0.0.1:15353" {
		t.Fatalf("补全结果不对: %+v", m2)
	}
	m3 := map[string]any{}
	if !enforceLanBindYAML(m3, "192.168.9.1") || m3["bind-address"] != "192.168.9.1" {
		t.Fatalf("空 map 应补 bind-address: %+v", m3)
	}
	if d3, ok := m3["dns"].(map[string]any); !ok || d3["listen"] != "192.168.9.1:7874" {
		t.Fatalf("空 map 应补 dns.listen: %+v", m3)
	}
}

func TestLanBindSatisfied(t *testing.T) {
	okCfg := "bind-address: 192.168.9.1\ndns:\n  listen: 192.168.9.1:7874\n"
	if !lanBindSatisfied([]byte(okCfg), "192.168.9.1") {
		t.Fatal("已绑 lan1 的配置应判定满足")
	}
	if !lanBindSatisfied([]byte("bind-address: '192.168.9.1'\ndns:\n  listen: \"192.168.9.1:7874\"\n"), "192.168.9.1") {
		t.Fatal("带引号的等价配置应判定满足")
	}
	for _, bad := range []string{
		"bind-address: '*'\ndns:\n  listen: 192.168.9.1:7874\n",
		"bind-address: 0.0.0.0\ndns:\n  listen: 0.0.0.0:7874\n",
		"bind-address: 192.168.9.1\ndns:\n  listen: 0.0.0.0:7874\n",
		"bind-address: 192.168.9.1\n",
		"dns:\n  listen: 192.168.9.1:7874\n",
	} {
		if lanBindSatisfied([]byte(bad), "192.168.9.1") {
			t.Fatalf("不应判定为满足:\n%s", bad)
		}
	}
}

func TestDefaultConfigBindsLANIP(t *testing.T) {
	withLanBindIP(t, "192.168.9.1")
	cfg := defaultConfig(9090, "sec-value", "ocuser:ocpass")
	for _, want := range []string{"bind-address: 192.168.9.1", "listen: 192.168.9.1:7874"} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("defaultConfig 缺 %q:\n%s", want, cfg)
		}
	}
	for _, bad := range []string{"bind-address: '*'", "listen: 0.0.0.0:7874"} {
		if strings.Contains(cfg, bad) {
			t.Fatalf("defaultConfig 仍含通配监听 %q", bad)
		}
	}
	if !lanBindSatisfied([]byte(cfg), "192.168.9.1") {
		t.Fatal("defaultConfig 应满足 lanBindSatisfied")
	}
}

func TestEnsureConfigMigratesWildcardBind(t *testing.T) {
	withLanBindIP(t, "192.168.9.1")
	dir := t.TempDir()
	c := NewCore("/bin/true", dir, 9090, log.New(io.Discard, "", 0))
	// 模拟老配置: 注入项齐备但监听地址仍是通配
	cred := proxyAuth{User: "ocuser", Pass: "ocpass"}
	orig := "mixed-port: 7890\nallow-lan: true\nbind-address: '*'\nrouting-mark: 2333\nsecret: keep-this\n" +
		"authentication:\n  - \"" + cred.User + ":" + cred.Pass + "\"\n" +
		"dns:\n  enable: true\n  enhanced-mode: redir-host\n  listen: 0.0.0.0:7874\n  default-nameserver:\n    - 223.5.5.5\n  proxy-server-nameserver:\n    - 223.5.5.5\n" +
		"rules:\n  - MATCH,DIRECT\n"
	if err := os.WriteFile(c.ConfigPath, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := c.EnsureConfig(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(c.ConfigPath)
	var m map[string]any
	if err := yaml.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["bind-address"] != "192.168.9.1" {
		t.Fatalf("老配置 bind-address 未迁移: %v", m["bind-address"])
	}
	d, _ := m["dns"].(map[string]any)
	if d == nil || d["listen"] != "192.168.9.1:7874" {
		t.Fatalf("老配置 dns.listen 未迁移: %v", m["dns"])
	}
	if m["secret"] != "keep-this" || m["routing-mark"] != 2333 {
		t.Fatalf("迁移不应改动其它已有项: %v", m)
	}
	// 幂等: 第二次不再改写文件(mtime/内容一致)
	if err := c.EnsureConfig(); err != nil {
		t.Fatal(err)
	}
	b2, _ := os.ReadFile(c.ConfigPath)
	if string(b) != string(b2) {
		t.Fatal("第二次 EnsureConfig 不应改写已迁移配置")
	}
}

func TestSaveConfigEnforcesLanBind(t *testing.T) {
	withLanBindIP(t, "192.168.9.1")
	c, _ := testCore(t, nil)
	text := "mixed-port: 7890\nallow-lan: true\nbind-address: '*'\nmode: rule\ndns:\n  enable: true\n  listen: 0.0.0.0:7874\nrules:\n  - MATCH,DIRECT\n"
	if err := c.SaveConfig(text, true); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	b, err := os.ReadFile(c.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := yaml.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["bind-address"] != "192.168.9.1" {
		t.Fatalf("SaveConfig 落盘 bind-address 未收敛: %v", m["bind-address"])
	}
	d, _ := m["dns"].(map[string]any)
	if d == nil || d["listen"] != "192.168.9.1:7874" {
		t.Fatalf("SaveConfig 落盘 dns.listen 未收敛: %v", m["dns"])
	}
}

func TestSyncPatchToConfigFileEnforcesLanBind(t *testing.T) {
	withLanBindIP(t, "192.168.9.1")
	dir := t.TempDir()
	path := dir + "/config.yaml"
	orig := "bind-address: '*'\nmode: rule\ndns:\n  enable: true\n  listen: 0.0.0.0:7874\n"
	if err := os.WriteFile(path, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := syncPatchToConfigFile(path, map[string]any{"mode": "global"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	var m map[string]any
	if err := yaml.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["bind-address"] != "192.168.9.1" || m["mode"] != "global" {
		t.Fatalf("patch 写回未收敛 bind-address: %v", m)
	}
	d, _ := m["dns"].(map[string]any)
	if d == nil || d["listen"] != "192.168.9.1:7874" {
		t.Fatalf("patch 写回未收敛 dns.listen: %v", m["dns"])
	}
}

func TestPatchConfigsRejectsBindAddressAndForcesDNSHost(t *testing.T) {
	withLanBindIP(t, "192.168.9.1")
	var gotPatch map[string]any
	c, _ := testCore(t, func(w http.ResponseWriter, r *http.Request) {
		// 捕获转发给 mihomo 的 PATCH body, 验证 dns.listen 已收敛
		if r.Method == "PATCH" {
			var body map[string]any
			_ = decodeJSON(r, &body)
			gotPatch = body
		}
		w.WriteHeader(http.StatusNoContent)
	})
	dir := t.TempDir()
	path := dir + "/config.yaml"
	if err := os.WriteFile(path, []byte("bind-address: 192.168.9.1\ndns:\n  enable: true\n  listen: 192.168.9.1:7874\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.ConfigPath = path
	a := &App{Core: c}

	// 只改 bind-address: 视为受保护键, 400 拒绝
	req := httptest.NewRequest(http.MethodPatch, "/api/configs", strings.NewReader(`{"bind-address":"0.0.0.0"}`))
	rec := httptest.NewRecorder()
	a.hPatchConfigs(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "bind-address") {
		t.Fatalf("只改 bind-address 应 400, got %d %s", rec.Code, rec.Body.String())
	}

	// 改 dns.listen 到 0.0.0.0: 主机被强制成 lan1 IP, 端口保留
	req = httptest.NewRequest(http.MethodPatch, "/api/configs", strings.NewReader(`{"dns":{"listen":"0.0.0.0:7874","enable":true}}`))
	rec = httptest.NewRecorder()
	a.hPatchConfigs(rec, req)
	if rec.Code >= 300 {
		t.Fatalf("PATCH dns 失败: %d %s", rec.Code, rec.Body.String())
	}
	if gotPatch == nil {
		t.Fatal("未转发 PATCH 到内核")
	}
	d, _ := gotPatch["dns"].(map[string]any)
	if d == nil || d["listen"] != "192.168.9.1:7874" {
		t.Fatalf("转发给内核的 dns.listen 未收敛: %v", gotPatch["dns"])
	}
}
