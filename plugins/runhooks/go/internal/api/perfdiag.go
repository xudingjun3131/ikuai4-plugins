package api

import (
	"bufio"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// [perfdiag] 现网「经常性卡顿」候选根因取证端点(GET /api/perfdiag, 只读)。
// 派单三类核心读数(引擎 RSS/VmHWM/CPU、history.jsonl 大小与增长、开-关对照)
// 全部依赖设备 OS shell/文件层, Web/API 会话取不到; 本端点把「进程自己能读到的
// 那部分」做成同源只读回显, 不接任何路径/查询参数、不读任意文件、口令/配置零暴露:
//   - goMem:   runtime.ReadMemStats(堆/GC/协程)
//   - proc:    /proc/self/status 的 VmRSS/VmHWM/VmSize/Threads + /proc/self/stat 累计 CPU jiffies
//   - history: os.Stat(DataDir/history.jsonl) 的 size/mtime(两次采样差分即增长)
// CPU 用累计 jiffies(utime+stime), 单次请求不阻塞; 两次采样差分除以间隔即 CPU%。
// 只做观测, 不改抓包/引擎运行态、不动控制面/鉴权键、不新增任何写操作。

type perfDiagResponse struct {
	Version string        `json:"version"`
	Now     string        `json:"now"`
	GoMem   perfDiagGoMem `json:"goMem"`
	Proc    perfDiagProc  `json:"proc"`
	History perfDiagHist  `json:"history"`
}

type perfDiagGoMem struct {
	HeapAlloc    uint64 `json:"heapAlloc"`
	HeapSys      uint64 `json:"heapSys"`
	HeapInuse    uint64 `json:"heapInuse"`
	TotalAlloc   uint64 `json:"totalAlloc"`
	Sys          uint64 `json:"sys"`
	NumGC        uint32 `json:"numGC"`
	NumGoroutine int    `json:"numGoroutine"`
}

type perfDiagProc struct {
	VmRSSKB        int64 `json:"vmRssKB"`
	VmHWMKB        int64 `json:"vmHwmKB"`
	VmSizeKB       int64 `json:"vmSizeKB"`
	Threads        int64 `json:"threads"`
	CPUTimeJiffies int64 `json:"cpuTimeJiffies"`
}

type perfDiagHist struct {
	Exists    bool      `json:"exists"`
	Path      string    `json:"path,omitempty"`
	SizeBytes int64     `json:"sizeBytes"`
	ModTime   time.Time `json:"modTime,omitempty"`
}

// perfDiagHandler returns a read-only handler bound to a fixed set of paths.
func perfDiagHandler(version, dataDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		resp := perfDiagResponse{
			Version: version,
			Now:     time.Now().Format(time.RFC3339Nano),
		}
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		resp.GoMem = perfDiagGoMem{
			HeapAlloc:    m.HeapAlloc,
			HeapSys:      m.HeapSys,
			HeapInuse:    m.HeapInuse,
			TotalAlloc:   m.TotalAlloc,
			Sys:          m.Sys,
			NumGC:        m.NumGC,
			NumGoroutine: runtime.NumGoroutine(),
		}
		resp.Proc = readProcSelf()
		resp.History = statHistory(dataDir)
		writeJSON(w, http.StatusOK, resp)
	}
}

// readProcSelf reads fixed /proc/self/status and /proc/self/stat. Never takes a
// path from the request; missing/unparseable fields degrade to zero, not an error.
func readProcSelf() perfDiagProc {
	out := perfDiagProc{}
	fd, err := os.Open("/proc/self/status")
	if err == nil {
		sc := bufio.NewScanner(fd)
		for sc.Scan() {
			line := sc.Text()
			key, val, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			num := firstInt(val)
			switch strings.TrimSpace(key) {
			case "VmRSS":
				out.VmRSSKB = num
			case "VmHWM":
				out.VmHWMKB = num
			case "VmSize":
				out.VmSizeKB = num
			case "Threads":
				out.Threads = num
			}
		}
		_ = fd.Close()
	}
	// /proc/self/stat: comm may contain spaces/parens, so split after the last ')'.
	if b, err := os.ReadFile("/proc/self/stat"); err == nil {
		s := string(b)
		if i := strings.LastIndex(s, ")"); i >= 0 && i+2 < len(s) {
			fields := strings.Fields(s[i+2:])
			// fields[0] = state(field3). utime=field14, stime=field15 →
			// zero-based indices 11 and 12 after the ')'-relative slice.
			if len(fields) > 12 {
				out.CPUTimeJiffies = atoi64(fields[11]) + atoi64(fields[12])
			}
		}
	}
	return out
}

func statHistory(dataDir string) perfDiagHist {
	out := perfDiagHist{}
	if dataDir == "" {
		return out
	}
	path := filepath.Join(dataDir, "history.jsonl")
	fi, err := os.Stat(path)
	if err != nil {
		return out // not-exist / permission → exists=false, never 5xx
	}
	out.Exists = true
	out.Path = path
	out.SizeBytes = fi.Size()
	out.ModTime = fi.ModTime().UTC()
	return out
}

// firstInt extracts the first decimal integer in "   12345 kB".
func firstInt(s string) int64 {
	for _, f := range strings.Fields(s) {
		if n, err := strconv.ParseInt(f, 10, 64); err == nil {
			return n
		}
	}
	return 0
}

func atoi64(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}
