package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// [perfdiag] 测试派单: 现网「经常性卡顿」候选根因 = 引擎全量缓冲打满内存 /
// history.jsonl 无限增长。派单三类核心读数(RSS/VmHWM/CPU、history 大小与增长、
// 开-关对照)全部依赖设备 OS shell/文件层, Web/API 会话取不到。本端点把进程
// 自身可读的读数做成 GET /api/perfdiag 只读回显, 不接任何路径参数、不读任意
// 文件、口令/配置零暴露。固定路径 = /proc/self/{status,stat} + DataDir/history.jsonl。

func Test_NewMux_routes_perfdiag(t *testing.T) {
	mux := NewMux(Deps{Version: "1.1.44", DataDir: t.TempDir()})
	req := httptest.NewRequest(http.MethodGet, "/api/perfdiag", nil)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (endpoint must be registered)", rr.Code)
	}
	var body perfDiagResponse
	if err := json.NewDecoder(rr.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Version != "1.1.44" {
		t.Errorf("version = %q, want 1.1.44", body.Version)
	}
	if body.Now == "" {
		t.Error("now empty")
	}
	// Go runtime 读数: HeapSys / NumGoroutine 必为正(进程活着)
	if body.GoMem.HeapSys <= 0 {
		t.Errorf("goMem.heapSys = %d, want >0", body.GoMem.HeapSys)
	}
	if body.GoMem.NumGoroutine <= 0 {
		t.Errorf("goMem.numGoroutine = %d, want >0", body.GoMem.NumGoroutine)
	}
	// /proc/self/status VmRSS/VmHWM 必为正(进程真实占用, 比 MemStats 更贴切)
	if body.Proc.VmRSSKB <= 0 {
		t.Errorf("proc.vmRssKB = %d, want >0", body.Proc.VmRSSKB)
	}
	if body.Proc.VmHWMKB <= 0 {
		t.Errorf("proc.vmHwmKB = %d, want >0", body.Proc.VmHWMKB)
	}
	// /proc/self/stat 累计 CPU jiffies(utime+stime), 两次采样差分算 CPU%
	if body.Proc.CPUTimeJiffies < 0 {
		t.Errorf("proc.cpuTimeJiffies = %d, want >=0", body.Proc.CPUTimeJiffies)
	}
}

func Test_PerfDiag_history_stat(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("{\"id\":1}\n{\"id\":2}\n")
	if err := os.WriteFile(filepath.Join(dir, "history.jsonl"), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	mux := NewMux(Deps{Version: "v", DataDir: dir})
	req := httptest.NewRequest(http.MethodGet, "/api/perfdiag", nil)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	var body perfDiagResponse
	if err := json.NewDecoder(rr.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if !body.History.Exists {
		t.Error("history.exists = false, want true")
	}
	if body.History.SizeBytes != int64(len(payload)) {
		t.Errorf("history.sizeBytes = %d, want %d", body.History.SizeBytes, len(payload))
	}
	if body.History.ModTime.IsZero() {
		t.Error("history.modTime zero")
	}
}

func Test_PerfDiag_history_missing_is_not_error(t *testing.T) {
	mux := NewMux(Deps{Version: "v", DataDir: t.TempDir()})
	req := httptest.NewRequest(http.MethodGet, "/api/perfdiag", nil)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (missing history must not 5xx)", rr.Code)
	}
	var body perfDiagResponse
	if err := json.NewDecoder(rr.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.History.Exists {
		t.Error("history.exists = true, want false for empty data dir")
	}
}

func Test_PerfDiag_rejects_non_GET(t *testing.T) {
	mux := NewMux(Deps{Version: "v", DataDir: t.TempDir()})
	req := httptest.NewRequest(http.MethodPost, "/api/perfdiag", nil)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rr.Code)
	}
	if allow := rr.Header().Get("Allow"); allow != http.MethodGet {
		t.Errorf("Allow = %q, want GET", allow)
	}
}
