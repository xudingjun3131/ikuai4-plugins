package api

import (
 "fmt"
 "net/http"
 "runtime"
 "sync"
 "time"

 "github.com/GitterBois/runhooks/internal/store"
)

// [metrics] 长期时序 / Prometheus 导出。perfdiag 是瞬时快照, ring buffer 只留
// 最近 N 条 flow —— 「经常性卡顿」缺的是长期基线。这里按分钟采一个轻量点
// (runtime + /proc/self + history + store 计数), 保留 24h 环形窗口, 暴露:
//   GET /api/metrics     Prometheus 文本(当前值)
//   GET /api/timeseries  JSON 环形时序(含 CPU% / GC 增速差分)
// 纯只读, 不接路径/查询参数, 不改捕获/引擎运行态, 不新增写操作。
const (
 metricsInterval = time.Minute
 metricsCapacity = 1440 // 24h @ 1min
)

type metricsSample struct {
 Ts             time.Time `json:"ts"`
 CPUTimeJiffies int64     `json:"cpuTimeJiffies"`
 CPUPct         float64   `json:"cpuPct"`
 HeapAlloc      uint64    `json:"heapAlloc"`
 NumGC          uint32    `json:"numGC"`
 GCDelta        uint32    `json:"gcDelta"`
 VmRSSKB        int64     `json:"vmRssKB"`
 VmHWMKB        int64     `json:"vmHwmKB"`
 HistoryBytes   int64     `json:"historyBytes"`
 Flows          int       `json:"flows"`
 StoreBytes     int64     `json:"storeBytes"`
}

type Metrics struct {
 mu       sync.RWMutex
 ring     []metricsSample
 version  string
 dataDir  string
 sink     *store.Store
 interval time.Duration
 stop     chan struct{}
 startOnce sync.Once
 stopOnce  sync.Once
}

func NewMetrics(version, dataDir string, sink *store.Store) *Metrics {
 return &Metrics{
  ring: make([]metricsSample, 0, 64), version: version, dataDir: dataDir,
  sink: sink, interval: metricsInterval, stop: make(chan struct{}),
 }
}

// Start 启动每分钟采样(立即先采一点)。未 Start 时两个端点仍会按需被动采样。
func (m *Metrics) Start() {
 m.startOnce.Do(func() {
  m.record(m.take())
  go func() {
   tk := time.NewTicker(m.interval)
   defer tk.Stop()
   for {
    select {
    case <-tk.C:
     m.record(m.take())
    case <-m.stop:
     return
    }
   }
  }()
 })
}

func (m *Metrics) Stop() { m.stopOnce.Do(func() { close(m.stop) }) }

func (m *Metrics) take() metricsSample {
 var ms runtime.MemStats
 runtime.ReadMemStats(&ms)
 proc := readProcSelf()
 hist := statHistory(m.dataDir)
 s := metricsSample{
  Ts: time.Now().UTC(), CPUTimeJiffies: proc.CPUTimeJiffies,
  HeapAlloc: ms.HeapAlloc, NumGC: ms.NumGC,
  VmRSSKB: proc.VmRSSKB, VmHWMKB: proc.VmHWMKB,
  HistoryBytes: hist.SizeBytes,
 }
 if m.sink != nil {
  s.Flows = m.sink.Len()
  s.StoreBytes = m.sink.Bytes()
 }
 return s
}

func (m *Metrics) record(s metricsSample) {
 m.mu.Lock()
 defer m.mu.Unlock()
 if n := len(m.ring); n > 0 {
  prev := m.ring[n-1]
  dt := s.Ts.Sub(prev.Ts).Seconds()
  dj := s.CPUTimeJiffies - prev.CPUTimeJiffies
  // 100Hz jiffies: dj/100 秒 CPU 时间; 除以 dt 秒再乘 100 得百分比 → dj/dt
  if dt > 0 && dj >= 0 {
   s.CPUPct = float64(dj) / dt
  }
  if s.NumGC >= prev.NumGC {
   s.GCDelta = s.NumGC - prev.NumGC
  }
 }
 m.ring = append(m.ring, s)
 if len(m.ring) > metricsCapacity {
  m.ring = append([]metricsSample(nil), m.ring[len(m.ring)-metricsCapacity:]...)
 }
}

