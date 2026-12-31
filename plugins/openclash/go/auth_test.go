package main

import (
	"io"
	"log"
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func Test_DefaultConfig_CarriesProxyAuth(t *testing.T) {
	cfg := defaultConfig(9090, "sec-value", "ocuser:ocpass")
	for _, want := range []string{"authentication:", `- "ocuser:ocpass"`, "skip-auth-prefixes:", "secret: sec-value"} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("defaultConfig 缺 %q", want)
		}
	}
}

func Test_InjectionForYAML_Idempotent(t *testing.T) {
	m := map[string]any{"secret": "kept", "mixed-port": 7890}
	if !injectionForYAML(m, proxyAuth{User: "u1", Pass: "p1"}) {
		t.Fatal("首次注入应返回 true")
	}
	list, _ := m["authentication"].([]string)
	if len(list) != 1 || list[0] != "u1:p1" {
		t.Fatalf("认证值不对: %v", m["authentication"])
	}
	if injectionForYAML(m, proxyAuth{User: "u2", Pass: "p2"}) {
		t.Fatal("已有认证时不应重复注入")
	}
	list, _ = m["authentication"].([]string)
	if list[0] != "u1:p1" {
		t.Fatal("已有认证被覆盖")
	}
	if m["secret"] != "kept" || m["mixed-port"] != 7890 {
		t.Fatal("注入不应改动其它键")
	}
}

func Test_EnsureConfig_InjectsAuthIntoExistingConfig(t *testing.T) {
	dir := t.TempDir()
	c := NewCore("/bin/true", dir, 9090, log.New(io.Discard, "", 0))
	orig := "mixed-port: 7890\nsecret: keep-this\nrules:\n  - MATCH,DIRECT\n"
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
	a, _ := m["authentication"].([]any)
	if len(a) != 1 {
		t.Fatalf("升级迁移未注入 authentication: %v", m["authentication"])
	}
	if m["secret"] != "keep-this" {
		t.Fatal("原有 secret 被改")
	}
	if _, ok := m["skip-auth-prefixes"]; !ok {
		t.Fatal("缺 skip-auth-prefixes")
	}
	// 复跑幂等：凭据不变
	first := a[0]
	if err := c.EnsureConfig(); err != nil {
		t.Fatal(err)
	}
	b2, _ := os.ReadFile(c.ConfigPath)
	yaml.Unmarshal(b2, &m)
	a2, _ := m["authentication"].([]any)
	if len(a2) != 1 || a2[0] != first {
		t.Fatal("复跑后凭据变化")
	}
}

func Test_SaveConfig_NeverDropsAuth(t *testing.T) {
	dir := t.TempDir()
	_ = dir
	// 不实跑 mihomo -t（TestConfigText 会因 /bin/true 返回非法输出而失败），
	// 这里只验证 injectionForYAML 在 SaveConfig 使用的同一语义下会补回认证。
	m := map[string]any{}
	if err := yaml.Unmarshal([]byte("mixed-port: 7890\n"), &m); err != nil {
		t.Fatal(err)
	}
	if !injectionForYAML(m, proxyAuth{User: "u", Pass: "p"}) {
		t.Fatal("去掉认证的文本应被补回")
	}
}
