package proxy

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/GitterBois/runhooks/internal/capture"
	"github.com/GitterBois/runhooks/internal/store"
)

func newRecordScope(t *testing.T) *ScopeStore {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scope.json")
	if err := os.WriteFile(path, []byte(`{"record_mode":"only","user_agents":["KWPlayer*"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return NewScopeStore(path, "")
}

func baiduFlow() store.Flow {
	return store.Flow{ClientAddr: "10.10.10.5:52341", DstIP: "153.3.238.127",
		Request: store.Message{Method: "GET", URL: "https://sp1.baidu.com/", Headers: map[string][]string{"User-Agent": {"Chrome"}}}}
}

// 线上复现：酷我订阅注入 KWPlayer* 全局白名单，百度的组内流量在到达组匹配前被丢弃。
func TestRecordGroupMatchBypassesOtherSubscriptionRecordFilter(t *testing.T) {
	dir := t.TempDir()
	devicesPath := filepath.Join(dir, "devices.json")
	if err := os.WriteFile(devicesPath, []byte(`[{"ip":"10.10.10.5","mac":"bc:24:11:86:2f:bb","name":"win10"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := capture.NewPolicy(dir, devicesPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Set(capture.Config{Enabled: true, Groups: []capture.GroupCondition{{
		Devices:    []capture.Device{{IP: "10.10.10.5", MAC: "bc:24:11:86:2f:bb"}},
		DomainMode: "only", Domains: []string{"*.baidu.com"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{sink: store.New(10), scope: newRecordScope(t), attributor: p}
	if _, ok := e.record(baiduFlow()); !ok {
		t.Fatal("命中设备+百度域名组的流量被无关 KWPlayer* 白名单提前过滤")
	}
}

// 无需求组时仍按原顺序执行全局记录白名单，不能修成一律绕过。
func TestRecordLegacyStillHonorsGlobalRecordFilter(t *testing.T) {
	dir := t.TempDir()
	p, err := capture.NewPolicy(dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Set(capture.Config{Enabled: true, Devices: []capture.Device{{IP: "10.10.10.5"}}, DomainMode: "all"}); err != nil {
		t.Fatal(err)
	}
	e := &Engine{sink: store.New(10), scope: newRecordScope(t), attributor: p}
	if _, ok := e.record(baiduFlow()); ok {
		t.Fatal("无组旧语义下，非 KWPlayer UA 应继续被全局白名单过滤")
	}
	f := baiduFlow()
	f.Request.Headers["User-Agent"] = []string{"KWPlayer*"}
	if _, ok := e.record(f); !ok {
		t.Fatal("无组旧语义下，KWPlayer UA 应正常记录")
	}
}
