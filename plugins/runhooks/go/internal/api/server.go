package api

import (
	"net/http"
	"time"
)

// [plugin-proxy] iKuai 加固: WebUI 经路由器同源 /plugin_proxy/runhooks/ 代理
// (OpenResty 校验 sess_key 后 StripPrefix 转发, 引擎 webui 只绑 127.0.0.1)。
// 引擎同时挂两套路径: 裸 /api/* 与 /assets/* (代理剥前缀后落到这里, 也是
// service.sh 本地调用的形态), 以及 /plugin_proxy/runhooks/* 前缀路径(旧固件
// 直连 IP:18081 时的形态)。根路径仅直连(无 X-Plugin-Proxy 头)时 302 跳前缀,
// 代理来的根路径请求直接服 SPA——否则 Location 回环。
const WebPrefix = "/plugin_proxy/runhooks"

// NewMux builds the control-plane HTTP mux (health, flows, ca.pem, SPA).
func NewMux(d Deps) *http.ServeMux {
	mux := http.NewServeMux()
	// [metrics] 未注入时建一个不启动 ticker 的采集器(测试/内嵌场景按需被动采样)。
	met := d.Metrics
	if met == nil {
		met = NewMetrics(d.Version, d.DataDir, d.Store)
	}
	mux.HandleFunc("/api/health", HealthHandler(d.Version))
	media := newMediaStore(d.DataDir)
	mux.HandleFunc("/api/media/access", media.mediaAccess)
	mux.HandleFunc("/api/media/manifests", media.manifestsCollection)
	mux.HandleFunc("/api/media/manifests/", media.manifestsItem)
	mux.HandleFunc("/api/flows", flowsCollection(d.Store))
	mux.HandleFunc("/api/flows/", getFlowHandler(d.Store))
	mux.HandleFunc("/api/events", eventsHandler(d.Store))
	mux.HandleFunc("/api/capture", captureHandler(d.Store))
	mux.HandleFunc("/api/capture/policy", capturePolicyHandler(d.Capture))
	mux.HandleFunc("/api/devices", devicesHandler(d.Capture))
	mux.HandleFunc("/api/export/har", exportHARHandler(d.Store, d.Version))
	mux.HandleFunc("/api/ca.pem", caPEMHandler(d.RootPEM))
	mux.HandleFunc("/api/rules", rulesCollection(d.Groups, d.Rules, d.OnRulesChange))
	mux.HandleFunc("/api/rules/", rulesItem(d.Groups, d.Rules, d.OnRulesChange))
	// [rules-import v1.2.1.0] 粘贴导入(JSON/YAML): 精确路由优先于 /api/rules/ 前缀。
	mux.HandleFunc("/api/rules/import", rulesImportHandler(d.Rules, d.OnRulesChange))
	mux.HandleFunc("/api/rules/bundle", bundleHandler(d.Rules))
	mux.HandleFunc("/api/breakpoints", breakpointsCollection(d.Breakpoints))
	mux.HandleFunc("/api/breakpoints/", breakpointsItem(d.Breakpoints))
	mux.HandleFunc("/api/diagnostics", diagnosticsHandler(d.ScriptRunner))
	mux.HandleFunc("/api/perfdiag", perfDiagHandler(d.Version, d.DataDir))
	mux.HandleFunc("/api/metrics", met.metricsHandler)
	mux.HandleFunc("/api/timeseries", met.seriesHandler)
	mux.HandleFunc("/api/rest/send", restSendHandler(d.REST))
	mux.HandleFunc("/api/rest/from-flow/", restFromFlowHandler(d.REST, d.Store))
	mux.HandleFunc("/api/rest/env", restEnvHandler(d.REST))
	mux.HandleFunc("/api/rest/collections", restCollectionsHandler(d.REST))
	mux.HandleFunc("/api/rest/collections/", restCollectionsHandler(d.REST))
	mux.HandleFunc("/api/subscriptions", subscriptionsCollection(d.Subs))
	mux.HandleFunc("/api/subscriptions/", subscriptionsItem(d.Subs, d.Rules))
	// [groups v1.6] 需求组: 规则/脚本/设备/域名收进一个组, 多组勾选共用抓包条件。
	mux.HandleFunc("/api/groups", groupsCollection(d.Groups, d.Capture))
	mux.HandleFunc("/api/groups/", groupsItem(d.Groups))
	// [groups-git-sync] 需求组从 Git 仓库同步: 配置读写 + 立即同步。
	// 精确路径优先于 /api/groups/ 前缀匹配, 不会落到 groupsItem。
	mux.HandleFunc("/api/groups/git-sync", groupGitSyncHandler(d.GitSync))
	mux.HandleFunc("/api/groups/git-sync/run", groupGitSyncRunHandler(d.GitSync))
	// [apikey] v1.1.49.9: key management (UI session / local only — the
	// handlers refuse API-key-authed callers, see authkeys.go).
	if d.Keys != nil {
		mux.HandleFunc("/api/auth/keys", authKeysCollection(d.Keys))
		mux.HandleFunc("/api/auth/keys/", authKeysItemHandler(d.Keys))
	}
	registerPhaseB(mux, d)
	if d.Protocol != nil {
		d.Protocol.RegisterRoutes(mux)
	}
	// [egress-camo 1.7.4.3] 出口伪装联动（FakeHTTP/FakeSIP/NetLoom QUIC 协调与自检）。
	// 不新增监听端口：走既有 API 通道与本地 plugin_* 调用。
	camo := d.Camo
	if camo == nil {
		camo = NewCamoService()
	}
	mux.HandleFunc("/api/egress-camo", camo.statusHandler(d.Protocol))
	mux.HandleFunc("/api/egress-camo/apply", camo.applyHandler(d.Protocol))
	mux.HandleFunc("/api/egress-camo/verify", camo.verifyHandler(d.Protocol))
	mux.Handle("/", spaHandler())
	return mux
}

