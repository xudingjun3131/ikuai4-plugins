package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeTransparentScript 写一个只回显动作与两个注入环境变量的替身脚本，用来在不碰
// 真内核的前提下验证 /api/transparent 的路由、动作白名单、env 注入与 JSON 契约。
func fakeTransparentScript(t *testing.T, dir, body string) {
	t.Helper()
	sdir := filepath.Join(dir, "script")
	if err := os.MkdirAll(sdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sdir, "transparent.sh"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

const echoScript = `#!/bin/bash
printf '{"ok":true,"action":"%s","data_dir":"%s","install_dir":"%s"}\n' "$1" "${OC_DATA_DIR:-}" "${OC_INSTALL_DIR:-}"
`

func serveTransparent(t *testing.T, a *App, method, path, body string) (int, map[string]any) {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	a.buildAPIMux().ServeHTTP(w, r)
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m
}

func TestTransparentGetStatusAndEnvInjection(t *testing.T) {
	dir := t.TempDir()
	fakeTransparentScript(t, dir, echoScript)
	a := &App{InstallDir: dir, DataDir: dir}
	code, m := serveTransparent(t, a, http.MethodGet, "/api/transparent", "")
	if code != http.StatusOK {
		t.Fatalf("GET /api/transparent = %d, want 200; body=%v", code, m)
	}
	if m["ok"] != true || m["action"] != "status" {
		t.Fatalf("状态响应不对: %v", m)
	}
	if m["data_dir"] != dir || m["install_dir"] != dir {
		t.Fatalf("OC_DATA_DIR/OC_INSTALL_DIR 未注入: %v", m)
	}
}

func TestTransparentPostActionWhitelist(t *testing.T) {
	dir := t.TempDir()
	fakeTransparentScript(t, dir, echoScript)
	a := &App{InstallDir: dir, DataDir: dir}
	for _, act := range []string{"apply", "remove", "validate", "ensure-tun", "status"} {
		code, m := serveTransparent(t, a, http.MethodPost, "/api/transparent", `{"action":"`+act+`"}`)
		if code != http.StatusOK || m["action"] != act {
			t.Fatalf("action=%s -> code=%d body=%v", act, code, m)
		}
	}
}

func TestTransparentRejectsUnknownAction(t *testing.T) {
	dir := t.TempDir()
	fakeTransparentScript(t, dir, echoScript)
	a := &App{InstallDir: dir, DataDir: dir}
	code, m := serveTransparent(t, a, http.MethodPost, "/api/transparent", `{"action":"rm-rf-slash"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("未知动作应返回 400, got %d %v", code, m)
	}
	if !strings.Contains(m["error"].(string), "未知动作") {
		t.Fatalf("错误信息不对: %v", m)
	}
}

func TestTransparentMissingScriptReturns500(t *testing.T) {
	dir := t.TempDir() // 没有 script/transparent.sh
	a := &App{InstallDir: dir, DataDir: dir}
	code, m := serveTransparent(t, a, http.MethodGet, "/api/transparent", "")
	if code != http.StatusInternalServerError {
		t.Fatalf("缺脚本应返回 500, got %d %v", code, m)
	}
	if !strings.Contains(m["error"].(string), "transparent.sh 不存在") {
		t.Fatalf("错误信息不对: %v", m)
	}
}

func TestTransparentNonJSONOutputReturns500(t *testing.T) {
	dir := t.TempDir()
	fakeTransparentScript(t, dir, "#!/bin/bash\necho 'plain text'\n")
	a := &App{InstallDir: dir, DataDir: dir}
	code, m := serveTransparent(t, a, http.MethodGet, "/api/transparent", "")
	if code != http.StatusInternalServerError {
		t.Fatalf("非 JSON 输出应返回 500, got %d %v", code, m)
	}
	if !strings.Contains(m["error"].(string), "输出非 JSON") {
		t.Fatalf("错误信息不对: %v", m)
	}
}

func TestTransparentActionTimeout(t *testing.T) {
	for _, action := range []string{"apply", "remove"} {
		if got := transparentActionTimeout(action); got != 45*time.Second {
			t.Fatalf("%s timeout=%s, want 45s", action, got)
		}
	}
	for _, action := range []string{"status", "validate", "self-status"} {
		if got := transparentActionTimeout(action); got != 20*time.Second {
			t.Fatalf("%s timeout=%s, want 20s", action, got)
		}
	}
}

func TestLogsCanReadTransparentLog(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "logs", "transparent.log"), []byte("applied mode=restore-noflush elapsed=1s\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &App{InstallDir: dir, DataDir: dir}
	r := httptest.NewRequest(http.MethodGet, "/api/logs?source=transparent&lines=20", nil)
	w := httptest.NewRecorder()
	a.buildAPIMux().ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "mode=restore-noflush") {
		t.Fatalf("transparent 日志不可读: code=%d body=%q", w.Code, w.Body.String())
	}
}
