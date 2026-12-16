package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/GitterBois/runhooks/internal/capture"
)

// [v1.7.2.3 回归] 需求组取消勾选设备时, 必须把该设备从引流层 devices.json
// 移除, 否则外壳 iptables 继续 REDIRECT 它到引擎, 而记录层已不认它 ->
// bypass(transparent) 隧道直连超时 -> 该设备所有网站打不开(产线 10.10.10.5 实锤)。
// 1.7.2.2 的 ApplyDevices 只做并集追加、从不差集移除, 本测试钉死修复。
func TestGroupsSourcesApplyDevicesDecommission(t *testing.T) {
	dir := t.TempDir()
	dev := filepath.Join(dir, "devices.json")
	flag := filepath.Join(dir, "rules_on")
	if err := os.WriteFile(dev, []byte(`[]`), 0o600); err != nil { t.Fatal(err) }
	s := &groupsSources{devicesPath: dev, rulesFlagPath: flag}

	// 用户手工勾选的设备(不属于任何需求组)必须全程保留
	_ = os.WriteFile(dev, []byte(`[{"ip":"10.0.0.9","mac":"AA:BB:CC:DD:EE:FF","name":"手工添加"}]`), 0o600)

	// STEP1: 组里勾选两台
	both := []capture.Device{
		{IP: "10.10.10.5", MAC: "bc:24:11:86:2f:bb", Name: "win10"},
		{IP: "10.10.11.10", MAC: "aa:dc:57:17:d2:16", Name: "chsi"},
	}
	if err := s.ApplyDevices(both); err != nil { t.Fatal(err) }
	got := readDevices(t, dev)
	if len(got) != 3 { t.Fatalf("STEP1 应 1 手工 + 2 组设备 = 3, got %d", len(got)) }

	// STEP2: 取消勾选 10.10.10.5, 组里只剩 10.10.11.10
	_ = os.WriteFile(flag, []byte("on"), 0o600)
	if err := s.ApplyDevices([]capture.Device{{IP: "10.10.11.10", MAC: "aa:dc:57:17:d2:16", Name: "chsi"}}); err != nil { t.Fatal(err) }
	got = readDevices(t, dev)
	for _, d := range got {
		if d.IP == "10.10.10.5" {
			t.Errorf("取消勾选后 10.10.10.5 仍在引流层: %+v", got)
		}
	}
	if len(got) != 2 { t.Errorf("应保留 1 手工 + 1 组设备 = 2, got %d: %+v", len(got), got) }
	for _, d := range got {
		if d.IP == "10.0.0.9" && (d.MAC != "AA:BB:CC:DD:EE:FF" || d.Name != "手工添加") {
			t.Errorf("用户手工设备被改写: %+v", d)
		}
	}
	if _, err := os.Stat(flag); err == nil {
		t.Error("减设备后应撤掉 rules_on 触发 iptables 重建")
	}

	// STEP3: 组设备清空 -> 移除全部组带入设备, 手工设备仍在
	_ = os.WriteFile(flag, []byte("on"), 0o600)
	if err := s.ApplyDevices(nil); err != nil { t.Fatal(err) }
	got = readDevices(t, dev)
	if len(got) != 1 || got[0].IP != "10.0.0.9" {
		t.Errorf("清空组设备后应只剩手工设备, got %+v", got)
	}
	if _, err := os.Stat(flag); err == nil {
		t.Error("清空组设备后应撤掉 rules_on")
	}

	// STEP4: 幂等 —— 同内容重复应用不撤标记、不抖动
	_ = os.WriteFile(flag, []byte("on"), 0o600)
	if err := s.ApplyDevices(nil); err != nil { t.Fatal(err) }
	if _, err := os.Stat(flag); err != nil {
		t.Error("内容未变时不应撤标记(启动重放不抖动 iptables)")
	}
	// 账本存在且可解析
	lb, err := os.ReadFile(filepath.Join(dir, "group_devices.json"))
	if err != nil { t.Fatalf("账本未落盘: %v", err) }
	var keys []string
	if json.Unmarshal(lb, &keys) != nil { t.Errorf("账本非 JSON: %s", lb) }
}

func readDevices(t *testing.T, p string) []capture.Device {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil { t.Fatal(err) }
	var got []capture.Device
	if err := json.Unmarshal(b, &got); err != nil { t.Fatal(err) }
	return got
}
