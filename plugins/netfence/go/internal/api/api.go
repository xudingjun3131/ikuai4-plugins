// Package api exposes the netfence engine over a localhost-only HTTP API.
// The plugin page (html/index.html) is served by the router Web service and
// talks to this API through the firmware /plugin_proxy/<name>/ same-origin
// proxy, so no CORS and no credentials cross the iframe boundary.
//
// [write-plane] v1.1.0: 只读端点对未实现 method 返回 405(不再 200 假成功);
// 补齐 lists/threat 写入端点、审计清理、ACL 受控下发与策略版本冲突检测。
package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ikuai4/netfence/internal/core"
)

type Server struct {
	eng     *core.Engine
	version string
	cfgDir  string
	mux     *http.ServeMux

	mu        sync.Mutex
	policyRev int64 // 每次 Replace/Save/Reload 递增; UI 带 X-Policy-Rev 提交, 落后则 409
	applied   bool  // ACL 是否已下发到内核
}

func New(eng *core.Engine, version, cfgDir string) *Server {
	s := &Server{eng: eng, version: version, cfgDir: cfgDir, mux: http.NewServeMux()}
	s.routes()
	return s
}

// Handler 统一给请求体加大小上限, 防止超大 JSON 打满内存。
// lists/threat 允许 4MB 列表体(留 64KB 给 JSON 包装), 其余管理端点 1MB。
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := int64(1 << 20)
		if strings.HasPrefix(r.URL.Path, "/api/lists") || strings.HasPrefix(r.URL.Path, "/api/threat") {
			limit = (4 << 20) + (64 << 10)
		}
		if r.Body != nil && r.Body != http.NoBody {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		s.mux.ServeHTTP(w, r)
	})
}

