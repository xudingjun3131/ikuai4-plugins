package core

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

func Test_Bypass_ClassifyBuiltin(t *testing.T) {
	g := NewBypassGuard(nil)
	cases := []struct {
		domain string
		want   Category
	}{
		{"dns.google", CatEncryptedDNS},
		{"sub.dns.google", CatEncryptedDNS},
		{"cloudflare-dns.com", CatEncryptedDNS},
		{"dns.adguard-dns.com", CatEncryptedDNS},
		{"doh.360.cn", CatEncryptedDNS},
		{"torproject.org", CatProxyBypass},
		{"dist.torproject.org", CatProxyBypass},
		{"nordvpn.com", CatProxyBypass},
		{"example.com", CatUnknown},
		{"notdns.google.evil.com", CatUnknown},
	}
	for _, c := range cases {
		got, label := g.Classify(c.domain)
		if got != c.want {
			t.Errorf("Classify(%q) = %q, want %q", c.domain, got, c.want)
		}
		if c.want != CatUnknown && label == "" {
			t.Errorf("Classify(%q) 命中但无标签", c.domain)
		}
	}
}

func Test_Bypass_CountsAndEntries(t *testing.T) {
	g := NewBypassGuard(nil)
	counts := g.Counts()
	if counts[string(CatEncryptedDNS)] < 20 || counts[string(CatProxyBypass)] < 15 {
		t.Fatalf("内置分类条目太少: %v", counts)
	}
	entries := g.Entries()
	if len(entries) != counts[string(CatEncryptedDNS)]+counts[string(CatProxyBypass)] {
		t.Fatalf("Entries 数量与 Counts 不一致: %d vs %v", len(entries), counts)
	}
	for i := 1; i < len(entries); i++ {
		if entries[i-1].Domain >= entries[i].Domain {
			t.Fatalf("Entries 未确定性排序: %q >= %q", entries[i-1].Domain, entries[i].Domain)
		}
	}
}

func Test_Bypass_CustomExtraAndLongestSuffix(t *testing.T) {
	g := NewBypassGuard([]string{"MY-VPN.EXAMPLE.COM", "bad/domain", "my-vpn.example.com", "corp.example.com"})
	extras := g.Extras()
	if len(extras) != 2 {
		t.Fatalf("非法/重复域名未过滤: %v", extras)
	}
	if cat, label := g.Classify("host.my-vpn.example.com"); cat != CatProxyBypass || label != "自定义防绕过" {
		t.Fatalf("自定义域名未命中或最长后缀失效: cat=%q label=%q", cat, label)
	}
	// 内置条目不能被自定义覆盖掉
	if cat, _ := g.Classify("dns.google"); cat != CatEncryptedDNS {
		t.Fatalf("SetExtra 把内置条目弄丢了: %q", cat)
	}
}

func Test_Bypass_ConcurrentSetAndClassify(t *testing.T) {
	g := NewBypassGuard(nil)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			g.SetExtra([]string{fmt.Sprintf("vpn%d.example.com", n)})
			for j := 0; j < 50; j++ {
				g.Classify("dns.google")
				g.Counts()
			}
		}(i)
	}
	wg.Wait()
	if cat, _ := g.Classify("dns.google"); cat != CatEncryptedDNS {
		t.Fatalf("并发 SetExtra 后内置条目丢失: %q", cat)
	}
}

func Test_SafeSearch_Targets(t *testing.T) {
	cases := map[string]string{
		"google.com":     "forcesafesearch.google.com",
		"www.google.com": "forcesafesearch.google.com",
		"youtube.com":    "restrict.youtube.com",
		"www.bing.com":   "strict.bing.com",
		"duckduckgo.com": "safe.duckduckgo.com",
	}
	for d, want := range cases {
		got, ok := SafeSearchTarget(d)
		if !ok || got != want {
			t.Errorf("SafeSearchTarget(%q) = %q,%v want %q", d, got, ok, want)
		}
	}
	if _, ok := SafeSearchTarget(strings.ToUpper("GOOGLE.COM")); !ok {
		t.Error("大小写归一化失效")
	}
	if _, ok := SafeSearchTarget("example.com"); ok {
		t.Error("未配置的域名不应重写")
	}
	all := SafeSearchTargets()
	if len(all) < 10 {
		t.Fatalf("安全搜索映射表过少: %d", len(all))
	}
	delete(all, "google.com")
	if _, ok := SafeSearchTarget("google.com"); !ok {
		t.Error("SafeSearchTargets 返回了内部 map 引用(可被外部改坏)")
	}
}
