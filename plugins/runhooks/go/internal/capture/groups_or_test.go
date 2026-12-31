package capture

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/GitterBois/runhooks/internal/store"
)

// [v1.7.2.2] 需求组彼此独立: 组内各维度 AND, 组间 OR。
// 这是产线「两组 + 两设备、会话恒 0」的直接回归测试。两个组各自带
// 设备/规则/域名, 任何一条流只要满足其中一个组就应保留; 尤其不能让
// A 组的规则去约束 B 组的设备流量。
func TestPolicyGroupsIndependentOR(t *testing.T) {
	dir := t.TempDir()
	devicesPath := filepath.Join(dir, "devices.json")
	if err := os.WriteFile(devicesPath, []byte(`[
		{"ip":"10.10.11.10","mac":"aa:dc:57:17:d2:16","name":"学信网终端"},
		{"ip":"10.10.10.5","mac":"bc:24:11:86:2f:bb","name":"win10"}
	]`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := NewPolicy(dir, devicesPath, fakeRules{ids: []string{"imp-666", "sub-baidu-0"}})
	if err != nil {
		t.Fatal(err)
	}
	p.SetSubscriptionMatcher(fakeSubs{ids: []string{"baidu"}})

	cfg, err := p.Set(Config{
		Enabled: true,
		Groups: []GroupCondition{
			{ // A 组: 学信网, 设备 10.10.11.10, 规则 imp-666, 域名 chsi
				Devices:    []Device{{IP: "10.10.11.10"}},
				RuleIDs:    []string{"imp-666"},
				DomainMode: "only", Domains: []string{"my.chsi.com.cn"},
			},
			{ // B 组: win10, 设备 10.10.10.5, 域名 baidu(不引用 A 组规则)
				Devices:    []Device{{IP: "10.10.10.5"}},
				DomainMode: "only", Domains: []string{"*.baidu.com"},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Groups) != 2 {
		t.Fatalf("Groups = %d, want 2", len(cfg.Groups))
	}

	mk := func(ip, url string) store.Flow {
		return store.Flow{ClientAddr: ip + ":52341", DstIP: "1.1.1.1",
			Request: store.Message{Method: "GET", URL: url}}
	}

	cases := []struct {
		name string
		ip   string
		url  string
		want bool
	}{
		{"A组:学信网终端访问学信网域名+命中规则", "10.10.11.10", "https://my.chsi.com.cn/x", true},
		{"B组:win10访问百度域名(不命中A组规则也应记录)", "10.10.10.5", "https://pan.baidu.com/x", true},
		{"组内AND: win10访问学信网域名, B组域名不符且A组设备不符", "10.10.10.5", "https://my.chsi.com.cn/x", false},
		{"不相干设备+不相干域名", "10.10.10.99", "https://example.com/x", false},
	}
	for _, c := range cases {
		f := mk(c.ip, c.url)
		if got := p.Attribut(&f); got != c.want {
			t.Errorf("%s: Attribut = %v, want %v (ruleIDs=%v)", c.name, got, c.want, f.Attribution.RuleIDs)
		}
	}
}

// 设备可以在多个组间重叠: 同一设备命中任一组的条件都算, 且不因
// 出现在两组就被去重后误判。
func TestPolicyGroupsDeviceOverlap(t *testing.T) {
	dir := t.TempDir()
	devicesPath := filepath.Join(dir, "devices.json")
	if err := os.WriteFile(devicesPath, []byte(`[{"ip":"10.0.0.9","name":"共享终端"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := NewPolicy(dir, devicesPath, fakeRules{ids: []string{"r-a", "r-b"}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Set(Config{
		Enabled: true,
		Groups: []GroupCondition{
			{Devices: []Device{{IP: "10.0.0.9"}}, RuleIDs: []string{"r-a"}, DomainMode: "only", Domains: []string{"a.com"}},
			{Devices: []Device{{IP: "10.0.0.9"}}, RuleIDs: []string{"r-b"}, DomainMode: "only", Domains: []string{"b.com"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"a.com", "b.com"} {
		f := store.Flow{ClientAddr: "10.0.0.9:1", DstIP: "1.1.1.1",
			Request: store.Message{Method: "GET", URL: "https://" + host + "/x"}}
		if !p.Attribut(&f) {
			t.Errorf("重叠设备访问 %s 应命中某一组被记录", host)
		}
	}
}

// 旧配置(无 Groups)行为不变, 避免升级后 /api/capture/policy 手工配置回退。
func TestPolicyGroupsEmptyFallsBackToLegacyAND(t *testing.T) {
	dir := t.TempDir()
	p, err := NewPolicy(dir, "", fakeRules{ids: []string{"r1"}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Set(Config{Enabled: true, Devices: []Device{{IP: "10.0.0.1"}},
		RuleIDs: []string{"r1"}, DomainMode: "only", Domains: []string{"a.com"}})
	if err != nil {
		t.Fatal(err)
	}
	f := store.Flow{ClientAddr: "10.0.0.1:1", DstIP: "1.1.1.1",
		Request: store.Message{Method: "GET", URL: "https://a.com/x"}}
	if !p.Attribut(&f) {
		t.Error("legacy 合并条件: 全维度命中应记录")
	}
	f = store.Flow{ClientAddr: "10.0.0.2:1", DstIP: "1.1.1.1",
		Request: store.Message{Method: "GET", URL: "https://a.com/x"}}
	if p.Attribut(&f) {
		t.Error("legacy 合并条件: 设备不符应拒绝")
	}
}

// 组条件随 Set 落盘并能在重启后恢复(load 归一化保留 Groups)。
func TestPolicyGroupsPersistAndReload(t *testing.T) {
	dir := t.TempDir()
	p, err := NewPolicy(dir, "", fakeRules{ids: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	in := Config{Enabled: true, Groups: []GroupCondition{
		{Devices: []Device{{IP: "10.0.0.1"}}, DomainMode: "only", Domains: []string{"*.A.com", "*.a.com"}},
	}}
	if _, err := p.Set(in); err != nil {
		t.Fatal(err)
	}
	p2, err := NewPolicy(dir, "", fakeRules{ids: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	got := p2.Get()
	if len(got.Groups) != 1 || len(got.Groups[0].Domains) != 1 || got.Groups[0].Domains[0] != "*.a.com" {
		t.Fatalf("重载后 Groups = %+v", got.Groups)
	}
}