func (s *Server) routes() {
	s.mux.HandleFunc("/api/health", s.health)
	s.mux.HandleFunc("/api/status", s.status)
	s.mux.HandleFunc("/api/decide", s.decide)
	s.mux.HandleFunc("/api/policy", s.policy)
	s.mux.HandleFunc("/api/audit", s.audit)
	s.mux.HandleFunc("/api/summary", s.summary)
	s.mux.HandleFunc("/api/apps", s.apps)
	s.mux.HandleFunc("/api/lists", s.lists)
	s.mux.HandleFunc("/api/threat", s.threat)
	s.mux.HandleFunc("/api/acl", s.acl)
	s.mux.HandleFunc("/api/acl/apply", s.aclApply)
	s.mux.HandleFunc("/api/reload", s.reload)
	// v1.2.0: 防绕过 / 分类管控 / 强制安全搜索
	s.mux.HandleFunc("/api/controls", s.controls)
	s.mux.HandleFunc("/api/bypass", s.bypass)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func methodNotAllowed(w http.ResponseWriter, allowed string) {
	w.Header().Set("Allow", allowed)
	http.Error(w, "method not allowed, allowed: "+allowed, http.StatusMethodNotAllowed)
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	writeJSON(w, map[string]any{
		"ok": true, "version": s.version, "uptime_s": int(s.eng.Uptime().Seconds()),
		"time": time.Now().UTC().Format(time.RFC3339), "schedule_tz": "Asia/Shanghai(+08:00)",
	})
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	s.mu.Lock()
	applied, rev := s.applied, s.policyRev
	s.mu.Unlock()
	writeJSON(w, map[string]any{
		"version":           s.version,
		"uptime_s":          int(s.eng.Uptime().Seconds()),
		"lists":             s.eng.Filter.Stats(),
		"threat":            s.eng.Threat.Stats(),
		"policy_rules":      len(s.eng.Policy.List()),
		"app_signatures":    len(s.eng.AppID.List()),
		"audit":             s.eng.Audit.Summary(time.Now().Add(-24 * time.Hour)),
		"acl_applied":       applied,
		"policy_rev":        rev,
		"schedule_tz":       "Asia/Shanghai(+08:00)",
		"controls":          s.eng.ControlsSnapshot(),
		"bypass_categories": s.eng.BypassSnapshot().Counts(),
		"acl_backend":       string(core.DetectACLBackend()),
	})
}

// decide 是"策略预演": 强制 DryRun=true, 绝不写行为审计(D6)。
// 真实流量裁决由 DNS 数据面在引擎内部调用 Decide, 不走这个端点。
func (s *Server) decide(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	var req core.Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	req.DryRun = true // 服务端强制, 客户端无法伪造真实流量记录
	writeJSON(w, s.eng.Decide(req))
}

// policy: GET 返回裸数组(兼容既有页面/测试) + X-Policy-Rev 响应头;
// PUT 接受裸数组, 若带 X-Policy-Rev 则做乐观并发检查, 落后返回 409(D11)。
func (s *Server) policy(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.mu.Lock()
		rev := s.policyRev
		s.mu.Unlock()
		w.Header().Set("X-Policy-Rev", strconv.FormatInt(rev, 10))
		writeJSON(w, s.eng.Policy.List())
	case http.MethodPut, http.MethodPost:
		var rs []core.Rule
		if err := json.NewDecoder(r.Body).Decode(&rs); err != nil {
			http.Error(w, "bad policy: "+err.Error(), http.StatusBadRequest)
			return
		}
		if rs == nil {
			http.Error(w, "rules 不能为空(至少保留一条默认规则)", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if h := r.Header.Get("X-Policy-Rev"); h != "" {
			clientRev, err := strconv.ParseInt(h, 10, 64)
			if err != nil || clientRev != s.policyRev {
				http.Error(w, "策略版本冲突: 请重新载入后再保存", http.StatusConflict)
				return
			}
		}
		s.eng.Policy.Replace(rs...)
		if err := s.eng.Policy.SaveFile(filepath.Join(s.cfgDir, "policy.json")); err != nil {
			http.Error(w, "save failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		s.policyRev++
		w.Header().Set("X-Policy-Rev", strconv.FormatInt(s.policyRev, 10))
		writeJSON(w, map[string]any{"ok": true, "rules": len(rs), "rev": s.policyRev})
	default:
		methodNotAllowed(w, "GET, PUT")
	}
}

func (s *Server) audit(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		limit := 100
		if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 {
			limit = n
		}
		writeJSON(w, s.eng.Audit.Query(core.AuditQuery{
			ClientIP: q.Get("client"), App: q.Get("app"),
			Category: core.Category(q.Get("category")), Action: core.Action(q.Get("action")),
			Source: q.Get("source"), Limit: limit,
		}))
	case http.MethodDelete:
		s.eng.Audit.Clear()
		writeJSON(w, map[string]any{"ok": true})
	default:
		methodNotAllowed(w, "GET, DELETE")
	}
}

func (s *Server) summary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	writeJSON(w, s.eng.Audit.Summary(time.Now().Add(-24*time.Hour)))
}

func (s *Server) apps(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	writeJSON(w, s.eng.AppID.List())
}

// lists: GET 只读; POST 写入 named .txt; DELETE 删除。写入后引擎 Reload 生效。
func (s *Server) lists(w http.ResponseWriter, r *http.Request) {
	dir := filepath.Join(s.cfgDir, "lists")
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]any{
			"stats": s.eng.Filter.Stats(), "domains": s.eng.Filter.SortedDomains(),
			"files": listTxtFiles(dir),
		})
	case http.MethodPost:
		var body struct {
			Name string `json:"name"`
			Body string `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		// 空/全注释列表会把过滤规则清空: 落盘前先解析一次, 无有效条目直接拒绝。
		// threat 端点用 IP/CIDR 格式, 不走这里的 ParseList 语义。
		probe := core.NewFilterList()
		if n := probe.ParseList(body.Name, body.Body, core.CatAds); n == 0 {
			http.Error(w, "列表无有效条目(空文件或全是注释), 已拒绝写入", http.StatusBadRequest)
			return
		}
		n, err := core.WriteListFile(dir, body.Name, body.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := s.eng.Reload(s.cfgDir); err != nil {
			http.Error(w, "reload failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "name": body.Name, "entries": n,
			"domains": len(s.eng.Filter.SortedDomains())})
	case http.MethodDelete:
		name := r.URL.Query().Get("name")
		if err := core.RemoveListFile(dir, name); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := s.eng.Reload(s.cfgDir); err != nil {
			http.Error(w, "reload failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "deleted": name})
	default:
		methodNotAllowed(w, "GET, POST, DELETE")
	}
}

// threat: GET 只读; POST 写入 named .txt; DELETE 删除。
func (s *Server) threat(w http.ResponseWriter, r *http.Request) {
	dir := filepath.Join(s.cfgDir, "threat")
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]any{"stats": s.eng.Threat.Stats(),
			"ips": s.eng.Threat.IPs(), "files": listTxtFiles(dir)})
	case http.MethodPost:
		var body struct {
			Name string `json:"name"`
			Body string `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		n, err := core.WriteListFile(dir, body.Name, body.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := s.eng.Reload(s.cfgDir); err != nil {
			http.Error(w, "reload failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "name": body.Name, "entries": n,
			"ips": len(s.eng.Threat.IPs())})
	case http.MethodDelete:
		name := r.URL.Query().Get("name")
		if err := core.RemoveListFile(dir, name); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := s.eng.Reload(s.cfgDir); err != nil {
			http.Error(w, "reload failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "deleted": name})
	default:
		methodNotAllowed(w, "GET, POST, DELETE")
	}
}

func listTxtFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []string{}
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".txt") {
			out = append(out, e.Name())
		}
	}
	return out
}

