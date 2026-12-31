package subscription

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/GitterBois/runhooks/internal/proxy"
)

func newMatcherTestManager(t *testing.T, geoCSV string) *Manager {
	t.Helper()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "subscriptions")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	geoPath := filepath.Join(dir, "geoip.csv")
	if geoCSV != "" {
		if err := os.WriteFile(geoPath, []byte(geoCSV), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return &Manager{
		dataDir:  dataDir,
		subsPath: filepath.Join(dataDir, "subs.json"),
		scope:    proxy.NewScopeStore(filepath.Join(dir, "scope.json"), geoPath),
		log:      slog.Default(),
		stopCh:   make(chan struct{}),
	}
}

func addMatcherTestSub(t *testing.T, m *Manager, id string, enabled bool, parsed *Parsed) {
	t.Helper()
	m.subs = append(m.subs, Sub{ID: id, Enabled: enabled})
	writeMatcherTestParsed(t, m, id, parsed)
}

func writeMatcherTestParsed(t *testing.T, m *Manager, id string, parsed *Parsed) {
	t.Helper()
	data, err := json.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.dataDir, id+".parsed.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertFlowSubscriptions(t *testing.T, m *Manager, want []string, host, path, userAgent, dstIP string) {
	t.Helper()
	got := m.MatchFlow(host, path, userAgent, dstIP)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("MatchFlow(host=%q path=%q ua=%q dstIP=%q) = %v, want %v", host, path, userAgent, dstIP, got, want)
	}
}

func TestManagerMatchFlowAllDimensions(t *testing.T) {
	m := newMatcherTestManager(t, "\"198.51.100.0\",\"198.51.100.255\",\"US\"\n")
	addMatcherTestSub(t, m, "domain", true, &Parsed{Rules: []Rule{
		{Type: "DOMAIN-SUFFIX", Value: "Example.COM"},
		{Type: "USER-AGENT", Value: "Shared"},
	}})
	addMatcherTestSub(t, m, "domain-second", true, &Parsed{Rules: []Rule{
		{Type: "DOMAIN", Value: "www.example.com"},
	}})
	addMatcherTestSub(t, m, "ip", true, &Parsed{Rules: []Rule{
		{Type: "IP-CIDR", Value: "203.0.113.0/24"},
	}})
	addMatcherTestSub(t, m, "ip6", true, &Parsed{Rules: []Rule{
		{Type: "IP-CIDR6", Value: "2001:db8::/32"},
	}})
	addMatcherTestSub(t, m, "path", true, &Parsed{Rules: []Rule{
		{Type: "URL-REGEX", Value: `^https?://api\.example\.com/v1/user`},
	}})
	addMatcherTestSub(t, m, "ua", true, &Parsed{Rules: []Rule{
		{Type: "USER-AGENT", Value: "MyApp"},
	}})
	addMatcherTestSub(t, m, "geo", true, &Parsed{Rules: []Rule{
		{Type: "GEOIP", Value: "us"},
	}})
	addMatcherTestSub(t, m, "engine-host", true, &Parsed{Rules: []Rule{
		{Type: "DOMAIN", Value: "blocked.example", Policy: "REJECT"},
	}})
	addMatcherTestSub(t, m, "engine-host-path", true, &Parsed{Rewrites: []Rewrite{
		{Pattern: `^https?://engine\.test/v1/items.*`, Kind: "request-header", Value: "X-Test: yes"},
	}})
	addMatcherTestSub(t, m, "disabled", false, &Parsed{Rules: []Rule{
		{Type: "DOMAIN", Value: "disabled.example"},
	}})
	m.applyAll()

	tests := []struct {
		name      string
		host      string
		path      string
		userAgent string
		dstIP     string
		want      []string
	}{
		{name: "domain wildcard case and port", host: "WWW.Example.COM:443", want: []string{"domain", "domain-second"}},
		{name: "same subscription returned once", host: "www.example.com", userAgent: "Shared/1.0", want: []string{"domain", "domain-second"}},
		{name: "destination IPv4 CIDR", dstIP: "203.0.113.42", want: []string{"ip"}},
		{name: "destination IPv6 CIDR", dstIP: "2001:db8::1234", want: []string{"ip6"}},
		{name: "path regexp", path: "/v1/user/42", want: []string{"path"}},
		{name: "user agent case insensitive substring", userAgent: "client myapp/2.0", want: []string{"ua"}},
		{name: "geoip", dstIP: "198.51.100.8", want: []string{"geo"}},
		{name: "adapted ssl bypass host", host: "blocked.example", want: []string{"engine-host"}},
		{name: "adapted engine host and path", host: "engine.test", path: "/v1/items/42", want: []string{"engine-host-path"}},
		{name: "engine path is required", host: "engine.test", path: "/other", want: []string{}},
		{name: "engine host is required", host: "other.example", path: "/v1/items/42", want: []string{}},
		{name: "disabled subscription", host: "disabled.example", want: []string{}},
		{name: "no match", host: "unrelated.example", path: "/other", userAgent: "other", dstIP: "192.0.2.1", want: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertFlowSubscriptions(t, m, tt.want, tt.host, tt.path, tt.userAgent, tt.dstIP)
		})
	}
}

func TestManagerMatchFlowCacheRebuildAndEnabled(t *testing.T) {
	m := newMatcherTestManager(t, "")
	addMatcherTestSub(t, m, "cached", true, &Parsed{Rules: []Rule{
		{Type: "DOMAIN", Value: "old.example"},
	}})
	m.applyAll()
	assertFlowSubscriptions(t, m, []string{"cached"}, "old.example", "", "", "")

	// 已发布快照不依赖 parsed.json；即使文件随后损坏，流路径也不重新解析。
	parsedPath := filepath.Join(m.dataDir, "cached.parsed.json")
	if err := os.WriteFile(parsedPath, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	assertFlowSubscriptions(t, m, []string{"cached"}, "old.example", "", "", "")
	assertFlowSubscriptions(t, m, []string{}, "new.example", "", "", "")

	writeMatcherTestParsed(t, m, "cached", &Parsed{Rules: []Rule{
		{Type: "DOMAIN", Value: "new.example"},
	}})
	m.applyAll()
	assertFlowSubscriptions(t, m, []string{}, "old.example", "", "", "")
	assertFlowSubscriptions(t, m, []string{"cached"}, "new.example", "", "", "")

	if err := m.SetEnabled("cached", false); err != nil {
		t.Fatal(err)
	}
	assertFlowSubscriptions(t, m, []string{}, "new.example", "", "", "")
	if err := m.SetEnabled("cached", true); err != nil {
		t.Fatal(err)
	}
	assertFlowSubscriptions(t, m, []string{"cached"}, "new.example", "", "", "")
}

func TestManagerMatchFlowInvalidRegexpAndZeroManager(t *testing.T) {
	m := newMatcherTestManager(t, "")
	addMatcherTestSub(t, m, "bad-regexp", true, &Parsed{Rewrites: []Rewrite{
		{Pattern: `^https?://bad\.example\.com/[`, Kind: "request-header", Value: "X-Test: yes"},
	}})
	m.applyAll()
	assertFlowSubscriptions(t, m, []string{}, "bad.example.com", "/anything", "", "")

	var zero Manager
	assertFlowSubscriptions(t, &zero, []string{}, "any.example", "/any", "any", "192.0.2.1")
}
