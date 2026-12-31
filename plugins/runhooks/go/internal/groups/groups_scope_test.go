package groups

import (
	"reflect"
	"testing"
)

// [v1.7.2.2] effectiveFrom 必须为每个启用组保留一份独立条件(组间 OR),
// 而不是把所有组揉成一个全局 AND。设备跨组重叠不去重。
func TestEffectiveFromKeepsIndependentGroups(t *testing.T) {
	list := []Group{
		{ID: "a", Enabled: true, RuleIDs: []string{"r1"}, Devices: []Device{{IP: "10.0.0.1"}},
			DomainMode: "only", Domains: []string{"a.com"}},
		{ID: "b", Enabled: true, Devices: []Device{{IP: "10.0.0.1"}, {IP: "10.0.0.2"}},
			DomainMode: "only", Domains: []string{"b.com"}},
		{ID: "off", Enabled: false, Devices: []Device{{IP: "10.0.0.9"}}, DomainMode: "only", Domains: []string{"off.com"}},
	}
	cfg := effectiveFrom(list)
	if len(cfg.Groups) != 2 {
		t.Fatalf("Groups = %d, want 2 (禁用组不参与)", len(cfg.Groups))
	}
	if !reflect.DeepEqual(cfg.Groups[0].RuleIDs, []string{"r1"}) {
		t.Errorf("A组规则被污染: %v", cfg.Groups[0].RuleIDs)
	}
	// A 组没有 B 组的域名/设备, B 组没有 A 组的规则 —— 互不串味
	if len(cfg.Groups[1].RuleIDs) != 0 {
		t.Errorf("B组不应带 A组规则: %v", cfg.Groups[1].RuleIDs)
	}
	if !reflect.DeepEqual(cfg.Groups[1].Domains, []string{"b.com"}) {
		t.Errorf("B组域名 = %v", cfg.Groups[1].Domains)
	}
	// 设备重叠: 两组都保留 10.0.0.1, 合并条件里才去重
	if len(cfg.Groups[0].Devices) != 1 || len(cfg.Groups[1].Devices) != 2 {
		t.Errorf("组内设备未按组独立保留: A=%v B=%v", cfg.Groups[0].Devices, cfg.Groups[1].Devices)
	}
	if len(cfg.Devices) != 2 {
		t.Errorf("合并设备并集应去重为 2, got %v", cfg.Devices)
	}
}

// [v1.7.2.2] 连接层白名单只收 only 组的域名; all 组不收窄也不放开全局解密。
func TestEffectiveScopeDomains(t *testing.T) {
	list := []Group{
		{ID: "a", Enabled: true, DomainMode: "only", Domains: []string{"MY.CHSI.COM.CN", "*.baidu.com"}},
		{ID: "b", Enabled: true, DomainMode: "all", Domains: []string{"should-not-appear.com"}},
		{ID: "c", Enabled: true, DomainMode: "only", Domains: []string{"*.baidu.com", "a.com"}},
		{ID: "off", Enabled: false, DomainMode: "only", Domains: []string{"off.com"}},
	}
	got := effectiveScopeDomains(list)
	want := []string{"my.chsi.com.cn", "*.baidu.com", "a.com"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("effectiveScopeDomains = %v, want %v", got, want)
	}
	if len(effectiveScopeDomains(nil)) != 0 {
		t.Error("空组应返回空域名")
	}
}

// 组保存时 ApplyScope 先于 Apply 被调用(域名先入解密白名单, 否则 0 会话)。
func TestApplyScopeRunsOnEveryMutation(t *testing.T) {
	f := &fakeSources{rules: map[string]bool{"r1": true}, scripts: map[string]bool{}, subs: map[string][]string{}}
	s, err := NewStore(t.TempDir(), f)
	if err != nil {
		t.Fatal(err)
	}
	g, err := s.Create(Group{Name: "A", Enabled: true, RuleIDs: []string{"r1"},
		DomainMode: "only", Domains: []string{"a.com"}, Devices: []Device{{IP: "10.0.0.1"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.scopes) == 0 || !reflect.DeepEqual(f.scopes[len(f.scopes)-1], []string{"a.com"}) {
		t.Fatalf("Create 未把域名并入白名单: %v", f.scopes)
	}
	if len(f.applied) == 0 || len(f.applied[len(f.applied)-1].Groups) != 1 {
		t.Fatalf("Create 未下发独立组条件: %+v", f.applied)
	}
	if err := s.Delete(g.ID); err != nil {
		t.Fatal(err)
	}
	if len(f.scopes[len(f.scopes)-1]) != 0 {
		t.Fatalf("删除组后白名单应清空: %v", f.scopes)
	}
}

type fakeSubscriptionSources struct {
	*fakeSources
	active [][]string
}

func (f *fakeSubscriptionSources) ApplySubscriptions(ids []string) error {
	f.active = append(f.active, append([]string(nil), ids...))
	return nil
}

func TestApplySubscriptionsTracksEnabledGroupReferences(t *testing.T) {
	base := &fakeSources{rules: map[string]bool{}, scripts: map[string]bool{
		"sub-sub-47976438-1.js": true, "sub-sub-111-0.js": true,
	}, subs: map[string][]string{}}
	f := &fakeSubscriptionSources{fakeSources: base}
	s, err := NewStore(t.TempDir(), f)
	if err != nil {
		t.Fatal(err)
	}
	g, err := s.Create(Group{Name: "百度", Enabled: true,
		Scripts: []string{"sub-sub-47976438-1.js"}, DomainMode: "only", Domains: []string{"*.baidu.com"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.active[len(f.active)-1]; !reflect.DeepEqual(got, []string{"sub-47976438"}) {
		t.Fatalf("启用组脚本未映射到订阅: %v", got)
	}
	g.Enabled = false
	if _, err := s.Update(g.ID, g); err != nil {
		t.Fatal(err)
	}
	if got := f.active[len(f.active)-1]; len(got) != 0 {
		t.Fatalf("关闭组后订阅仍激活: %v", got)
	}
}
