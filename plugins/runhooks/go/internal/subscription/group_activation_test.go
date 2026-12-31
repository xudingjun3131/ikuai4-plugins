package subscription

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/GitterBois/runhooks/internal/proxy"
	"github.com/GitterBois/runhooks/internal/rules"
	pkgscript "github.com/GitterBois/runhooks/internal/script"
)

func TestSetActiveSubscriptionsRemovesScopeRulesAndScripts(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "subscriptions")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeJSON := func(path string, v any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeJSON(filepath.Join(dataDir, "subs.json"), map[string]any{"subs": []Sub{{ID: "sub-baidu", Name: "百度", Enabled: true}}})
	writeJSON(filepath.Join(dataDir, "sub-baidu.parsed.json"), &Parsed{
		Format: "surge", MitmHosts: []string{"pan.baidu.com"},
		Rules:   []Rule{{Type: "DOMAIN", Value: "pan.baidu.com", Policy: "REJECT"}},
		Scripts: []Script{{Name: "BaiduCloud.js", Kind: "response-body", Source: "if ($response.body) { $done({body: $response.body}); }"}},
	})
	scope := proxy.NewScopeStore(filepath.Join(dir, "scope.json"), "")
	chain, err := rules.NewChain(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	gallery := pkgscript.NewGallery(filepath.Join(dir, "scripts"))
	m, err := NewManager(dir, scope, chain, gallery, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(dir, "scripts", "sub-sub-baidu-1.js")
	if _, err := os.Stat(scriptPath); err != nil {
		t.Fatalf("基线订阅脚本未生成: %v", err)
	}

	if err := m.SetActiveSubscriptions(nil); err != nil {
		t.Fatal(err)
	}
	assertSubActive(t, m, scope, chain, scriptPath, false)
	// 订阅自身 Enabled 仍为 true；再次应用也不能越过空需求组集合复活产物。
	if err := m.SetEnabled("sub-baidu", true); err != nil {
		t.Fatal(err)
	}
	assertSubActive(t, m, scope, chain, scriptPath, false)

	if err := m.SetActiveSubscriptions([]string{"sub-baidu"}); err != nil {
		t.Fatal(err)
	}
	assertSubActive(t, m, scope, chain, scriptPath, true)
	if err := m.SetActiveSubscriptions(nil); err != nil {
		t.Fatal(err)
	}
	assertSubActive(t, m, scope, chain, scriptPath, false)
}

func assertSubActive(t *testing.T, m *Manager, scope *proxy.ScopeStore, chain *rules.Chain, scriptPath string, want bool) {
	t.Helper()
	var diskScope proxy.Scope
	b, err := os.ReadFile(scope.SubPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &diskScope); err != nil {
		t.Fatal(err)
	}
	if got := len(diskScope.Domains) > 0; got != want {
		t.Fatalf("scope active=%v want %v: %+v", got, want, diskScope.Domains)
	}
	if !want && diskScope.DomainMode != "only" {
		t.Fatalf("空激活集合 DomainMode=%q，必须显式 only", diskScope.DomainMode)
	}
	scope.Reload()
	if !want && !scope.BypassConn("pan.baidu.com", "1.1.1.1") {
		t.Fatal("空激活集合仍解密百度")
	}
	_, statErr := os.Stat(scriptPath)
	if got := statErr == nil; got != want {
		t.Fatalf("script exists=%v want %v, err=%v", got, want, statErr)
	}
	hasRule := false
	for _, r := range chain.List() {
		if r.ID == "sub-sub-baidu-0" {
			hasRule = true
		}
	}
	if hasRule != want {
		t.Fatalf("rule exists=%v want %v", hasRule, want)
	}
	patch, ruleN, scriptN := m.Effective()
	if got := len(patch.Domains) > 0 && ruleN > 0 && scriptN > 0; got != want {
		t.Fatalf("Effective active=%v want %v, rules=%d scripts=%d", got, want, ruleN, scriptN)
	}
}