// NewServer returns an http.Server bound to addr with the control API mux.
// [fd-limit] 真机实测: 浏览器/探针的 keep-alive 连接只增不减, 默认 nofile(1024)
// 被吃光后 accept4 报 too many open files, WebUI 整个拒服。IdleTimeout 到点收
// 空闲 keep-alive; ReadHeaderTimeout 防慢速头攻击。**不能设 ReadTimeout/
// WriteTimeout** —— /api/events 是 SSE 长连接, 写超时会把它掐掉。
// [plugin-proxy] 双挂载见 WebPrefix 注释: 裸路径(代理剥前缀后/service.sh 本地)
// + 前缀路径(旧固件直连); 根路径仅直连时 302 跳前缀。
func NewServer(addr string, d Deps) *http.Server {
	mux := NewMux(d)
	return &http.Server{
		Addr:              addr,
		Handler:           noStore(withRootPrefix(mux)),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
}

// NewLanServer returns an http.Server for the LAN control-plane listener
// (-api-lan-addr). Every request is gated by lanKeyAuth: firmware proxy
// header, /api/health, or a valid API key — no fail-open (zero keys still
// requires creating one through the UI first).
func NewLanServer(addr string, d Deps) *http.Server {
	if d.Keys == nil {
		// No key store wired: refuse to open a LAN listener without auth.
		mux := http.NewServeMux()
		mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "api key store unavailable", http.StatusServiceUnavailable)
		})
		return &http.Server{Addr: addr, Handler: noStore(mux), ReadHeaderTimeout: 15 * time.Second, IdleTimeout: 90 * time.Second}
	}
	mux := NewMux(d)
	var h http.Handler = lanKeyAuth(d.Keys, mux)
	return &http.Server{
		Addr:              addr,
		Handler:           noStore(withRootPrefix(h)),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
}

// withRootPrefix applies the [plugin-proxy] dual mount: bare paths (proxy
// strips the prefix / service.sh local calls) plus the /plugin_proxy/runhooks
// prefix form (old-firmware direct connect); bare root 302s to the prefix.
func withRootPrefix(h http.Handler) http.Handler {
	if WebPrefix != "" && WebPrefix != "/" {
		root := http.NewServeMux()
		root.Handle(WebPrefix+"/", http.StripPrefix(WebPrefix, h))
		root.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/" && r.Header.Get("X-Plugin-Proxy") != "1" {
				http.Redirect(w, r, WebPrefix+"/", http.StatusFound)
				return
			}
			h.ServeHTTP(w, r)
		})
		return root
	}
	return h
}

// [no-store v1.7.1.3] 控制面所有响应一律禁用缓存。
// 原因: 插件 WebUI 经 /plugin_proxy/runhooks/ 由 OpenResty 反代到本引擎,
// 反代与 spaHandler 都不设 Cache-Control, 浏览器按启发式缓存旧入口页与
// 带 hash 的 assets, 升级后旧 bundle 仍在内存里跑(admin 反馈「静态文件被
// 缓存太严重」)。no-store 同时掐掉 304 协商缓存与重定向缓存。
// 注意: 只预置响应头, 不包装 ResponseWriter —— /api/events 需要
// w.(http.Flusher) 类型断言成立, 包装会让 SSE 直接 500。
const noStoreValue = "no-store, no-cache, must-revalidate, max-age=0"

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", noStoreValue)
		h.Set("Pragma", "no-cache")
		h.Set("Expires", "0")
		next.ServeHTTP(w, r)
	})
}
