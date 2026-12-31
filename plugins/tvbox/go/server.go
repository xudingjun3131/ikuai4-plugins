package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

type Engine struct {
	version    string
	dataDir    string
	logFile    string
	cat        *Catalog
	cache      *liveVodCache
	bindAddr   string
	port       int
	publicBase string
	startedAt  time.Time
}

func (e *Engine) publicHost() string {
	return strings.TrimPrefix(e.publicBase, "http://")
}

func (e *Engine) configURL() string {
	return e.publicBase + "/tvbox/config.json"
}

type activeInfo struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	Group     string `json:"group"`
	Status    string `json:"status"`
	Error     string `json:"error,omitempty"`
	Sites     int    `json:"sites,omitempty"`
	Channels  int    `json:"channels,omitempty"`
	RepoCount int    `json:"repoCount,omitempty"`
	LatencyMs int64  `json:"latencyMs,omitempty"`
}

func toActive(s *Source) *activeInfo {
	if s == nil {
		return nil
	}
	return &activeInfo{ID: s.ID, Kind: s.Kind, Name: s.Name, URL: s.URL, Group: s.Group, Status: s.Status,
		Error: s.Error, Sites: s.Sites, Channels: s.Channels, RepoCount: s.RepoCount, LatencyMs: s.LatencyMs}
}

func (e *Engine) statusObj() map[string]any {
	sn := e.cat.Snapshot()
	vodOK, vodTotal, liveOK, liveTotal := 0, 0, 0, 0
	for _, s := range sn.Sources {
		switch s.Kind {
		case "vod":
			vodTotal++
			if s.Status == "ok" && s.Sites > 0 {
				vodOK++
			}
		case "live":
			liveTotal++
			if s.Status == "ok" {
				liveOK++
			}
		}
	}
	var av, al *Source
	for i := range sn.Sources {
		if sn.Sources[i].ID == sn.State.ActiveVod {
			av = &sn.Sources[i]
		}
		if sn.Sources[i].ID == sn.State.ActiveLive {
			al = &sn.Sources[i]
		}
	}
	return map[string]any{
		"ok":                true,
		"version":           e.version,
		"uptimeSeconds":     int64(time.Since(e.startedAt).Seconds()),
		"refreshing":        sn.Refreshing,
		"progress":          sn.Progress,
		"lastRefresh":       sn.State.LastRefresh,
		"lastRefreshResult": sn.State.LastRefreshResult,
		"lastError":         sn.LastErr,
		"refreshHours":      sn.State.RefreshHours,
		"autoRefresh":       sn.State.AutoRefresh,
		"bindAddr":          e.bindAddr,
		"port":              e.port,
		"publicBase":        e.publicBase,
		"configUrl":         e.configURL(),
		"activeVod":         toActive(av),
		"activeLive":        toActive(al),
		"counts": map[string]int{
			"vodOk": vodOK, "vodTotal": vodTotal,
			"liveOk": liveOK, "liveTotal": liveTotal,
			"total": len(sn.Sources),
		},
		"lastUpdated": sn.LastUpdated,
		"serverTime":  time.Now().Unix(),
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"ok": false, "error": msg})
}

func (e *Engine) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true, "version": e.version, "service": "tvboxd"})
}

func (e *Engine) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, e.statusObj())
}

func (e *Engine) handleSources(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	kind := q.Get("kind")
	kw := strings.ToLower(strings.TrimSpace(q.Get("q")))
	status := q.Get("status") // ok | fail | all
	sn := e.cat.Snapshot()
	items := make([]Source, 0, len(sn.Sources))
	for _, s := range sn.Sources {
		if kind == "unknown" {
			if s.Kind != "" {
				continue
			}
		} else if kind != "" && s.Kind != kind {
			continue
		}
		if status == "ok" && s.Status != "ok" {
			continue
		}
		if status == "fail" && s.Status == "ok" {
			continue
		}
		if s.Status == "ok" && s.Kind == "vod" && s.Sites == 0 && s.RepoCount > 0 {
			// 多仓聚合入口保留（页面展示子源归属）
		}
		if kw != "" {
			if !strings.Contains(strings.ToLower(s.Name), kw) && !strings.Contains(strings.ToLower(s.URL), kw) && !strings.Contains(strings.ToLower(s.Group), kw) {
				continue
			}
		}
		s2 := s
		s2.Status = normalizedStatus(s)
		items = append(items, s2)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "items": items, "total": len(items),
		"activeVod": sn.State.ActiveVod, "activeLive": sn.State.ActiveLive, "refreshing": sn.Refreshing})
}

