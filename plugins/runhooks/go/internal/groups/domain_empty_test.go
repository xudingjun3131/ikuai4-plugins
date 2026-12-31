package groups

import "testing"

// admin 2026-12-14：去掉「域名不选=全选」。only 模式即使一个域名都没填，
// 也必须保持 only（记录层不记录任何域名），不能退回 all。
func TestEffectiveOnlyEmptyDomainsNotAll(t *testing.T) {
	f := &fakeSources{rules: map[string]bool{}, scripts: map[string]bool{}, subs: map[string][]string{}}
	s, err := NewStore(t.TempDir(), f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(Group{Name: "A", Enabled: true, RuleIDs: []string{"r1"}, DomainMode: "only", Domains: []string{}}); err != nil {
		t.Fatal(err)
	}
	cfg := s.Effective()
	if cfg.DomainMode != "only" {
		t.Fatalf("DomainMode = %q, only + 空名单 应保持 only 而非全选", cfg.DomainMode)
	}
	if len(cfg.Domains) != 0 {
		t.Fatalf("Domains = %v, 应为空", cfg.Domains)
	}
}
