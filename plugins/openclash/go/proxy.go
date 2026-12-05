package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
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
		a.serveDashboard(w, r2, strings.TrimPrefix(p, "/ui/"))
	case p == "/yacd" || strings.HasPrefix(p, "/yacd/"):
		// YACD 已下线, 只保留 MetaCubeXD; 老链接统一回面板首页
		http.Redirect(w, r2, proxyPrefix+"/ui/", http.StatusFound)
	case strings.HasPrefix(p, "/api/") || p == "/api":
		a.apiMux.ServeHTTP(w, r2)
	case r2.Method == http.MethodPatch && p == "/clash/configs":
		// 面板(MetaCubeXD)切模式/日志等级走的是 Mihomo 原生 PATCH /configs,
		// 这里复用 /api/configs 的 handler: 转发到内核 + 成功后把 mode/log-level
		// 同步回 config.yaml, 保证面板切换即时生效且刷新/重启不回退。
		a.hPatchConfigs(w, r2)
	case r2.Method == http.MethodGet && p == "/clash/configs":
		// v1.0.17: 回显落盘的 dns/tun/sniffer/profile, 面板配置表单才不落回默认 fake-ip。
		a.hGetConfigs(w, r2)
	default:
		// 未知路径一律转给内核: 面板若用同源根路径调 API 也能工作
		a.coreProxy.ServeHTTP(w, r2)
	}
}

