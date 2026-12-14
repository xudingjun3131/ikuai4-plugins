package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/GitterBois/runhooks/internal/capture"
)

// [devices-source] 回归：设备数曾完全由 /api/flows 的历史流聚合，
// 清空流/重启/记录条件未命中就会显示 0 设备。本测试锁死权威端点行为。
func TestDevicesHandler_AuthoritativeSelectedDevices(t *testing.T) {
	dir := t.TempDir()
	dp := filepath.Join(dir, "devices.json")
	if err := os.WriteFile(dp, []byte(`[{"ip":"10.10.11.10","mac":"aa:dc:57:17:d2:16","name":"学信网终端"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := capture.NewPolicy(dir, dp, nil)
	if err != nil {
		t.Fatal(err)
	}
	changes := 0
	p.SetOnConfigChange(func() { changes++ })

	cfg := capture.Config{
		Enabled:    true,
		Devices:    []capture.Device{{IP: "10.10.11.10", MAC: "aa:dc:57:17:d2:16", Name: "学信网终端"}},
		RuleIDs:    []string{"r1"},
		DomainMode: "only",
		Domains:    []string{"my.chsi.com.cn"},
	}
	if _, err := p.Set(cfg); err != nil {
		t.Fatal(err)
	}
	if changes != 1 {
		t.Fatalf("Set 未触发配置变更广播, changes=%d", changes)
	}

	rr := httptest.NewRecorder()
	devicesHandler(p)(rr, httptest.NewRequest(http.MethodGet, "/api/devices", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var got struct {
		Devices      []map[string]any `json:"devices"`
		DeviceCount  int              `json:"device_count"`
		Scope        string           `json:"scope"`
		Enabled      bool             `json:"enabled"`
		KnownDevices []map[string]any `json:"known_devices"`
		Source       string           `json:"source"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.DeviceCount != 1 || got.Scope != "selected" || !got.Enabled {
		t.Fatalf("device_count=%d scope=%s enabled=%v", got.DeviceCount, got.Scope, got.Enabled)
	}
	if got.Source != "capture_policy" {
		t.Fatalf("source=%q", got.Source)
	}
	if len(got.Devices) != 1 || got.Devices[0]["ip"] != "10.10.11.10" {
		t.Fatalf("devices=%+v", got.Devices)
	}
	if got.Devices[0]["known"] != true || got.Devices[0]["selected"] != true {
		t.Fatalf("flags=%+v", got.Devices[0])
	}

	// 清空历史流(DELETE /api/flows)是 store 层动作，不影响配置层设备；
	// 这里直接验证重新读取仍然稳定返回 1 台。
	rr2 := httptest.NewRecorder()
	devicesHandler(p)(rr2, httptest.NewRequest(http.MethodGet, "/api/devices", nil))
	if !json.Valid(rr2.Body.Bytes()) || rr2.Code != http.StatusOK {
		t.Fatalf("二次读取异常 status=%d", rr2.Code)
	}
	var again struct{ DeviceCount int `json:"device_count"` }
	_ = json.Unmarshal(rr2.Body.Bytes(), &again)
	if again.DeviceCount != 1 {
		t.Fatalf("二次读取 device_count=%d", again.DeviceCount)
	}
}

func TestDevicesHandler_AllScopeFallsBackToKnown(t *testing.T) {
	dir := t.TempDir()
	dp := filepath.Join(dir, "devices.json")
	if err := os.WriteFile(dp, []byte(`[{"ip":"10.10.11.10","mac":"aa:dc:57:17:d2:16"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := capture.NewPolicy(dir, dp, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Set(capture.Config{Enabled: true, DomainMode: "all"}); err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	devicesHandler(p)(rr, httptest.NewRequest(http.MethodGet, "/api/devices", nil))
	var got struct {
		Devices     []map[string]any `json:"devices"`
		Scope       string           `json:"scope"`
		DeviceCount int              `json:"device_count"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Scope != "all" || got.DeviceCount != 1 {
		t.Fatalf("scope=%s count=%d, 期望回退到已登记设备表", got.Scope, got.DeviceCount)
	}
	if len(got.Devices) != 1 || got.Devices[0]["ip"] != "10.10.11.10" {
		t.Fatalf("devices=%+v", got.Devices)
	}
}
