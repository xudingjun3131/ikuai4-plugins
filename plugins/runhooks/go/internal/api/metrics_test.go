package api

import (
 "net/http"
 "net/http/httptest"
 "strings"
 "testing"
 "time"

 "github.com/GitterBois/runhooks/internal/store"
)

// [metrics] 新增 /api/metrics(Prometheus 文本) 与 /api/timeseries(JSON 环形时序)。
// 纯只读, 不接路径/查询参数, 不改捕获/引擎运行态。
// [metrics] 环形时序必须算出 CPU% 与 GC 增速差分(100Hz jiffies)。
func Test_Metrics_record_cpu_delta(t *testing.T) {
 m := NewMetrics("t", "", store.New(10))
 t0 := time.Now().UTC()
 m.record(metricsSample{Ts: t0, CPUTimeJiffies: 100, NumGC: 5, HeapAlloc: 1000})
 m.record(metricsSample{Ts: t0.Add(2 * time.Second), CPUTimeJiffies: 200, NumGC: 8, HeapAlloc: 2000})
 s := m.snapshot()
 if len(s) != 2 { t.Fatalf("samples=%d", len(s)) }
 // dj=100 jiffies / dt=2s → 50% (100Hz)
 if s[1].CPUPct != 50 { t.Fatalf("cpuPct=%v want 50", s[1].CPUPct) }
 if s[1].GCDelta != 3 { t.Fatalf("gcDelta=%d want 3", s[1].GCDelta) }
 if len(m.snapshot()) != 2 { t.Fatal("snapshot 不是副本") }
}

func Test_MetricsEndpoints(t *testing.T) {
 mux := NewMux(Deps{Version: "t", Store: store.New(10)})
 w := httptest.NewRecorder()
 mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/metrics", nil))
 if w.Code != http.StatusOK {
  t.Fatalf("/api/metrics status=%d (端点未注册)", w.Code)
 }
 for _, k := range []string{"netloom_heap_alloc_bytes", "netloom_vm_rss_kb", "netloom_gc_total", "netloom_cpu_percent", "netloom_history_bytes", "netloom_flows"} {
  if !strings.Contains(w.Body.String(), k) {
   t.Fatalf("/api/metrics 缺指标 %s", k)
  }
 }
 w2 := httptest.NewRecorder()
 mux.ServeHTTP(w2, httptest.NewRequest(http.MethodGet, "/api/timeseries", nil))
 if w2.Code != http.StatusOK {
  t.Fatalf("/api/timeseries status=%d", w2.Code)
 }
 if !strings.Contains(w2.Body.String(), `"samples"`) {
  t.Fatalf("/api/timeseries 缺 samples: %s", w2.Body.String()[:200])
 }
 w3 := httptest.NewRecorder()
 mux.ServeHTTP(w3, httptest.NewRequest(http.MethodPost, "/api/metrics", nil))
 if w3.Code != http.StatusMethodNotAllowed {
  t.Fatalf("POST /api/metrics status=%d want 405", w3.Code)
 }
}