// acl: GET 只渲染(applied:false), 不下发。v1.2.0 起同时给出固件真实后端:
// 加固固件无 nft / 无 nf_tables, 走 iptables-legacy; 两种规则集都可预览。
func (s *Server) acl(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	cfg := s.eng.EffectiveACL()
	ruleset, err := s.eng.RenderACL()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	legacy, lerr := core.RenderIPTablesLegacy(cfg)
	if lerr != nil {
		legacy = "渲染失败: " + lerr.Error()
	}
	backend := core.DetectACLBackend()
	if r.URL.Query().Get("format") == "text" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		want := r.URL.Query().Get("backend")
		text := ruleset
		if want == "legacy" || (want == "" && backend == core.BackendIPTables) {
			text = legacy
		}
		_, _ = w.Write([]byte(text))
		return
	}
	s.mu.Lock()
	applied := s.applied
	s.mu.Unlock()
	writeJSON(w, map[string]any{
		"ruleset": ruleset, "ruleset_legacy": legacy,
		"backend": string(backend), "nftables_available": backend == core.BackendNFTables,
		"applied": applied,
		"hint":    "仅预览; 确认无误后用 POST /api/acl/apply 下发, DELETE 撤销",
	})
}

// aclApply: POST 带 confirm=true 才真正下发; DELETE 撤销(自有链/自有表)。
func (s *Server) aclApply(w http.ResponseWriter, r *http.Request) {
	cfg := s.eng.EffectiveACL()
	switch r.Method {
	case http.MethodPost:
		var body struct {
			Confirm bool `json:"confirm"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		if !body.Confirm {
			http.Error(w, "需要二次确认: 提交 confirm=true 才会真正下发内核规则", http.StatusBadRequest)
			return
		}
		backend, out, err := core.ApplyACL(cfg)
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "applied": false, "backend": string(backend), "error": err.Error(), "output": out})
			return
		}
		s.mu.Lock()
		s.applied = true
		s.mu.Unlock()
		writeJSON(w, map[string]any{"ok": true, "applied": true, "backend": string(backend), "output": out})
	case http.MethodDelete:
		backend, out, err := core.FlushACL(cfg)
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "backend": string(backend), "error": err.Error(), "output": out})
			return
		}
		s.mu.Lock()
		s.applied = false
		s.mu.Unlock()
		writeJSON(w, map[string]any{"ok": true, "applied": false, "backend": string(backend), "output": out})
	default:
		methodNotAllowed(w, "POST, DELETE")
	}
}

func (s *Server) reload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if err := s.eng.Reload(s.cfgDir); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	s.policyRev++
	s.mu.Unlock()
	writeJSON(w, map[string]any{"ok": true})
}

// controls: GET 读当前开关; PUT 校验 + 原子落盘 + 热重载(不重启进程)。
// 非法自定义域名直接 400, 不静默丢弃, 避免「以为加了规则其实没生效」。
func (s *Server) controls(w http.ResponseWriter, r *http.Request) {
	path := filepath.Join(s.cfgDir, "controls.json")
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, s.eng.ControlsSnapshot())
	case http.MethodPut, http.MethodPost:
		var c core.Controls
		if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		n, err := c.Normalize()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := core.SaveControls(path, n); err != nil {
			http.Error(w, "save failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if err := s.eng.Reload(s.cfgDir); err != nil {
			http.Error(w, "reload failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "controls": s.eng.ControlsSnapshot()})
	default:
		methodNotAllowed(w, "GET, PUT")
	}
}

// bypass: GET 返回防绕过分类统计、内置条目、自定义域名与可订阅的上游清单。
// 只读端点, 未实现的 method 一律 405(不假成功)。
func (s *Server) bypass(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	g := s.eng.BypassSnapshot()
	writeJSON(w, map[string]any{
		"categories":          g.Counts(),
		"entries":             g.Entries(),
		"extra":               g.Extras(),
		"safe_search_targets": core.SafeSearchTargets(),
		"controls":            s.eng.ControlsSnapshot(),
		"upstream_lists": map[string]string{
			"hagezi_doh_vpn_tor_proxy_bypass": "https://cdn.jsdelivr.net/gh/hagezi/dns-blocklists@latest/adblock/doh-vpn-proxy-bypass.txt",
			"hagezi_doh_only":                 "https://cdn.jsdelivr.net/gh/hagezi/dns-blocklists@latest/adblock/doh.txt",
			"oneoffdallas_dohservers":         "https://raw.githubusercontent.com/oneoffdallas/dohservers/master/list.txt",
		},
	})
}
