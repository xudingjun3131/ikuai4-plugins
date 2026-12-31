package main

import (
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// 端到端: 假 Mihomo(httptest) PATCH /configs 返 204 空 body -> hPatchConfigs
// 应透传 204, 且把 mode 同步回 config.yaml, 之后 /api/status.config.mode 读到新值。
func TestPatchConfigsEndToEnd204AndModeSync(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	initial := "mode: rule\nlog-level: info\nmixed-port: 7890\nsecret: fixed-secret\nproxy-groups: []\n"
	if err := os.WriteFile(cfgPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	runtimeMode := "rule"
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/configs" && r.Method == "PATCH" {
			buf := make([]byte, 1024)
			n, _ := r.Body.Read(buf)
			if strings.Contains(string(buf[:n]), "global") {
				runtimeMode = "global"
			}
			w.WriteHeader(204)
			return
		}
		if r.URL.Path == "/configs" && r.Method == "GET" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"mode":"` + runtimeMode + `","log-level":"info"}`))
			return
		}
		w.WriteHeader(404)
	}))
	defer fake.Close()
	addr := strings.TrimPrefix(fake.URL, "http://")

	core := NewCore("", dir, 0, log.New(os.Stderr, "", 0))
	core.CtrlAddr = addr
	core.Secret = "fixed-secret"
	core.ConfigPath = cfgPath
	a := &App{Core: core}

	req := httptest.NewRequest("PATCH", "/api/configs", strings.NewReader(`{"mode":"global"}`))
	rec := httptest.NewRecorder()
	a.hPatchConfigs(rec, req)
	if rec.Code != 204 {
		t.Fatalf("应透传内核 204, got %d body=%q", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("204 应为空 body, got %q", rec.Body.String())
	}
	if runtimeMode != "global" {
		t.Fatalf("假内核运行时 mode 应为 global, got %q", runtimeMode)
	}

	b, _ := os.ReadFile(cfgPath)
	var m map[string]any
	if err := yaml.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["mode"] != "global" {
		t.Fatalf("config.yaml mode 应同步为 global, got %v", m["mode"])
	}
	if m["secret"] != "fixed-secret" || m["mixed-port"] != 7890 {
		t.Fatalf("同步丢了其它字段: %v", m)
	}

	cs := core.ConfigSummary()
	if cs["mode"] != "global" {
		t.Fatalf("ConfigSummary().mode 应为 global, got %v", cs["mode"])
	}
}