func normalizedStatus(s Source) string {
	if s.Status == "" {
		return "unknown"
	}
	return s.Status
}

func (e *Engine) handleSelect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "仅支持 POST")
		return
	}
	var body struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "请求体不是合法 JSON")
		return
	}
	if body.Kind != "vod" && body.Kind != "live" {
		writeErr(w, 400, "kind 只能是 vod 或 live")
		return
	}
	if err := e.cat.SetActive(body.Kind, body.ID); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	logf("已切换 %s 生效源 -> %s (%s)", body.Kind, body.ID, sourceName(e.cat, body.ID))
	writeJSON(w, 200, map[string]any{"ok": true, "status": e.statusObj()})
}

func sourceName(c *Catalog, id string) string {
	sn := c.Snapshot()
	for _, s := range sn.Sources {
		if s.ID == id {
			return s.Name
		}
	}
	return id
}

func (e *Engine) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "仅支持 POST")
		return
	}
	started := e.cat.StartRefresh()
	msg := "已开始后台刷新来源目录"
	if !started {
		msg = "刷新正在进行中"
	}
	writeJSON(w, 200, map[string]any{"ok": true, "started": started, "message": msg, "status": e.statusObj()})
}

func (e *Engine) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "仅支持 POST")
		return
	}
	var body struct {
		RefreshHours int  `json:"refreshHours"`
		AutoRefresh  bool `json:"autoRefresh"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, 400, "请求体不是合法 JSON")
		return
	}
	if err := e.cat.SetSettings(body.RefreshHours, body.AutoRefresh); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "status": e.statusObj()})
}

// configHandler 产出 TVBox 可直接导入的单一配置。
func (e *Engine) configHandler(w http.ResponseWriter, r *http.Request) {
	v := e.cat.Active("vod")
	if v == nil {
		writeErr(w, 503, "尚未设置生效点播源，请先在插件页选择并刷新源目录")
		return
	}
	raw, stale, err := e.cache.GetVod(r.Context(), v)
	if err != nil {
		writeErr(w, 502, "拉取点播源失败: "+err.Error())
		return
	}
	liveURL, liveName := "", ""
	if l := e.cat.Active("live"); l != nil {
		host := r.Host
		if host == "" {
			host = e.publicHost()
		}
		liveURL = "http://" + host + "/tvbox/live.m3u"
		liveName = "聚合直播 · " + l.Name
	}
	out, err := buildTVBoxConfig(raw, v.URL, liveName, liveURL)
	if err != nil {
		writeErr(w, 502, "生成配置失败: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Tvbox-Source", v.ID)
	if stale {
		w.Header().Set("X-Tvbox-Stale", "1")
	}
	w.WriteHeader(200)
	_, _ = w.Write(out)
}

func (e *Engine) liveHandler(w http.ResponseWriter, r *http.Request) {
	l := e.cat.Active("live")
	if l == nil {
		writeErr(w, 503, "尚未设置生效直播源，请先在插件页选择")
		return
	}
	body, ct, stale, err := e.cache.GetLive(r.Context(), l)
	if err != nil {
		writeErr(w, 502, "拉取直播源失败: "+err.Error())
		return
	}
	trim := strings.TrimSpace(strings.TrimPrefix(string(body), "\ufeff"))
	switch {
	case strings.HasPrefix(trim, "#EXTM3U"):
		ct = "audio/x-mpegurl; charset=utf-8"
	case strings.HasPrefix(strings.ToLower(ct), "audio/"):
		ct = "audio/x-mpegurl; charset=utf-8"
	default:
		ct = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Tvbox-Source", l.ID)
	if stale {
		w.Header().Set("X-Tvbox-Stale", "1")
	}
	w.WriteHeader(200)
	_, _ = w.Write(body)
}

func (e *Engine) configPreview(w http.ResponseWriter, r *http.Request) {
	v := e.cat.Active("vod")
	if v == nil {
		writeErr(w, 503, "尚未设置生效点播源")
		return
	}
	raw, _, err := e.cache.GetVod(r.Context(), v)
	if err != nil {
		writeErr(w, 502, "拉取点播源失败: "+err.Error())
		return
	}
	liveURL, liveName := "", ""
	if l := e.cat.Active("live"); l != nil {
		liveURL = e.publicBase + "/tvbox/live.m3u"
		liveName = "聚合直播 · " + l.Name
	}
	out, err := buildTVBoxConfig(raw, v.URL, liveName, liveURL)
	if err != nil {
		writeErr(w, 502, "生成配置失败: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	// 页面调试用：限制体积，避免 200KB 级配置拖慢 iframe
	if len(out) > 200*1024 {
		out = out[:200*1024]
	}
	_, _ = w.Write(out)
}

func (e *Engine) livePreview(w http.ResponseWriter, r *http.Request) {
	l := e.cat.Active("live")
	if l == nil {
		writeErr(w, 503, "尚未设置生效直播源")
		return
	}
	body, _, _, err := e.cache.GetLive(r.Context(), l)
	if err != nil {
		writeErr(w, 502, "拉取直播源失败: "+err.Error())
		return
	}
	head := body
	if len(head) > 4096 {
		head = head[:4096]
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(head)
}

func (e *Engine) handleLogs(w http.ResponseWriter, r *http.Request) {
	lines := 120
	if v := r.URL.Query().Get("lines"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 2000 {
			lines = n
		}
	}
	out, err := tailLines(e.logFile, lines)
	if err != nil {
		writeErr(w, 200, "读取日志失败: "+err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "lines": out})
}

func tailLines(path string, n int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return []string{}, nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := st.Size()
	maxBytes := int64(512 * 1024)
	off := size - maxBytes
	if off < 0 {
		off = 0
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	all := strings.Split(strings.TrimRight(string(data), "\r\n"), "\n")
	if len(all) > n {
		all = all[len(all)-n:]
	}
	return all, nil
}

func (e *Engine) publicMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/tvbox/health", e.handleHealth)
	mux.HandleFunc("/tvbox/config", e.configHandler)
	mux.HandleFunc("/tvbox/config.json", e.configHandler)
	mux.HandleFunc("/tvbox/live", e.liveHandler)
	mux.HandleFunc("/tvbox/live.m3u", e.liveHandler)
	mux.HandleFunc("/tvbox/live.txt", e.liveHandler)
	mux.HandleFunc("/tvbox/live/current.m3u", e.liveHandler)
	mux.HandleFunc("/tvbox/", e.configHandler)
	mux.HandleFunc("/tvbox", e.configHandler)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, 200, map[string]any{
			"service":   "tvboxd",
			"version":   e.version,
			"configUrl": "/tvbox/config.json",
		})
	})
	return mux
}

func (e *Engine) apiMux(includePublic bool) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", e.handleHealth)
	mux.HandleFunc("/api/status", e.handleStatus)
	mux.HandleFunc("/api/sources", e.handleSources)
	mux.HandleFunc("/api/select", e.handleSelect)
	mux.HandleFunc("/api/refresh", e.handleRefresh)
	mux.HandleFunc("/api/settings", e.handleSettings)
	mux.HandleFunc("/api/config-preview", e.configPreview)
	mux.HandleFunc("/api/live-preview", e.livePreview)
	mux.HandleFunc("/api/logs", e.handleLogs)
	if includePublic {
		pub := e.publicMux()
		mux.HandleFunc("/tvbox/health", pub.ServeHTTP)
		mux.HandleFunc("/tvbox/config.json", e.configHandler)
		mux.HandleFunc("/tvbox/config", e.configHandler)
		mux.HandleFunc("/tvbox/live.m3u", e.liveHandler)
		mux.HandleFunc("/tvbox/live", e.liveHandler)
	}
	return mux
}

func listenAddr(addr string) (net.Listener, error) {
	return net.Listen("tcp", addr)
}

func fmtAddr(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}

var _ = fmt.Sprintf
