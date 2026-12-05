package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

// 面板更新双通道(CDN 优先 / GitHub 回退)与配置 PATCH 自动重载的回归测试。
// 背景: 设备往往不能直连 github.com, 旧版面板更新单通道必然失败; mihomo 运行时
// PATCH 对 tun/dns/sniffer 静默忽略, 不写回+重载就等于「面板功能不能用」。

func withDashboardEndpoints(t *testing.T, cdnBase, githubAPI string) {
	t.Helper()
	oldCDN, oldGH := dashboardCDNBase, dashboardGitHubAPI
	dashboardCDNBase, dashboardGitHubAPI = cdnBase, githubAPI
	t.Cleanup(func() { dashboardCDNBase, dashboardGitHubAPI = oldCDN, oldGH })
}

func TestDashboardLatestFromCDN_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/dashboard/mxd.json" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("_") == "" {
			t.Error("CDN 请求应带时间戳 query 绕 Pages 缓存")
		}
		fmt.Fprint(w, `{"version":"v1.300.0","file":"mxd.tgz","sha256":"AABB"}`)
	}))
	defer srv.Close()
	withDashboardEndpoints(t, srv.URL, srv.URL+"/github")
	rel, err := dashboardLatestFromCDN()
	if err != nil {
		t.Fatalf("CDN 查询失败: %v", err)
	}
	if rel.Tag != "v1.300.0" || rel.Channel != "cdn" {
		t.Fatalf("版本/通道错误: %+v", rel)
	}
	if rel.URL != srv.URL+"/dashboard/mxd.tgz" {
		t.Fatalf("资产 URL 错误: %s", rel.URL)
	}
	if rel.SHA256 != "aabb" {
		t.Fatalf("SHA256 应归一化为小写: %s", rel.SHA256)
	}
}

func TestDashboardLatestFromCDN_RejectsBadPayload(t *testing.T) {
	cases := []struct{ name, body string }{
		{"缺version", `{"file":"mxd.tgz"}`},
		{"路径穿越", `{"version":"v1","file":"../evil.tgz"}`},
		{"带子目录", `{"version":"v1","file":"a/b.tgz"}`},
		{"非法JSON", `not-json`},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, tc.body)
		}))
		withDashboardEndpoints(t, srv.URL, srv.URL)
		if rel, err := dashboardLatestFromCDN(); err == nil {
			t.Fatalf("%s: 应拒绝, 得到 %+v", tc.name, rel)
		}
		srv.Close()
	}
	// HTTP 非 200 同样视为不可用
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
	}))
	defer srv.Close()
	withDashboardEndpoints(t, srv.URL, srv.URL)
	if _, err := dashboardLatestFromCDN(); err == nil {
		t.Fatal("HTTP 404 应返回错误")
	}
}

func TestDashboardLatestRelease_PreferCDNAndFallbackGitHub(t *testing.T) {
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"version":"v9.9.9","file":"mxd.tgz"}`)
	}))
	defer cdn.Close()
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"tag_name":"v1.0.0","assets":[{"name":"compressed-dist.tgz","browser_download_url":"https://example.com/dl.tgz"}]}`)
	}))
	defer gh.Close()

	withDashboardEndpoints(t, cdn.URL, gh.URL)
	rel, err := dashboardLatestRelease()
	if err != nil || rel.Channel != "cdn" || rel.Tag != "v9.9.9" {
		t.Fatalf("CDN 可用时必须优先 CDN: rel=%+v err=%v", rel, err)
	}

	// CDN 不可达(指向已关闭服务的地址) → 回退 GitHub
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	withDashboardEndpoints(t, deadURL, gh.URL)
	rel, err = dashboardLatestRelease()
	if err != nil || rel.Channel != "github" || rel.Tag != "v1.0.0" || rel.URL != "https://example.com/dl.tgz" {
		t.Fatalf("CDN 挂了应回退 GitHub: rel=%+v err=%v", rel, err)
	}

	// 双通道都不可用 → 错误里两边原因都保留
	withDashboardEndpoints(t, deadURL, deadURL)
	if _, err = dashboardLatestRelease(); err == nil {
		t.Fatal("双通道都挂必须报错")
	}
}

func TestSameDashboardVersion(t *testing.T) {
	if !sameDashboardVersion("v1.2.3", "1.2.3") || !sameDashboardVersion(" 1.2.3 ", "v1.2.3") {
		t.Fatal("v 前缀与空白应等价")
	}
	if sameDashboardVersion("v1.2.3", "1.2.4") || sameDashboardVersion("", "") {
		t.Fatal("不同版本/空版本不应判同")
	}
}

// makePanelTGZ 造一个最小合法面板包(index.html + 一个静态文件)。
func makePanelTGZ(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	files := map[string]string{
		"index.html":       `<html><head></head><body>panel</body></html>`,
		"_nuxt/entry.js":   "console.log(1)",
		"nested/dir/a.css": "body{}",
	}
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func newDashboardTestApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &App{DataDir: dir}
}

