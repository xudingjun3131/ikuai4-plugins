package capture

import "testing"

// [groups v1.6] 需求组的域名维度: 精确 / *.后缀 / .后缀 三种写法都要命中。
func TestDomainsContain(t *testing.T) {
	cases := []struct {
		patterns []string
		host     string
		want     bool
	}{
		{[]string{"my.chsi.com.cn"}, "my.chsi.com.cn", true},
		{[]string{"*.chsi.com.cn"}, "my.chsi.com.cn", true},
		{[]string{".chsi.com.cn"}, "my.chsi.com.cn", true},
		{[]string{"*.chsi.com.cn"}, "chsi.com.cn", true},
		{[]string{"example.com"}, "notexample.com", false},
		{[]string{"a.com"}, "b.com", false},
		{[]string{"MY.CHSI.COM.CN"}, "my.chsi.com.cn", true},
		{nil, "my.chsi.com.cn", false},
	}
	for _, c := range cases {
		if got := domainsContain(c.patterns, c.host); got != c.want {
			t.Errorf("domainsContain(%v, %q) = %v, want %v", c.patterns, c.host, got, c.want)
		}
	}
}

func TestNormalizeConfigDomainMode(t *testing.T) {
	cfg, err := normalizeConfig(Config{Enabled: true, DomainMode: "only", Domains: []string{"*.A.com", "*.a.com", "", "b.com"}})
	if err != nil {
		t.Fatalf("normalizeConfig: %v", err)
	}
	if cfg.DomainMode != "only" {
		t.Errorf("DomainMode = %q", cfg.DomainMode)
	}
	if len(cfg.Domains) != 2 {
		t.Errorf("Domains = %v, want 2 deduped entries", cfg.Domains)
	}
	if _, err := normalizeConfig(Config{DomainMode: "bad"}); err == nil {
		t.Error("invalid domain_mode should be rejected")
	}
}
