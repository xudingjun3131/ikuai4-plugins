package main

// HTTP API：管理口只绑 127.0.0.1（新固件）/ 0.0.0.0（旧固件），
// 前端经固件 /plugin_proxy 同源代理访问。
// 同时接受 /api/... 与 /plugin_proxy/fakesip/api/... 两种前缀。

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
)

const maxConfigBodyBytes int64 = 1 << 20

type API struct {
	engine   *Engine
	cfgPath  string
	log      *RingLog
	portFile string
}

func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	h := func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if i := strings.Index(path, "/api/"); i >= 0 {
			path = path[i:]
		}
		switch {
		case path == "/api/health":
			a.health(w, r)
		case path == "/api/config":
			a.config(w, r)
		case path == "/api/status":
			a.status(w, r)
		case path == "/api/logs":
			a.logs(w, r)
		case path == "/api/ifaces":
			a.ifaces(w, r)
		case path == "/api/engine/start":
			a.engineCtl(w, r, true)
		case path == "/api/engine/stop":
			a.engineCtl(w, r, false)
		default:
			http.NotFound(w, r)
		}
	}
	mux.HandleFunc("/", h)
	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (a *API) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"ok":      true,
		"version": Version,
		"running": a.engine.Running(),
		"pid":     os.Getpid(),
	})
}

func (a *API) config(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, a.engine.Config())
	case http.MethodPut:
		r.Body = http.MaxBytesReader(w, r.Body, maxConfigBodyBytes)
		var c Config
		if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "请求体超过 1MiB 限制"})
				return
			}
			writeJSON(w, 400, map[string]string{"error": "请求体 JSON 非法: " + err.Error()})
			return
		}
		if err := c.Validate(); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		if err := SaveConfig(a.cfgPath, c); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		if err := a.engine.Reload(c); err != nil {
			writeJSON(w, 500, map[string]string{"error": "配置已保存但重载失败: " + err.Error()})
			return
		}
		a.log.Infof("配置已更新并热重载")
		writeJSON(w, 200, map[string]any{"ok": true, "config": c})
	default:
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
	}
}

func (a *API) status(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.engine.Status())
}

func (a *API) logs(w http.ResponseWriter, r *http.Request) {
	n := 200
	if v := r.URL.Query().Get("lines"); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p > 0 {
			n = p
		}
	}
	writeJSON(w, 200, map[string]any{"lines": a.log.Lines(n)})
}

func (a *API) ifaces(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"interfaces": Interfaces()})
}

func (a *API) engineCtl(w http.ResponseWriter, r *http.Request, start bool) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	var err error
	if start {
		err = a.engine.Start()
	} else {
		a.engine.Stop()
	}
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "running": a.engine.Running()})
}
