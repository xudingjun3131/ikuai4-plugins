package capture

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/GitterBois/runhooks/internal/store"
)

// newOffPolicy 造一个带设备表的需求组策略。
// 设备表: 10.10.11.10(平板) / 10.10.11.11(另一台设备)
func newOffPolicy(t *testing.T, groups []GroupCondition) *Policy {
	t.Helper()
	dir := t.TempDir()
	devicesPath := filepath.Join(dir, "devices.json")
	devices := `[{"ip":"10.10.11.10","mac":"aa:dc:57:17:d2:16"},{"ip":"10.10.11.11","mac":"aa:dc:57:17:d2:17"}]`
	if err := os.WriteFile(devicesPath, []byte(devices), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := NewPolicy(dir, devicesPath, fakeRules{ids: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Set(Config{Enabled: true, Groups: groups}); err != nil {
		t.Fatal(err)
	}
	return p
}

// [v1.7.2.24] 需求组「不代理不记录」(off) 的连接层判定:
// (客户端IP, 域名) 落在 off 组 → true, 该连接必须隧道直通。
func TestGroupOffBypass(t *testing.T) {
	p := newOffPolicy(t, []GroupCondition{
		// off 组: 平板 + *.youban.com
		{Devices: []Device{{IP: "10.10.11.10"}}, DomainMode: "only", Domains: []string{"*.youban.com"}, CaptureMode: "off"},
		// 非 off 组: 同一台设备 + 另一个域名
		{Devices: []Device{{IP: "10.10.11.10"}}, DomainMode: "only", Domains: []string{"record.com"}, CaptureMode: "proxy_record"},
	})

	cases := []struct {
		name      string
		clientIP  string
		host      string
		wantBypas bool
	}{
		{"off 组设备 + off 组域名", "10.10.11.10", "xbluser.youban.com", true},
		{"off 组设备 + 通配根域", "10.10.11.10", "youban.com", true},
		{"off 组设备 + 非 off 组域名", "10.10.11.10", "record.com", false},
		{"非 off 组设备 + off 组域名", "10.10.11.11", "xbluser.youban.com", false},
		{"off 组设备 + 无关域名", "10.10.11.10", "example.com", false},
		{"空客户端 IP", "", "xbluser.youban.com", false},
		{"空域名", "10.10.11.10", "", false},
	}
	for _, c := range cases {
		if got := p.GroupOffBypass(c.clientIP, c.host); got != c.wantBypas {
			t.Errorf("%s: GroupOffBypass(%q,%q) = %v, want %v",
				c.name, c.clientIP, c.host, got, c.wantBypas)
		}
	}
}

// [v1.7.2.24] off 组按 MAC/名称选设备时, 连接层靠设备表反查 IP→MAC 也要命中。
func TestGroupOffBypassDeviceTableLookup(t *testing.T) {
	p := newOffPolicy(t, []GroupCondition{
		{Devices: []Device{{MAC: "aa:dc:57:17:d2:16"}}, DomainMode: "only", Domains: []string{"youban.com"}, CaptureMode: "off"},
	})
	if !p.GroupOffBypass("10.10.11.10", "youban.com") {
		t.Error("按 MAC 选设备的 off 组: 设备表反查后应命中")
	}
	if p.GroupOffBypass("10.10.11.11", "youban.com") {
		t.Error("按 MAC 选设备的 off 组: 非该设备不应命中")
	}
}

// [v1.7.2.24] off 组选「全部域名」时连接层不生效(没有明确域名清单),
// 但记录层仍按三态执行「不记录」。
func TestGroupOffBypassDomainModeAll(t *testing.T) {
	p := newOffPolicy(t, []GroupCondition{
		{Devices: []Device{{IP: "10.10.11.10"}}, DomainMode: "all", CaptureMode: "off"},
	})
	if p.GroupOffBypass("10.10.11.10", "anything.com") {
		t.Error("off 组选「全部域名」时连接层不应生效")
	}
}

// [v1.7.2.24] 多组命中时取最严格的三态: off 优先于 proxy_only/proxy_record,
// 且与组在列表里的顺序无关(旧实现返回第一个命中组, 换个顺序语义就变)。
func TestGroupCaptureModeStrictestWins(t *testing.T) {
	mk := func(url string) *store.Flow {
		return &store.Flow{ClientAddr: "10.10.11.10:52341", DstIP: "1.1.1.1",
			Request: store.Message{Method: "GET", URL: url}}
	}
	offGroup := GroupCondition{
		Devices: []Device{{IP: "10.10.11.10"}}, DomainMode: "only",
		Domains: []string{"both.com"}, CaptureMode: "off",
	}
	recGroup := GroupCondition{
		Devices: []Device{{IP: "10.10.11.10"}}, DomainMode: "only",
		Domains: []string{"both.com"}, CaptureMode: "proxy_record",
	}

	// off 组排在前面
	p1 := newOffPolicy(t, []GroupCondition{offGroup, recGroup})
	if mode, hit := p1.GroupCaptureMode(mk("https://both.com/a")); !hit || mode != "off" {
		t.Errorf("off 组在前: got (%q,%v) want (off,true)", mode, hit)
	}
	// rec 组排在前面 —— 结果必须一样
	p2 := newOffPolicy(t, []GroupCondition{recGroup, offGroup})
	if mode, hit := p2.GroupCaptureMode(mk("https://both.com/a")); !hit || mode != "off" {
		t.Errorf("rec 组在前: got (%q,%v) want (off,true)", mode, hit)
	}

	// proxy_only 与 proxy_record 同时命中 → 取 proxy_only
	p3 := newOffPolicy(t, []GroupCondition{
		{Devices: []Device{{IP: "10.10.11.10"}}, DomainMode: "only", Domains: []string{"both.com"}, CaptureMode: "proxy_record"},
		{Devices: []Device{{IP: "10.10.11.10"}}, DomainMode: "only", Domains: []string{"both.com"}, CaptureMode: "proxy_only"},
	})
	if mode, _ := p3.GroupCaptureMode(mk("https://both.com/a")); mode != "proxy_only" {
		t.Errorf("proxy_only 与 proxy_record 同时命中: got %q want proxy_only", mode)
	}
}

// [v1.7.2.24] 未启用任何组时, 连接层与记录层都不应有任何 off 语义。
func TestGroupOffBypassDisabled(t *testing.T) {
	dir := t.TempDir()
	p, err := NewPolicy(dir, "", fakeRules{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Set(Config{Enabled: false}); err != nil {
		t.Fatal(err)
	}
	if p.GroupOffBypass("10.10.11.10", "youban.com") {
		t.Error("策略未启用时不应有任何 off 排除")
	}
}