func (a *App) serveLanding(w http.ResponseWriter, r *http.Request) {
	ver, src := dashboardCurrent(a)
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
<a class="card" href="%s" target="_blank" rel="noopener noreferrer"><b>MetaCubeXD 面板</b><span>功能完整的 Clash.Meta 控制台 · 代理 / 规则 / 连接 / 日志 / 配置（只新窗口打开，需已登录并具备 OpenClash 权限）</span></a>
<a class="card" href="/plugins/openclash/index.html"><b>插件管理页</b><span>订阅、自定义规则、备份、面板更新与端口设置</span></a>
<p style="margin-top:24px;color:#6b7280;font-size:13px">面板已预置后端地址 <code>%s/clash</code>，密钥由引擎在代理层注入，无需手填。运行时配置(模式 / 日志等级 / 端口 / TUN / Sniffer 等)在面板里改，引擎会同步写回 config.yaml。</p>
<p style="color:#9ca3af;font-size:12px">面板版本 %s（%s）；在插件管理页「高级」里可在线更新到上游最新版或回退到内嵌版。</p>
</div></body></html>`, Version, a.Core.CoreVersion(), proxyPrefix, proxyPrefix+"/ui/", proxyPrefix, ver, src)
}

func dashboardBootstrap(installedVersion string) string {
	return fmt.Sprintf(`<style data-ikuai-openclash="hide-rules">a[href$="/rules"],a[href="/rules"],[data-rules-nav]{display:none!important}</style><script>(function(){
var backend=location.origin+%q,id="ikuai-openclash",panelVersion=%q;
window.__METACUBEXD_CONFIG__={defaultBackendURL:backend,githubToken:""};
window.__IKUAI_OPENCLASH_PANEL_VERSION__=panelVersion;
try{localStorage.setItem("endpointList",JSON.stringify([{id:id,url:backend,secret:"",label:"iKuai OpenClash"}]));localStorage.setItem("selectedEndpoint",id);}catch(e){}
/* v1.0.17: MetaCubeXD 自带版本检查直连 api.github.com, 在路由器页面上必定失败/被限流,
   表现为「一直提示有更新但点更新不成功」。面板更新统一由插件「高级→面板在线更新」
   (软件源 CDN, 已可装 ipk 即必可达) 负责; 这里把上游版本查询改成本地已装版本,
   让面板自身不再弹更新提示, 也不触发它那个必失败的 upgradeUI 通道。 */
(function(){
  var nativeFetch=window.fetch;
  if(typeof nativeFetch!=="function")return;
  window.fetch=function(input,init){
    var u=(typeof input==="string")?input:((input&&input.url)||"");
    if(/api\.github\.com\/repos\/MetaCubeX|github\.com\/MetaCubeX\/metacubexd\/releases/i.test(u)){
      var tag=(panelVersion&&/^v/.test(panelVersion))?panelVersion:"v"+panelVersion;
      var body=[{tag_name:tag,name:tag,draft:false,prerelease:false,assets:[],body:""}];
      return Promise.resolve(new Response(JSON.stringify(body),{status:200,headers:{"Content-Type":"application/json"}}));
    }
    return nativeFetch.apply(this,arguments);
  };
})();
/* v1.0.17: 规则页要拉取十万条规则, 整页卡顿。上游面板(含外部在线更新版)一律隐藏
   规则入口; 直接敲 /rules 地址也送回概览, 避免任何组件触发 /rules 全量请求。 */
function hideRules(){
  var as=document.querySelectorAll('a[href]');
  for(var i=0;i<as.length;i++){
    var h=as[i].getAttribute('href')||'';
    if(h==='/rules'||/\/rules$/.test(h)){as[i].style.setProperty('display','none','important');}
  }
}
if(/\/(rules)(\/|\?|$)/.test(location.pathname)){location.replace(location.pathname.replace(/\/(rules)(\/|\?|$)/,'/overview')+location.search);}
hideRules();
if(window.MutationObserver){new MutationObserver(hideRules).observe(document.documentElement,{childList:true,subtree:true});}
document.addEventListener('click',function(e){var a=e.target&&e.target.closest?e.target.closest('a[href]'):null;if(a&&/\/rules$/.test(a.getAttribute('href')||'')){e.preventDefault();}},true);
if(navigator.serviceWorker){navigator.serviceWorker.getRegistrations().then(function(rs){rs.forEach(function(r){if(r.scope.indexOf(%q)>=0)r.update();});}).catch(function(){});}
})();</script>`, proxyPrefix+"/clash", installedVersion, proxyPrefix+"/ui/")
}

func injectDashboardBootstrap(b []byte, installedVersion string) []byte {
	s := string(b)
	bootstrap := dashboardBootstrap(installedVersion)
	if strings.Contains(s, "<head>") {
		return []byte(strings.Replace(s, "<head>", "<head>"+bootstrap, 1))
	}
	return []byte(bootstrap + s)
}

func serveDashboardServiceWorker(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, `self.addEventListener("install",function(e){self.skipWaiting()});
self.addEventListener("activate",function(e){e.waitUntil(caches.keys().then(function(keys){return Promise.all(keys.map(function(k){return caches.delete(k)}))}).then(function(){return self.clients.claim()}))});
self.addEventListener("fetch",function(e){e.respondWith(fetch(e.request))});
`)
}

func (a *App) serveDashboard(w http.ResponseWriter, r *http.Request, name string) {
	if name == "" {
		name = "index.html"
	}
	if strings.Contains(name, "..") {
		http.NotFound(w, r)
		return
	}
	if name == "config.js" {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprintf(w, `window.__METACUBEXD_CONFIG__ = { defaultBackendURL: location.origin + %q, githubToken: '' };
`, proxyPrefix+"/clash")
		return
	}
	if name == "sw.js" {
		serveDashboardServiceWorker(w)
		return
	}
	b, err := readDashboardFile(a, name)
	if err != nil && filepath.Ext(name) == "" {
		name = "index.html"
		b, err = readDashboardFile(a, name)
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ext := filepath.Ext(name)
	ct := mime.TypeByExtension(ext)
	if ct == "" {
		ct = http.DetectContentType(b)
	}
	if ext == ".html" {
		ver, _ := dashboardCurrent(a)
		if v := dashboardVersionFromIndex(b); v != "" {
			ver = v
		}
		b = injectDashboardBootstrap(b, ver)
		ct = "text/html; charset=utf-8"
		w.Header().Set("Cache-Control", "no-store")
	} else if strings.HasPrefix(name, "_nuxt/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(b)))
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(b))
}
