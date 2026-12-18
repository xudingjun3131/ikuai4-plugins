package groups

import (
	"reflect"
	"testing"

	"github.com/GitterBois/runhooks/internal/capture"
)

// 验证「只代理不记录 / 又代理又记录 / 不代理不记录」三态:
// ① off 组域名不进解密白名单; ② capture_mode 正确传递到组条件。
func TestCaptureModeScopeAndEffective(t *testing.T) {
	f := &fakeSources{rules: map[string]bool{}, scripts: map[string]bool{}, subs: map[string][]string{}}
	s, err := NewStore(t.TempDir(), f)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	// 三个启用组: 各一种模式, 各带一个 only 域名
	if _, err := s.Create(Group{Name: "R", Enabled: true, CaptureMode: "proxy_record", DomainMode: "only", Domains: []string{"record.com"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(Group{Name: "P", Enabled: true, CaptureMode: "proxy_only", DomainMode: "only", Domains: []string{"proxy.com"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(Group{Name: "O", Enabled: true, CaptureMode: "off", DomainMode: "only", Domains: []string{"off.com"}}); err != nil {
		t.Fatal(err)
	}

	// ① off 组域名被排除出解密白名单, proxy_record/proxy_only 保留
	scope := effectiveScopeDomains(s.List())
	want := []string{"record.com", "proxy.com"}
	if !reflect.DeepEqual(scope, want) {
		t.Fatalf("解密白名单错误: got %v want %v", scope, want)
	}

	// ② capture_mode 逐组传递到 GroupCondition
	cfg := s.Effective()
	if len(cfg.Groups) != 3 {
		t.Fatalf("组条件数错误: %d", len(cfg.Groups))
	}
	modes := map[string]string{}
	for _, g := range cfg.Groups {
		for _, d := range g.Domains {
			modes[d] = g.CaptureMode
		}
	}
	if modes["record.com"] != "proxy_record" || modes["proxy.com"] != "proxy_only" || modes["off.com"] != "off" {
		t.Fatalf("capture_mode 传递错误: %+v", modes)
	}

	// ③ 未设置 capture_mode 时默认 proxy_record
	if _, err := s.Create(Group{Name: "D", Enabled: true, DomainMode: "only", Domains: []string{"def.com"}}); err != nil {
		t.Fatal(err)
	}
	def := effectiveFrom(s.List())
	for _, g := range def.Groups {
		for _, d := range g.Domains {
			if d == "def.com" && g.CaptureMode != "proxy_record" {
				t.Fatalf("缺省 capture_mode 应为 proxy_record: %+v", g)
			}
		}
	}
	_ = capture.Config{}
}