func TestDashboardUpdate_EndToEndFromCDN(t *testing.T) {
	pkg := makePanelTGZ(t)
	sum := sha256.Sum256(pkg)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dashboard/mxd.json":
			fmt.Fprintf(w, `{"version":"v1.300.0","file":"mxd.tgz","sha256":"%s"}`, hex.EncodeToString(sum[:]))
		case "/dashboard/mxd.tgz":
			_, _ = w.Write(pkg)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	withDashboardEndpoints(t, srv.URL, srv.URL+"/unused")

	a := newDashboardTestApp(t)
	req := httptest.NewRequest("POST", "/api/dashboard/update", nil)
	rec := httptest.NewRecorder()
	a.hDashboardUpdate(rec, req)
	if rec.Code != 200 {
		t.Fatalf("更新应成功, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["ok"] != true || resp["version"] != "v1.300.0" || resp["channel"] != "cdn" {
		t.Fatalf("响应字段错误: %v", resp)
	}
	dir := dashboardExternalDir(a)
	b, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil || !bytes.Contains(b, []byte("panel")) {
		t.Fatalf("外部面板 index.html 未就位: %v", err)
	}
	if v, _ := os.ReadFile(filepath.Join(dir, "version.txt")); string(v) != "v1.300.0\n" {
		t.Fatalf("version.txt 内容错误: %q", v)
	}
	if _, err := os.Stat(filepath.Join(dir, "nested/dir/a.css")); err != nil {
		t.Fatalf("嵌套目录文件未解压: %v", err)
	}
	// 再次查询当前版本: 应读外部目录
	if v, src := dashboardCurrent(a); v != "v1.300.0" || src != "external" {
		t.Fatalf("dashboardCurrent 应命中外部版本: %s %s", v, src)
	}
	// 回退内嵌
	rec2 := httptest.NewRecorder()
	a.hDashboardReset(httptest.NewRecorder(), httptest.NewRequest("DELETE", "/api/dashboard", nil))
	_ = rec2
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("回退后外部面板目录应删除")
	}
}

func TestDashboardUpdate_SHA256MismatchRejected(t *testing.T) {
	pkg := makePanelTGZ(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dashboard/mxd.json":
			fmt.Fprint(w, `{"version":"v1.300.0","file":"mxd.tgz","sha256":"0000000000000000000000000000000000000000000000000000000000000000"}`)
		case "/dashboard/mxd.tgz":
			_, _ = w.Write(pkg)
		}
	}))
	defer srv.Close()
	withDashboardEndpoints(t, srv.URL, srv.URL)

	a := newDashboardTestApp(t)
	// 预置一份旧外部面板, 校验失败绝不能动它
	oldDir := dashboardExternalDir(a)
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "index.html"), []byte("old-panel"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	a.hDashboardUpdate(rec, httptest.NewRequest("POST", "/api/dashboard/update", nil))
	if rec.Code != 502 {
		t.Fatalf("SHA256 不匹配应 502, got %d: %s", rec.Code, rec.Body.String())
	}
	b, _ := os.ReadFile(filepath.Join(oldDir, "index.html"))
	if string(b) != "old-panel" {
		t.Fatalf("校验失败破坏了旧面板: %q", b)
	}
}

func TestPatchNeedsReload(t *testing.T) {
	reload := []map[string]any{
		{"tun": map[string]any{"enable": true}},
		{"dns": map[string]any{"enable": true}},
		{"sniffer": map[string]any{"enable": true}},
		{"listeners": []any{}},
		{"mode": "global", "dns": map[string]any{}},
	}
	for _, p := range reload {
		if !patchNeedsReload(p) {
			t.Fatalf("%v 应需要重载", p)
		}
	}
	noReload := []map[string]any{
		{"mode": "global"},
		{"log-level": "debug"},
		{"mixed-port": 7890, "allow-lan": true, "ipv6": false},
		{},
	}
	for _, p := range noReload {
		if patchNeedsReload(p) {
			t.Fatalf("%v 不应触发重载", p)
		}
	}
}