func (m *Metrics) ensure() {
 m.mu.RLock()
 empty := len(m.ring) == 0
 m.mu.RUnlock()
 if empty {
  m.record(m.take())
 }
}

func (m *Metrics) latest() metricsSample {
 m.mu.RLock()
 defer m.mu.RUnlock()
 if len(m.ring) == 0 {
  return metricsSample{}
 }
 return m.ring[len(m.ring)-1]
}

func (m *Metrics) snapshot() []metricsSample {
 m.mu.RLock()
 defer m.mu.RUnlock()
 return append([]metricsSample(nil), m.ring...)
}

func (m *Metrics) metricsHandler(w http.ResponseWriter, r *http.Request) {
 if r.Method != http.MethodGet {
  w.Header().Set("Allow", http.MethodGet)
  http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
  return
 }
 m.ensure()
 s := m.latest()
 w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
 fmt.Fprintf(w, "# HELP netloom_build_info NetLoom build info.\n# TYPE netloom_build_info gauge\nnetloom_build_info{version=%q} 1\n", m.version)
 fmt.Fprintf(w, "# HELP netloom_cpu_percent Process CPU percent (100Hz jiffies delta / interval).\n# TYPE netloom_cpu_percent gauge\nnetloom_cpu_percent %.2f\n", s.CPUPct)
 fmt.Fprintf(w, "# HELP netloom_heap_alloc_bytes Go heapAlloc.\n# TYPE netloom_heap_alloc_bytes gauge\nnetloom_heap_alloc_bytes %d\n", s.HeapAlloc)
 fmt.Fprintf(w, "# HELP netloom_gc_total Go cumulative GC count.\n# TYPE netloom_gc_total counter\nnetloom_gc_total %d\n", s.NumGC)
 fmt.Fprintf(w, "# HELP netloom_gc_per_interval GC count since previous sample.\n# TYPE netloom_gc_per_interval gauge\nnetloom_gc_per_interval %d\n", s.GCDelta)
 fmt.Fprintf(w, "# HELP netloom_vm_rss_kb Resident set size (kB).\n# TYPE netloom_vm_rss_kb gauge\nnetloom_vm_rss_kb %d\n", s.VmRSSKB)
 fmt.Fprintf(w, "# HELP netloom_vm_hwm_kb Peak RSS (kB).\n# TYPE netloom_vm_hwm_kb gauge\nnetloom_vm_hwm_kb %d\n", s.VmHWMKB)
 fmt.Fprintf(w, "# HELP netloom_history_bytes history.jsonl size.\n# TYPE netloom_history_bytes gauge\nnetloom_history_bytes %d\n", s.HistoryBytes)
 fmt.Fprintf(w, "# HELP netloom_flows In-memory flow count.\n# TYPE netloom_flows gauge\nnetloom_flows %d\n", s.Flows)
 fmt.Fprintf(w, "# HELP netloom_store_bytes Retained captured body/payload bytes.\n# TYPE netloom_store_bytes gauge\nnetloom_store_bytes %d\n", s.StoreBytes)
 fmt.Fprintf(w, "# HELP netloom_timeseries_points Samples retained in 24h ring.\n# TYPE netloom_timeseries_points gauge\nnetloom_timeseries_points %d\n", len(m.snapshot()))
}

func (m *Metrics) seriesHandler(w http.ResponseWriter, r *http.Request) {
 if r.Method != http.MethodGet {
  w.Header().Set("Allow", http.MethodGet)
  http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
  return
 }
 m.ensure()
 writeJSON(w, http.StatusOK, struct {
  Version         string          `json:"version"`
  IntervalSeconds int             `json:"intervalSeconds"`
  Capacity        int             `json:"capacity"`
  Samples         []metricsSample `json:"samples"`
 }{m.version, int(m.interval.Seconds()), metricsCapacity, m.snapshot()})
}
