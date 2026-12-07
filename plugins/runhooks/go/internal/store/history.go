package store

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// History is a bounded JSONL flow log (file-backed metadata-only history).
//
// [perf-defect P0-2] 旧实现把整条 Flow 连同 request/response body([]byte →
// base64) 同步 json.Marshal + 追加写盘, 单条可达 2.67MiB、13ms, 且文件无上限
// 无轮转、只写不读(ReplayInto 无调用点) —— 高 QPS 下 CPU/IO 与数据分区被打满。
// 现改为:
//   - 落盘前剥掉 Body/WSFrames(热 ring buffer 里仍保留完整 body, 只瘦副本写盘);
//     URL/Method/Status/时序/域名等元数据全部保留, ReplayInto 仍可读回。
//   - 文件按 maxBytes 封顶, 触顶轮转(history.jsonl → history.jsonl.1 后重开),
//     杜绝无限增长。
//   - 复用已打开的 fd, 不再每条 open/close; 失败时降级重开, 不 5xx。
type History struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	fd       *os.File
	size     int64
}

// DefaultHistoryMaxBytes 是生产默认上限(8MiB)。旧实现按 2.67MiB/条线性增长,
// 8MiB 封顶后即使满载也只占数据分区极小一角。
const DefaultHistoryMaxBytes int64 = 8 << 20

func NewHistory(dataDir string) (*History, error) {
	return NewHistoryBounded(dataDir, DefaultHistoryMaxBytes)
}

// NewHistoryBounded 创建带字节上限的历史日志。maxBytes<=0 表示沿用默认上限。
func NewHistoryBounded(dataDir string, maxBytes int64) (*History, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	if maxBytes <= 0 {
		maxBytes = DefaultHistoryMaxBytes
	}
	path := filepath.Join(dataDir, "history.jsonl")
	fi, err := os.Stat(path)
	size := int64(0)
	if err == nil {
		size = fi.Size()
	}
	return &History{path: path, maxBytes: maxBytes, size: size}, nil
}

func (h *History) Path() string { return h.path }

// historyMeta 是落盘的瘦副本: 剔除 Body/WSFrames 两个可无限增长的 []byte 字段,
// 其余字段(含嵌套 Headers map)保持不变, 保持 LoadAll/ReplayInto 契约。
func historyMeta(f Flow) Flow {
	f.Request.Body = nil
	f.Response.Body = nil
	f.WSFrames = nil
	return f
}

// Append writes one metadata-only flow as a JSON line.
func (h *History) Append(f Flow) error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	b, err := json.Marshal(historyMeta(f))
	if err != nil {
		return err
	}
	line := append(b, '\n')
	// 触顶轮转: 保留一份 .1 冷备, 主文件重开。新行本身也可能超过上限(单条
	// 元数据通常几百字节), 此时仍写入一条, 但下一轮立即轮转, 不无限叠加。
	if h.size+int64(len(line)) > h.maxBytes {
		if err := h.rotate(); err != nil {
			return err
		}
	}
	if h.fd == nil {
		fd, err := os.OpenFile(h.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		h.fd = fd
	}
	if _, err := h.fd.Write(line); err != nil {
		// fd 可能失效(外部轮转/删除): 关掉重开重试一次, 仍失败才返回。
		_ = h.fd.Close()
		h.fd = nil
		fd, oerr := os.OpenFile(h.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if oerr != nil {
			return oerr
		}
		h.fd = fd
		if _, err := h.fd.Write(line); err != nil {
			return err
		}
	}
	h.size += int64(len(line))
	return nil
}

func (h *History) rotate() error {
	if h.fd != nil {
		_ = h.fd.Close()
		h.fd = nil
	}
	// 冷备只留一份, 覆盖旧的即可(历史本就只作元数据检索, 不做逐条审计)。
	_ = os.Rename(h.path, h.path+".1")
	h.size = 0
	return nil
}

// Close releases the cached append fd. Safe to call multiple times.
func (h *History) Close() error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.fd != nil {
		err := h.fd.Close()
		h.fd = nil
		return err
	}
	return nil
}

// LoadAll reads all flows from the log (oldest first). Bad lines are skipped.
func (h *History) LoadAll() ([]Flow, error) {
	if h == nil {
		return nil, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	fd, err := os.Open(h.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer fd.Close()
	var out []Flow
	sc := bufio.NewScanner(fd)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var f Flow
		if err := json.Unmarshal(line, &f); err != nil {
			continue
		}
		out = append(out, f)
	}
	if err := sc.Err(); err != nil {
		return out, fmt.Errorf("history scan: %w", err)
	}
	return out, nil
}

// ReplayInto loads history into store (honors max capacity via Add eviction).
func (h *History) ReplayInto(s *Store) (int, error) {
	flows, err := h.LoadAll()
	if err != nil {
		return 0, err
	}
	n := 0
	wasPaused := s.CapturePaused()
	s.SetCapturePaused(false)
	prev := s.hist
	s.hist = nil
	for _, f := range flows {
		if _, ok := s.Add(f); ok {
			n++
		}
	}
	s.hist = prev
	if wasPaused {
		s.SetCapturePaused(true)
	}
	return n, nil
}
