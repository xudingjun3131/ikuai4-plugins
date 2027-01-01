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
var rawFetch=window.fetch;
window.__METACUBEXD_CONFIG__={defaultBackendURL:backend,githubToken:""};
window.__IKUAI_OPENCLASH_PANEL_VERSION__=panelVersion;
try{localStorage.setItem("endpointList",JSON.stringify([{id:id,url:backend,secret:"",label:"iKuai OpenClash"}]));localStorage.setItem("selectedEndpoint",id);}catch(e){}
/* v1.0.35: MetaCubeXD v1.281.1 自带「面板版本 / 内核版本」在线检查与升级按钮，
   但默认直连 api.github.com 与 mihomo /upgrade/ui，在路由器页面上会被限流、
   且下载面板到 mihomo 外部目录与插件面板目录冲突。这里把这两条链路桥接到
   插件自身的 /api/dashboard（软件源 CDN 优先、GitHub 回退、SHA256 校验、
   原子换入 <DataDir>/webui/mxd），使 metacubexd 面板内的在线更新按钮真正可用。
   内核版本更新仍由插件管理页统一维护，面板内核按钮不触发危险的二进制替换。 */
(function(){
  var nativeFetch=window.fetch;
  if(typeof nativeFetch!=="function")return;
  var root=location.origin+%q;
  var infoPromise=null;
  function dashInfo(){
    if(!infoPromise){
      infoPromise=nativeFetch(root+"/api/dashboard",{cache:"no-store"})
        .then(function(r){return r.json()}).catch(function(){return {}});
    }
    return infoPromise;
  }
  function isGithubRelease(u){
    return /^https:\/\/api\.github\.com\/repos\/MetaCubeX\/metacubexd\/releases(\?|\/|$)/i.test(u);
  }
  function isUpgradeUI(u,init){
    var m=(init&&init.method||"GET").toUpperCase();
    return m==="POST" && (u===backend+"/upgrade/ui" || u.indexOf(backend+"/upgrade/ui?")===0);
  }
  window.fetch=function(input,init){
    var u=(typeof input==="string")?input:((input&&input.url)||"");
    var m=(init&&init.method||(input&&input.method)||"GET").toUpperCase();
    if(isGithubRelease(u)){
      return dashInfo().then(function(d){
        var tag=d&&d.latest?String(d.latest):"";
        if(!tag)return new Response("[]",{status:200,headers:{"Content-Type":"application/json"}});
        if(tag.charAt(0)!=="v")tag="v"+tag;
        var rel={tag_name:tag,body:"MetaCubeXD 面板在线更新（插件软件源 CDN / GitHub 双通道）",
          published_at:new Date().toISOString(),draft:false,prerelease:false,
          assets:[{name:"compressed-dist.tgz",browser_download_url:d.download_url||""}]};
        return new Response(JSON.stringify([rel]),{status:200,headers:{"Content-Type":"application/json"}});
      });
    }
    if(/^https:\/\/api\.github\.com\/repos\//i.test(u)){
      return Promise.resolve(new Response("[]",{status:200,headers:{"Content-Type":"application/json"}}));
    }
    if(isUpgradeUI(u,init)){
      return nativeFetch(root+"/api/dashboard/update",{method:"POST",headers:{"Content-Type":"application/json"},body:"{}"})
        .then(function(r){return r.json().then(function(d){return {ok:!!d.ok,status:r.status,body:d}})})
        .then(function(d){
          if(!d.ok)return new Response(JSON.stringify({message:(d.body&&d.body.error)||"面板更新失败"}),{status:502,headers:{"Content-Type":"application/json"}});
          return new Response(JSON.stringify({ok:true}),{status:200,headers:{"Content-Type":"application/json"}});
        });
    }
    return nativeFetch.apply(this,arguments);
  };
})();
/* v1.0.21 [面板与内核解耦] 面板由 Go 引擎静态提供, 不依赖 mihomo。内核未运行时
   面板照样加载, 这里给一条常驻可点的恢复条: 轮询 /api/health, 内核掉线就显示
   「启动 / 重启内核」按钮, POST /api/core/restart(Stop 在停机态是 no-op, 再 Start)。
   这样内核没起来时用户仍能进面板、仍有入口把内核拉起来, 不会卡死在
   「面板进不去 → 没地方操作 → 无法恢复」。 */
(function(){
  var root=location.origin+%q;
  var box=null,btn=null,busy=false;
  function mount(){
    if(box)return;
    box=document.createElement('div');
    box.id='ikuai-openclash-core-guard';
    box.setAttribute('style','position:fixed;left:0;right:0;top:0;z-index:2147483647;background:#7f1d1d;color:#fff;padding:10px 16px;font:13px/1.7 system-ui,-apple-system,sans-serif;box-shadow:0 2px 12px rgba(0,0,0,.35);display:flex;gap:12px;align-items:center;flex-wrap:wrap');
    var txt=document.createElement('span');
    txt.textContent='Mihomo 内核未运行 —— 面板已就绪，点右侧按钮启动内核（不影响面板本身）。';
    btn=document.createElement('button');
    btn.textContent='启动 / 重启内核';
    btn.setAttribute('style','background:#fff;color:#7f1d1d;border:0;border-radius:4px;padding:5px 12px;font-weight:600;cursor:pointer');
    btn.onclick=function(){
      if(busy)return;busy=true;btn.textContent='正在启动…';
      rawFetch(root+'/api/core/restart',{method:'POST',headers:{'Content-Type':'application/json'},body:'{}'})
        .then(function(){btn.textContent='已下发，正在检测…';setTimeout(function(){busy=false;if(btn)btn.textContent='启动 / 重启内核';check();},2500)})
        .catch(function(){busy=false;if(btn)btn.textContent='启动失败，点此重试'});
    };
    box.appendChild(txt);box.appendChild(btn);
    (document.body||document.documentElement).appendChild(box);
  }
  function unmount(){if(box&&box.parentNode){box.parentNode.removeChild(box);box=null;btn=null}}
  function check(){
    rawFetch(root+'/api/health',{cache:'no-store'}).then(function(r){return r.json()}).then(function(d){
      if(d&&d.core_running)unmount();else mount();
    }).catch(function(){});
  }
  function boot(){check();setInterval(check,5000)}
  if(document.readyState==='loading')document.addEventListener('DOMContentLoaded',boot);else boot();
})();
})();</script>`, proxyPrefix+"/clash", installedVersion, proxyPrefix+"/ui/", proxyPrefix)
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