// 嵌套键合并: 面板 PATCH {"dns":{"enable":true}} 只能改 dns.enable,
// 不得清掉 config.yaml 里已有的 dns.nameserver 等同级键(整体覆盖=配置丢失)。
func TestSyncPatchToConfigFile_NestedMergePreservesSiblings(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yaml")
	initial := "mode: rule\nsecret: s3\ndns:\n  enable: false\n  nameserver:\n    - 223.5.5.5\ntun:\n  enable: false\n  stack: mixed\n"
	if err := os.WriteFile(cfg, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	patch := map[string]any{
		"mode": "direct",
		"dns":  map[string]any{"enable": true},
		"tun":  map[string]any{"enable": true},
	}
	if err := syncPatchToConfigFile(cfg, patch); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(cfg)
	var m map[string]any
	if err := yaml.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["mode"] != "direct" || m["secret"] != "s3" {
		t.Fatalf("顶层键错误: %v", m)
	}
	dns, _ := m["dns"].(map[string]any)
	if dns["enable"] != true {
		t.Fatalf("dns.enable 应为 true: %v", dns)
	}
	ns, _ := dns["nameserver"].([]any)
	if len(ns) != 1 || ns[0] != "223.5.5.5" {
		t.Fatalf("dns.nameserver 被嵌套 patch 清掉: %v", dns)
	}
	tun, _ := m["tun"].(map[string]any)
	if tun["enable"] != true || tun["stack"] != "mixed" {
		t.Fatalf("tun 同级键应保留: %v", tun)
	}
}

// external-controller/secret 是引擎控制面与 Bearer 的来源, 面板改它们会让
// 后续所有 API 401/502。hPatchConfigs 必须在转发前剔除并拒绝纯此类 patch。
func TestPatchConfigs_RejectsControllerAndSecret(t *testing.T) {
	a := newDashboardTestApp(t)
	rec := httptest.NewRecorder()
	body := bytes.NewReader([]byte(`{"external-controller":"0.0.0.0:9999","secret":"x"}`))
	a.hPatchConfigs(rec, httptest.NewRequest("PATCH", "/clash/configs", body))
	if rec.Code != 400 {
		t.Fatalf("仅含受保护键应 400, got %d", rec.Code)
	}
}

// v1.0.17: 旧实现只在「查清单」阶段回退 GitHub，CDN 资产下载/SHA/解压失败就直接
// 502 —— 真机表现就是「提示有更新、点更新永远不成功」。这里整条通道都必须回退。
func TestDashboardUpdate_FallsBackToGitHubOnCDNAssetFailure(t *testing.T) {
	pkg := makePanelTGZ(t)
	sum := sha256.Sum256(pkg)
	var ghURL string
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/github":
			fmt.Fprintf(w, `{"tag_name":"v1.300.0","assets":[{"name":"compressed-dist.tgz","browser_download_url":"%s/gh.tgz"}]}`, ghURL)
		case "/gh.tgz":
			_, _ = w.Write(pkg)
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()
	ghURL = gh.URL
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dashboard/mxd.json":
			fmt.Fprintf(w, `{"version":"v1.300.0","file":"mxd.tgz","sha256":"%s"}`, hex.EncodeToString(sum[:]))
		case "/dashboard/mxd.tgz":
			w.WriteHeader(500) // 清单正常、资产挂了
		default:
			http.NotFound(w, r)
		}
	}))
	defer cdn.Close()
	withDashboardEndpoints(t, cdn.URL, gh.URL+"/github")

	a := newDashboardTestApp(t)
	rec := httptest.NewRecorder()
	a.hDashboardUpdate(rec, httptest.NewRequest("POST", "/api/dashboard/update", nil))
	if rec.Code != 200 {
		t.Fatalf("CDN 资产失败应回退 GitHub 成功, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["channel"] != "github" || resp["ok"] != true {
		t.Fatalf("应报告 github 通道成功: %v", resp)
	}
	if _, err := os.Stat(filepath.Join(dashboardExternalDir(a), "index.html")); err != nil {
		t.Fatalf("外部面板未安装: %v", err)
	}
}

// v1.0.17: version.txt 必须写解压后 index.html 的真实 appVersion，而不是上游 tag。
// 否则清单 tag 与资产实际版本不一致时，页面会「更新成功但一直提示有更新」。
func TestDashboardUpdate_VersionTxtUsesRealAppVersion(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	html := `<html><head><script>window.__APP__={appVersion:"1.278.1"}</script></head><body>panel</body></html>`
	files := map[string]string{"index.html": html}
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	pkg := buf.Bytes()
	sum := sha256.Sum256(pkg)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dashboard/mxd.json":
			fmt.Fprintf(w, `{"version":"v9.9.9","file":"mxd.tgz","sha256":"%s"}`, hex.EncodeToString(sum[:]))
		case "/dashboard/mxd.tgz":
			_, _ = w.Write(pkg)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	withDashboardEndpoints(t, srv.URL, srv.URL+"/unused")

	a := newDashboardTestApp(t)
	rec := httptest.NewRecorder()
	a.hDashboardUpdate(rec, httptest.NewRequest("POST", "/api/dashboard/update", nil))
	if rec.Code != 200 {
		t.Fatalf("更新应成功, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["version"] != "1.278.1" {
		t.Fatalf("响应版本应为真实 appVersion: %v", resp)
	}
	if v, _ := os.ReadFile(filepath.Join(dashboardExternalDir(a), "version.txt")); string(v) != "1.278.1\n" {
		t.Fatalf("version.txt 应写真实 appVersion: %q", v)
	}
}
