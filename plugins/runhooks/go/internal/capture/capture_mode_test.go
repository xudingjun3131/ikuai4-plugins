package capture

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/GitterBois/runhooks/internal/store"
)

// 验证按命中需求组返回代理/记录三态, 供 Engine.record 决定记录行为。
func TestGroupCaptureMode(t *testing.T) {
	dir := t.TempDir()
	devicesPath := filepath.Join(dir, "devices.json")
	if err := os.WriteFile(devicesPath, []byte(`[{"ip":"10.10.11.10","mac":"aa:dc:57:17:d2:16"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := NewPolicy(dir, devicesPath, fakeRules{ids: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Set(Config{
		Enabled: true,
		Groups: []GroupCondition{
			{Devices: []Device{{IP: "10.10.11.10"}}, DomainMode: "only", Domains: []string{"record.com"}, CaptureMode: "proxy_record"},
			{Devices: []Device{{IP: "10.10.11.10"}}, DomainMode: "only", Domains: []string{"proxy.com"}, CaptureMode: "proxy_only"},
			{Devices: []Device{{IP: "10.10.11.10"}}, DomainMode: "only", Domains: []string{"off.com"}, CaptureMode: "off"},
			{Devices: []Device{{IP: "10.10.11.10"}}, DomainMode: "only", Domains: []string{"default.com"}}, // 未设模式→默认 proxy_record
		},
	}); err != nil {
		t.Fatal(err)
	}

	mk := func(url string) *store.Flow {
		return &store.Flow{ClientAddr: "10.10.11.10:52341", DstIP: "1.1.1.1",
			Request: store.Message{Method: "GET", URL: url}}
	}
	cases := []struct {
		url      string
		wantMode string
		wantHit  bool
	}{
		{"https://record.com/a", "proxy_record", true},
		{"https://proxy.com/a", "proxy_only", true},
		{"https://off.com/a", "off", true},
		{"https://default.com/a", "proxy_record", true}, // 缺省模式
		{"https://other.com/a", "", false},              // 不命中任何组
	}
	for _, c := range cases {
		mode, hit := p.GroupCaptureMode(mk(c.url))
		if hit != c.wantHit || mode != c.wantMode {
			t.Errorf("%s: got (%q,%v) want (%q,%v)", c.url, mode, hit, c.wantMode, c.wantHit)
		}
	}
}
