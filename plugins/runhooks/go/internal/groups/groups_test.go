package groups

import (
	"reflect"
	"testing"

	"github.com/GitterBois/runhooks/internal/capture"
)

type fakeSources struct {
	rules   map[string]bool
	scripts map[string]bool
	errs    []ScriptIssue
	subs    map[string][]string
	applied []capture.Config
}

func (f *fakeSources) RuleExists(id string) bool     { return f.rules[id] }
func (f *fakeSources) ScriptExists(n string) bool    { return f.scripts[n] }
func (f *fakeSources) ScriptErrors() []ScriptIssue   { return f.errs }
func (f *fakeSources) SubscriptionIssues(id string) []string {
	return f.subs[id]
}
func (f *fakeSources) Apply(c capture.Config) error {
	f.applied = append(f.applied, c)
	return nil
}

func TestEffectiveUnionOfEnabledGroups(t *testing.T) {
	f := &fakeSources{rules: map[string]bool{}, scripts: map[string]bool{}, subs: map[string][]string{}}
	s, err := NewStore(t.TempDir(), f)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if _, err := s.Create(Group{Name: "A", Enabled: true, RuleIDs: []string{"r1"}, Devices: []Device{{IP: "10.0.0.1"}}, DomainMode: "only", Domains: []string{"a.com"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(Group{Name: "B", Enabled: true, RuleIDs: []string{"r2"}, Devices: []Device{{IP: "10.0.0.2"}}, DomainMode: "only", Domains: []string{"b.com"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(Group{Name: "off", Enabled: false, RuleIDs: []string{"r3"}}); err != nil {
		t.Fatal(err)
	}
	cfg := s.Effective()
	if !cfg.Enabled {
		t.Fatal("有启用组时 cfg.Enabled 应为 true")
	}
	if !reflect.DeepEqual(cfg.RuleIDs, []string{"r1", "r2"}) {
		t.Errorf("RuleIDs = %v", cfg.RuleIDs)
	}
	if len(cfg.Devices) != 2 {
		t.Errorf("Devices = %v", cfg.Devices)
	}
	if cfg.DomainMode != "only" || !reflect.DeepEqual(cfg.Domains, []string{"a.com", "b.com"}) {
		t.Errorf("domains = %s %v", cfg.DomainMode, cfg.Domains)
	}
	if len(f.applied) == 0 {
		t.Error("组变更没有下发到抓包条件")
	}
}

func TestEffectiveAllDomainWins(t *testing.T) {
	f := &fakeSources{rules: map[string]bool{}, scripts: map[string]bool{}, subs: map[string][]string{}}
	s, _ := NewStore(t.TempDir(), f)
	if _, err := s.Create(Group{Name: "A", Enabled: true, RuleIDs: []string{"r1"}, DomainMode: "only", Domains: []string{"a.com"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(Group{Name: "B", Enabled: true, RuleIDs: []string{"r2"}, DomainMode: "all"}); err != nil {
		t.Fatal(err)
	}
	cfg := s.Effective()
	if cfg.DomainMode != "all" {
		t.Fatalf("DomainMode = %q, 任一「全部域名」组应放开该维度", cfg.DomainMode)
	}
}

func TestViewsSurfaceErrors(t *testing.T) {
	f := &fakeSources{
		rules:   map[string]bool{"imp-666": true},
		scripts: map[string]bool{"ok.js": true},
		errs:    []ScriptIssue{{Script: "ok.js", Phase: "response", Message: "boom", Count: 3}},
		subs:    map[string][]string{"sub-1": {"订阅拉取失败: timeout"}},
	}
	s, _ := NewStore(t.TempDir(), f)
	g, err := s.Create(Group{
		Name: "X", Enabled: true,
		RuleIDs: []string{"imp-666", "gone-rule", "sub-sub-1-0"},
		Scripts: []string{"ok.js", "missing.js"},
		DomainMode: "only",
	})
	if err != nil {
		t.Fatal(err)
	}
	views := s.Views()
	if len(views) != 1 {
		t.Fatalf("views = %d", len(views))
	}
	errs := views[0].Errors
	want := map[string]bool{
		"config:仅这些域名": false,
		"rule:gone-rule":  false,
		"script:missing.js": false,
		"runtime:ok.js":   false,
		"subscription:sub-1": false,
	}
	for _, e := range errs {
		switch e.Source {
		case "config":
			want["config:仅这些域名"] = true
		case "rule":
			if e.Ref == "gone-rule" { want["rule:gone-rule"] = true }
		case "script":
			if e.Ref == "missing.js" { want["script:missing.js"] = true }
		case "runtime":
			if e.Ref == "ok.js" { want["runtime:ok.js"] = true }
		case "subscription":
			if e.Ref == "sub-1" { want["subscription:sub-1"] = true }
		}
	}
	for k, got := range want {
		if !got {
			t.Errorf("缺少错误 %s; got %+v", k, errs)
		}
	}
	if g.ID == "" {
		t.Error("Create 未生成 ID")
	}
	if err := s.Delete(g.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if len(s.Views()) != 0 {
		t.Error("删除后仍有组")
	}
	if cfg := s.Effective(); cfg.Enabled {
		t.Error("全部删除后 cfg.Enabled 应为 false")
	}
}

func TestSubscriptionIDsOf(t *testing.T) {
	got := subscriptionIDsOf([]string{"sub-sub-1-0", "sub-sub-1-3", "imp-666", "sub-x"})
	want := []string{"sub-1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}
