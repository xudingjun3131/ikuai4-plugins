package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"net/http/httputil"
	"path/filepath"
	"strings"
	"time"
)

func (a *App) initHandlers() {
	a.apiMux = a.buildAPIMux()
	a.coreProxy = a.buildCoreProxy()
}

func (a *App) buildCoreProxy() http.Handler {
	return &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			p := req.URL.Path
			if strings.HasPrefix(p, "/clash") {
				p = strings.TrimPrefix(p, "/clash")
				if p == "" {
					p = "/"
				}
			}
			req.URL.Scheme = "http"
			req.URL.Host = a.Core.CtrlAddr
			req.URL.Path = p
			req.URL.RawPath = ""
			req.Host = a.Core.CtrlAddr
			// 强制使用引擎自己生成的密钥, 面板不需要知道也不会暴露它
			req.Header.Set("Authorization", "Bearer "+a.Core.BearerSecret())
			req.Header.Del("X-Plugin-Proxy")
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			fail(w, http.StatusBadGateway, "Mihomo 内核不可达: "+err.Error())
		},
		FlushInterval: 100 * time.Millisecond,
	}
}

func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if strings.HasPrefix(p, proxyPrefix) {
		p = strings.TrimPrefix(p, proxyPrefix)
		if p == "" {
			p = "/"
		}
	}
	r2 := r.Clone(r.Context())
	u := *r.URL
	u.Path = p
	u.RawPath = ""
	r2.URL = &u
	r2.Header = r.Header.Clone()

	switch {
	case p == "/":
		a.serveLanding(w, r2)
	case p == "/ui":
		http.Redirect(w, r2, proxyPrefix+"/ui/", http.StatusFound)
	case strings.HasPrefix(p, "/ui/"):
		a.serveDashboard(w, r2, "mxd", strings.TrimPrefix(p, "/ui/"))
	case p == "/yacd":
		http.Redirect(w, r2, proxyPrefix+"/yacd/", http.StatusFound)
	case strings.HasPrefix(p, "/yacd/"):
		a.serveDashboard(w, r2, "yacd", strings.TrimPrefix(p, "/yacd/"))
	case strings.HasPrefix(p, "/api/") || p == "/api":
		a.apiMux.ServeHTTP(w, r2)
	case r2.Method == http.MethodPatch && p == "/clash/configs":
		// 面板(MetaCubeXD/YACD)切模式/日志等级走的是 Mihomo 原生 PATCH /configs,
		// 这里复用 /api/configs 的 handler: 转发到内核 + 成功后把 mode/log-level
		// 同步回 config.yaml, 保证面板切换即时生效且刷新/重启不回退。
		a.hPatchConfigs(w, r2)
	default:
		// 未知路径一律转给内核: 面板若用同源根路径调 API 也能工作
		a.coreProxy.ServeHTTP(w, r2)
	}
}

func (a *App) serveLanding(w http.ResponseWriter, r *http.Request) {
	_, st := a.Store.Snapshot()
	dash := proxyPrefix + "/ui/"
	if st.Dashboard == "yacd" {
		dash = proxyPrefix + "/yacd/"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>OpenClash</title>
<style>body{font:15px/1.7 -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;background:#f5f7fa;color:#1f2937;margin:0;padding:40px}
.wrap{max-width:720px;margin:auto;background:#fff;border-radius:12px;padding:32px;box-shadow:0 2px 12px rgba(0,0,0,.06)}
h1{margin:0 0 6px;font-size:24px}.sub{color:#6b7280;margin-bottom:28px}
a.card{display:block;padding:16px 18px;margin:12px 0;border:1px solid #e5e7eb;border-radius:9px;text-decoration:none;color:#111827}
a.card:hover{border-color:#2563eb;background:#f0f6ff}.card b{font-size:16px}.card span{display:block;color:#6b7280;font-size:13px;margin-top:4px}
code{background:#f3f4f6;padding:2px 5px;border-radius:4px;font-size:12px}</style></head>
<body><div class="wrap"><h1>OpenClash</h1>
<div class="sub">Mihomo 内核 · 引擎版本 %s · 内核 %s · <a href="%s/api/health">健康检查</a></div>
<a class="card" href="%s"><b>MetaCubeXD 面板</b><span>功能完整的 Clash.Meta 控制台 · 代理 / 规则 / 连接 / 日志 / 配置</span></a>
<a class="card" href="%s/yacd/"><b>YACD 面板</b><span>轻量经典面板 · 节点切换与连接管理</span></a>
<a class="card" href="/plugins/openclash/index.html"><b>插件管理页</b><span>订阅、配置编辑、备份、定时更新与端口设置</span></a>
<p style="margin-top:24px;color:#6b7280;font-size:13px">两个面板都已预置后端地址 <code>%s/clash</code>，密钥由引擎在代理层注入，无需手填。</p>
<p style="color:#9ca3af;font-size:12px">默认面板：<a href="%s">%s</a>（可在插件管理页「高级」里切换）</p>
</div></body></html>`, Version, a.Core.CoreVersion(), proxyPrefix, proxyPrefix+"/ui/", proxyPrefix, proxyPrefix, dash, st.Dashboard)
}

// serveDashboard 从 embed FS 提供面板静态文件, 并注入同源后端地址。
func (a *App) serveDashboard(w http.ResponseWriter, r *http.Request, which, name string) {
	if name == "" {
		name = "index.html"
	}
	if strings.Contains(name, "..") {
		http.NotFound(w, r)
		return
	}
	if which == "mxd" && name == "config.js" {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprintf(w, `window.__METACUBEXD_CONFIG__ = { defaultBackendURL: location.origin + %q, githubToken: '' };
window.metacubexd = { endpoint: { url: location.origin + %q, secret: '' } };
`, proxyPrefix+"/clash", proxyPrefix+"/clash")
		return
	}
	var fsys fs.FS
	if which == "mxd" {
		fsys = a.mxdFS
	} else {
		fsys = a.yacdFS
	}
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if which == "yacd" && name == "index.html" {
		// yacd 在 #app 上读 data-base-url; 该内联脚本在 body 解析期执行,
		// 早于 head 里的 defer 模块脚本, 因此模块读到的是注入后的地址。
		const old = `<div id="app" data-base-url="http://127.0.0.1:9090"></div>`
		inject := old + "\n<script>document.getElementById('app').setAttribute('data-base-url', location.origin + \"" + proxyPrefix + "/clash\");</script>"
		b = []byte(strings.Replace(string(b), old, inject, 1))
	}
	ct := mime.TypeByExtension(filepath.Ext(name))
	if ct == "" {
		ct = http.DetectContentType(b)
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	http.ServeContent(w, r, name, time.Now(), bytes.NewReader(b))
}
