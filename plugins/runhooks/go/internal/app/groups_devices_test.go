package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/GitterBois/runhooks/internal/capture"
)

// [v1.7.2.2] 需求组设备并集写回引流层 devices.json: 保留用户已有设备、
// 追加组设备、按 IP|MAC 去重(设备可重叠)、内容不变不抖动、撤 rules_on。
func TestGroupsSourcesApplyDevices(t *testing.T) {
	dir := t.TempDir()
	dev := filepath.Join(dir, "devices.json")
	flag := filepath.Join(dir, "rules_on")
	// 用户在设置页勾选的既有设备(不属于任何需求组)必须保留
	if err := os.WriteFile(dev, []byte(`[{"ip":"10.0.0.9","mac":"AA:BB:CC:DD:EE:FF","name":"手工添加"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(flag, []byte("on"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &groupsSources{devicesPath: dev, rulesFlagPath: flag}
	groupDevs := []capture.Device{
		{IP: "10.0.0.1", MAC: "aa:dc:57:17:d2:16", Name: "学信网终端"},
		{IP: "10.0.0.2", MAC: "bc:24:11:86:2f:bb", Name: "win10"},
		{IP: "10.0.0.1", MAC: "aa:dc:57:17:d2:16", Name: "学信网终端"}, // 重叠设备: 应去重
	}
	if err := s.ApplyDevices(groupDevs); err != nil {
		t.Fatal(err)
	}
	var got []capture.Device
	b, _ := os.ReadFile(dev)
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("devices.json 应 1 台手工 + 2 台组设备(重叠去重) = 3, got %d: %s", len(got), b)
	}
	if got[0].IP != "10.0.0.9" || got[0].Name != "手工添加" || got[0].MAC != "AA:BB:CC:DD:EE:FF" {
		t.Errorf("用户手工设备被覆盖/改写(大小写也应原样保留): %+v", got[0])
	}
	if _, err := os.Stat(flag); !os.IsNotExist(err) {
		t.Error("引流设备变化后应撤掉 rules_on 标记, 触发外壳重建 iptables")
	}
	// 原子写: 不留 .tmp
	if _, err := os.Stat(dev + ".tmp"); !os.IsNotExist(err) {
		t.Error("残留 .tmp 文件")
	}

	// 幂等: 同样内容再写一次不应重新创建/删除标记(不抖动规则)
	if err := os.WriteFile(flag, []byte("on"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyDevices(groupDevs); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(flag); err != nil {
		t.Error("内容未变化时不应撤标记(否则每次启动重放都抖动 iptables)")
	}
}

// 同一 IP 一个带 MAC 一个不带, 必须合成一条(否则 iptables 生成重复 REDIRECT),
// 且不带 MAC 的那条应把 MAC 补全、用户已有设备的大小写保持不变。
func TestGroupsSourcesApplyDevicesSameIPNoDup(t *testing.T) {
	dir := t.TempDir()
	dev := filepath.Join(dir, "devices.json")
	if err := os.WriteFile(dev, []byte(`[{"ip":"10.0.0.1","mac":"AA:BB:CC:DD:EE:FF","name":"已有"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &groupsSources{devicesPath: dev}
	if err := s.ApplyDevices([]capture.Device{
		{IP: "10.0.0.1"},                    // 同 IP 无 MAC: 不新增, 补全到已有条目
		{IP: "10.0.0.2", Name: "新设备"},     // 新 IP: 追加
	}); err != nil {
		t.Fatal(err)
	}
	var got []capture.Device
	b, _ := os.ReadFile(dev)
	_ = json.Unmarshal(b, &got)
	if len(got) != 2 {
		t.Fatalf("同 IP 应去重为 2 台, got %d: %s", len(got), b)
	}
	if got[0].MAC != "AA:BB:CC:DD:EE:FF" {
		t.Errorf("已有设备 MAC 大小写被改写: %+v", got[0])
	}
	if got[1].IP != "10.0.0.2" {
		t.Errorf("新设备未追加: %+v", got[1])
	}
}

// 组全禁用时设备并集为空: 不应清空 devices.json 里用户手工设备。
func TestGroupsSourcesApplyDevicesEmptyKeepsExisting(t *testing.T) {
	dir := t.TempDir()
	dev := filepath.Join(dir, "devices.json")
	orig := `[{"ip":"10.0.0.9","name":"手工"}]`
	if err := os.WriteFile(dev, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &groupsSources{devicesPath: dev}
	if err := s.ApplyDevices(nil); err != nil {
		t.Fatal(err)
	}
	var got []capture.Device
	b, _ := os.ReadFile(dev)
	_ = json.Unmarshal(b, &got)
	if len(got) != 1 || got[0].IP != "10.0.0.9" {
		t.Errorf("空组设备不应清空用户手工设备: %s", b)
	}
}
