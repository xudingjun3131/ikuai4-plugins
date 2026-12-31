package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func v120Engine(t *testing.T) (*Engine, string) {
	t.Helper()
	dir := t.TempDir()
	e, err := NewEngine(Config{Dir: dir, AuditCap: 100})
	if err != nil {
		t.Fatal(err)
	}
	return e, dir
}

func v120Controls(t *testing.T, dir string, c Controls) {
	t.Helper()
	if err := SaveControls(filepath.Join(dir, "controls.json"), c); err != nil {
		t.Fatal(err)
	}
}

func Test_Engine_v120_BypassOffOnlyLabels(t *testing.T) {
	e, _ := v120Engine(t)
	d := e.Decide(Request{ClientIP: "10.0.0.5", Domain: "dns.google", Source: "dns"})
	if d.Blocked() {
		t.Fatalf("默认开关全关时不应拦截: %+v", d)
	}
	if d.Category != CatEncryptedDNS {
		t.Fatalf("DoH 端点未打上 encrypted_dns 分类: %+v", d)
	}
	if d.Layer == "bypass" {
		t.Fatalf("关闭时不应走 bypass 层: %+v", d)
	}
	// 普通域名保持 unknown, 不被防绕过逻辑误伤
	if d2 := e.Decide(Request{Domain: "example.com"}); d2.Category != CatUnknown || d2.Blocked() {
		t.Fatalf("普通域名被误分类/拦截: %+v", d2)
	}
	// VPN/Tor 域名同样只打标
	if d3 := e.Decide(Request{Domain: "www.torproject.org"}); d3.Category != CatProxyBypass {
		t.Fatalf("Tor 域名未打上 proxy_bypass 分类: %+v", d3)
	}
}

func Test_Engine_v120_BlockBypassOnAndOffViaReload(t *testing.T) {
	e, dir := v120Engine(t)
	v120Controls(t, dir, Controls{BlockBypass: true})
	if err := e.Reload(dir); err != nil {
		t.Fatal(err)
	}
	d := e.Decide(Request{ClientIP: "10.0.0.5", Domain: "cloudflare-dns.com", Source: "dns"})
	if !d.Blocked() || d.Layer != "bypass" {
		t.Fatalf("开启后 DoH 端点应在 bypass 层拦截: %+v", d)
	}
	if d.RuleID != "bypass:encrypted_dns" || !strings.Contains(d.Reason, "封堵") {
		t.Fatalf("裁决溯源字段不对: %+v", d)
	}
	if d2 := e.Decide(Request{Domain: "nordvpn.com"}); !d2.Blocked() || d2.RuleID != "bypass:proxy_bypass" {
		t.Fatalf("VPN 域名未拦截: %+v", d2)
	}
	if d3 := e.Decide(Request{Domain: "example.com"}); d3.Blocked() {
		t.Fatalf("开开关后普通域名被误伤: %+v", d3)
	}
	// 关回去: 热重载, 不重启进程
	v120Controls(t, dir, Controls{})
	if err := e.Reload(dir); err != nil {
		t.Fatal(err)
	}
	if e.Decide(Request{Domain: "cloudflare-dns.com"}).Blocked() {
		t.Fatal("关闭开关后仍在拦截, 热重载未生效")
	}
}

func Test_Engine_v120_CustomBypassDomain(t *testing.T) {
	e, dir := v120Engine(t)
	v120Controls(t, dir, Controls{BlockBypass: true,
		ExtraBypassDomains: []string{"myvpn.example.com"}})
	if err := e.Reload(dir); err != nil {
		t.Fatal(err)
	}
	d := e.Decide(Request{Domain: "host.myvpn.example.com"})
	if !d.Blocked() || d.Layer != "bypass" || d.RuleID != "bypass:proxy_bypass" {
		t.Fatalf("自定义防绕过域名未生效: %+v", d)
	}
}

func Test_Engine_v120_SafeSearchSwitchAndDryRun(t *testing.T) {
	e, dir := v120Engine(t)
	if e.SafeSearchEnabled() {
		t.Fatal("默认不应开启安全搜索")
	}
	v120Controls(t, dir, Controls{SafeSearch: true, BlockBypass: false})
	if err := e.Reload(dir); err != nil {
		t.Fatal(err)
	}
	if !e.SafeSearchEnabled() {
		t.Fatal("开启后 SafeSearchEnabled 仍为 false")
	}
	snap := e.ControlsSnapshot()
	if !snap.SafeSearch || snap.BlockBypass {
		t.Fatalf("快照串了开关: %+v", snap)
	}
	// 预演不写审计, 也不受 block_bypass 影响
	d := e.Decide(Request{Domain: "dns.google", DryRun: true})
	if d.Blocked() || d.Source != "probe" {
		t.Fatalf("预演语义被改坏: %+v", d)
	}
}

func Test_Engine_v120_EffectiveACLMergesThreatIPs(t *testing.T) {
	e, dir := v120Engine(t)
	if err := os.MkdirAll(filepath.Join(dir, "threat"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "threat", "feed.txt"),
		[]byte("203.0.113.7\n198.51.100.0/24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.Reload(dir); err != nil {
		t.Fatal(err)
	}
	cfg := e.EffectiveACL()
	found := false
	for _, s := range cfg.BlockIPs {
		if s == "203.0.113.7" {
			found = true
		}
	}
	if !found {
		t.Fatalf("EffectiveACL 未合并威胁情报 IP: %v", cfg.BlockIPs)
	}
	nft, err := RenderACL(cfg)
	if err != nil || !strings.Contains(nft, "203.0.113.7") {
		t.Fatalf("nft 预览未含威胁 IP: err=%v ruleset=%s", err, nft)
	}
	legacy, err := RenderIPTablesLegacy(cfg)
	if err != nil || !strings.Contains(legacy, "203.0.113.7") {
		t.Fatalf("iptables-legacy 预览未含威胁 IP: err=%v ruleset=%s", err, legacy)
	}
}
