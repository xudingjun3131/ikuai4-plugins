package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ikuai4/netfence/internal/core"
)

func v120do(s *Server, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	}
	s.Handler().ServeHTTP(rec, r)
	return rec
}

func Test_API_v120_ControlsGetPutValidation(t *testing.T) {
	s, dir := newTestServer(t)
	rec := v120do(s, http.MethodGet, "/api/controls", "")
	if rec.Code != 200 {
		t.Fatalf("GET /api/controls = %d", rec.Code)
	}
	var c core.Controls
	if err := json.Unmarshal(rec.Body.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	if c.SafeSearch || c.BlockBypass {
		t.Fatalf("默认开关应全关: %+v", c)
	}

	rec = v120do(s, http.MethodPut, "/api/controls",
		`{"safe_search":true,"block_bypass":true,"extra_bypass_domains":["VPN.Example.COM","vpn.example.com"]}`)
	if rec.Code != 200 {
		t.Fatalf("PUT /api/controls = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["ok"] != true {
		t.Fatalf("PUT 未返回 ok: %s", rec.Body.String())
	}
	got := s.eng.ControlsSnapshot()
	if !got.SafeSearch || !got.BlockBypass || len(got.ExtraBypassDomains) != 1 ||
		got.ExtraBypassDomains[0] != "vpn.example.com" {
		t.Fatalf("保存后引擎快照不对: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "controls.json")); err != nil {
		t.Fatalf("controls.json 未落盘: %v", err)
	}
	// 非法域名 400, 且不改变已保存的值
	rec = v120do(s, http.MethodPut, "/api/controls", `{"extra_bypass_domains":["bad/domain"]}`)
	if rec.Code != 400 {
		t.Fatalf("非法域名应 400, got %d", rec.Code)
	}
	if !s.eng.ControlsSnapshot().SafeSearch {
		t.Fatal("失败的 PUT 把已保存的开关冲掉了")
	}
	// 只读语义: DELETE 405 + Allow
	rec = v120do(s, http.MethodDelete, "/api/controls", "")
	if rec.Code != 405 || rec.Header().Get("Allow") == "" {
		t.Fatalf("DELETE 应 405 且带 Allow, got %d %q", rec.Code, rec.Header().Get("Allow"))
	}
}

func Test_API_v120_BypassReadOnly(t *testing.T) {
	s, _ := newTestServer(t)
	rec := v120do(s, http.MethodGet, "/api/bypass", "")
	if rec.Code != 200 {
		t.Fatalf("GET /api/bypass = %d", rec.Code)
	}
	var d map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	cats, _ := d["categories"].(map[string]any)
	if cats["encrypted_dns"].(float64) < 20 || cats["proxy_bypass"].(float64) < 15 {
		t.Fatalf("分类统计异常: %v", cats)
	}
	entries, _ := d["entries"].([]any)
	if len(entries) < 35 {
		t.Fatalf("内置条目太少: %d", len(entries))
	}
	lists, _ := d["upstream_lists"].(map[string]any)
	if strings.Contains(lists["hagezi_doh_vpn_tor_proxy_bypass"].(string), "doh-vpn-proxy-bypass") == false {
		t.Fatalf("上游清单 URL 缺失: %v", lists)
	}
	targets, _ := d["safe_search_targets"].(map[string]any)
	if targets["google.com"] != "forcesafesearch.google.com" {
		t.Fatalf("安全搜索映射缺失: %v", targets)
	}
	if r := v120do(s, http.MethodPost, "/api/bypass", `{}`); r.Code != 405 {
		t.Fatalf("POST /api/bypass 应 405, got %d", r.Code)
	}
}

// fakeLegacyPath 复刻加固固件形态: PATH 里只有 iptables, 没有 nft。
// 返回的 log 文件记录引擎实际下发的每一条 iptables 命令。
func fakeLegacyPath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "iptables.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"" + logPath + "\"\n" +
		"for a in \"$@\"; do if [ \"$a\" = \"-C\" ]; then exit 1; fi; done\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "iptables"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return logPath
}

func Test_API_v120_ACLReportsFirmwareBackend(t *testing.T) {
	fakeLegacyPath(t)
	s, _ := newTestServer(t)
	rec := v120do(s, http.MethodGet, "/api/acl", "")
	if rec.Code != 200 {
		t.Fatalf("GET /api/acl = %d", rec.Code)
	}
	var d map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if d["backend"] != string(core.BackendIPTables) || d["nftables_available"] != false {
		t.Fatalf("后端探测不对: backend=%v nftables_available=%v", d["backend"], d["nftables_available"])
	}
	legacy, _ := d["ruleset_legacy"].(string)
	if !strings.Contains(legacy, "NETFENCE_FWD") || !strings.Contains(legacy, "*filter") {
		t.Fatalf("未给出 iptables-legacy 预览: %s", legacy)
	}
	nft, _ := d["ruleset"].(string)
	if !strings.Contains(nft, "table inet") {
		t.Fatalf("nft 预览仍应保留: %s", nft)
	}
	// 纯文本默认给当前后端(legacy), 显式 backend=nftables 可切回
	text := v120do(s, http.MethodGet, "/api/acl?format=text", "").Body.String()
	if !strings.Contains(text, "*filter") {
		t.Fatalf("format=text 未按当前后端返回: %s", text)
	}
	text2 := v120do(s, http.MethodGet, "/api/acl?format=text&backend=nftables", "").Body.String()
	if !strings.Contains(text2, "table inet") {
		t.Fatalf("backend=nftables 未生效: %s", text2)
	}
}

func Test_API_v120_ACLApplyLegacyEndToEnd(t *testing.T) {
	logPath := fakeLegacyPath(t)
	s, dir := newTestServer(t)
	// 放一条威胁情报 IP, 让下发规则里确实出现 DROP(非空集合才有意义)
	if err := os.MkdirAll(filepath.Join(dir, "threat"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "threat", "feed.txt"),
		[]byte("203.0.113.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.eng.Reload(dir); err != nil {
		t.Fatal(err)
	}
	// 无二次确认必须拒绝
	if r := v120do(s, http.MethodPost, "/api/acl/apply", `{"confirm":false}`); r.Code != 400 {
		t.Fatalf("未确认时应 400, got %d", r.Code)
	}
	rec := v120do(s, http.MethodPost, "/api/acl/apply", `{"confirm":true}`)
	if rec.Code != 200 {
		t.Fatalf("POST apply = %d body=%s", rec.Code, rec.Body.String())
	}
	var d map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &d)
	if d["ok"] != true || d["backend"] != string(core.BackendIPTables) {
		t.Fatalf("下发响应不对: %s", rec.Body.String())
	}
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	calls := string(b)
	for _, want := range []string{"-N NETFENCE_FWD", "-I FORWARD 1 -j NETFENCE_FWD",
		"-F NETFENCE_FWD", "-j DROP"} {
		if !strings.Contains(calls, want) {
			t.Errorf("实际下发命令缺少 %q\n%s", want, calls)
		}
	}
	rec = v120do(s, http.MethodDelete, "/api/acl/apply", "")
	_ = json.Unmarshal(rec.Body.Bytes(), &d)
	if rec.Code != 200 || d["applied"] != false || d["backend"] != string(core.BackendIPTables) {
		t.Fatalf("撤销失败: %d %s", rec.Code, rec.Body.String())
	}
	b, _ = os.ReadFile(logPath)
	if !strings.Contains(string(b), "-X NETFENCE_FWD") {
		t.Fatalf("撤销未删自有链:\n%s", string(b))
	}
}

func Test_API_v120_StatusIncludesNewFields(t *testing.T) {
	fakeLegacyPath(t)
	s, _ := newTestServer(t)
	rec := v120do(s, http.MethodGet, "/api/status", "")
	var d map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &d)
	if _, ok := d["controls"]; !ok {
		t.Error("status 缺 controls")
	}
	if _, ok := d["bypass_categories"]; !ok {
		t.Error("status 缺 bypass_categories")
	}
	if d["acl_backend"] != string(core.BackendIPTables) {
		t.Errorf("status acl_backend = %v", d["acl_backend"])
	}
}
