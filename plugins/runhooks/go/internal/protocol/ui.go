package protocol

import "net/http"

// 内置协议管理页：不依赖 npm 前端 bundle，独立可访问，展示并操作全部协议平台能力。
const protocolUIHTML = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><title>NetLoom 协议解密改写平台</title>
<style>
body{font:14px/1.6 system-ui,sans-serif;margin:0;background:#eef2ec;color:#16241f}
header{background:#0e211c;color:#eef2ec;padding:14px 22px;font-weight:600}
main{max-width:1100px;margin:18px auto;padding:0 16px}
.card{background:#fff;border:1px solid #d8dfd6;border-radius:10px;padding:14px 18px;margin-bottom:14px}
h2{margin:0 0 10px;font-size:16px;color:#0e211c}
pre{background:#f4f7f2;border:1px solid #e2e8df;border-radius:6px;padding:10px;overflow:auto;max-height:280px;font-size:12px}
button{background:#0e211c;color:#fff;border:0;border-radius:6px;padding:6px 12px;cursor:pointer;margin-right:6px}
button:hover{opacity:.85}
input,select{font:inherit;padding:5px 8px;border:1px solid #cdd6ca;border-radius:5px;margin-right:6px}
.row{display:flex;gap:8px;align-items:center;flex-wrap:wrap;margin-bottom:8px}
small{color:#5a6b60}
</style></head><body>
<header>NetLoom · 全功能解密改写平台 <small id="ver"></small></header>
<main>
<div class="card"><h2>总览</h2><div class="row"><button onclick="load()">刷新</button><span id="status"></span></div><pre id="overview"></pre></div>
<div class="card"><h2>原生处理器 / 配额 / 开关</h2><div class="row">
<input id="hName" placeholder="处理器名"><input id="hRps" type="number" placeholder="maxRps" style="width:90px">
<input id="hInflight" type="number" placeholder="maxInFlight" style="width:110px">
<button onclick="setHandler(true)">启用</button><button onclick="setHandler(false)">停用</button><button onclick="setLimits()">设配额</button>
</div><pre id="handlers"></pre></div>
<div class="card"><h2>TCP/UDP 数据面</h2><div class="row">
<label><input type="checkbox" id="dpEnabled"> 启用</label>
<input id="dpTcp" placeholder="TCP 监听 0.0.0.0:18070" style="width:220px">
<input id="dpUdp" placeholder="UDP 监听 0.0.0.0:18071" style="width:220px">
<button onclick="saveDP()">应用</button>
</div><pre id="dp"></pre></div>
<div class="card"><h2>QUIC 策略与接入点</h2><div class="row">
<label><input type="checkbox" id="qEnabled"> 启用</label><label><input type="checkbox" id="qBlock"> 阻断 UDP/443 回退 TCP</label>
<label><input type="checkbox" id="qIntercept"> 交给 QUIC Handler</label><button onclick="saveQUIC()">应用</button>
</div><pre id="quic"></pre></div>
<div class="card"><h2>会话密钥 / 加密备份</h2><div class="row">
<input id="kScope" placeholder="scope" style="width:120px"><input id="kName" placeholder="name" style="width:140px">
<input id="kValue" placeholder="value" style="width:220px"><button onclick="putKey()">写入</button>
<input id="kPass" placeholder="备份口令" type="password" style="width:140px"><button onclick="exportKeys()">导出</button><button onclick="importKeys()">导入</button>
</div><pre id="keys"></pre></div>
<div class="card"><h2>协议描述 DSL / 扩展注册表</h2><div class="row"><button onclick="loadSpecs()">刷新描述</button><button onclick="loadExt()">刷新扩展</button></div>
<pre id="specs"></pre><pre id="ext"></pre></div>
</main><script>
var BASE = location.pathname.replace(/\/api\/protocol\/ui\/?$/, '');
function api(path, method, body){return fetch(BASE+'/api/protocol/'+path,{method:method||'GET',headers:{'Content-Type':'application/json'},body:body?JSON.stringify(body):undefined}).then(r=>r.json())}
function show(id,o){document.getElementById(id).textContent=JSON.stringify(o,null,2)}
function load(){api('overview').then(d=>{
 show('overview',d);show('handlers',d.handlers);show('dp',d.dataplane);show('quic',{quic:d.quic,handlers:d.quicHandlers});
 show('keys',d.keys);show('ext',d.extensions);
 document.getElementById('status').textContent='处理器 '+(d.handlers||[]).length+' · 密钥 '+(d.keys||[]).length;
 if(d.dataplane){document.getElementById('dpEnabled').checked=d.dataplane.enabled;document.getElementById('dpTcp').value=d.dataplane.tcpListen||'';document.getElementById('dpUdp').value=d.dataplane.udpListen||''}
 if(d.quic){document.getElementById('qEnabled').checked=d.quic.enabled;document.getElementById('qBlock').checked=d.quic.block;document.getElementById('qIntercept').checked=d.quic.intercept}
}).catch(e=>document.getElementById('status').textContent='ERR '+e)}
function setHandler(en){var n=document.getElementById('hName').value;if(!n)return;api('handlers/'+encodeURIComponent(n),'POST',{enabled:en}).then(load)}
function setLimits(){var n=document.getElementById('hName').value;if(!n)return;api('handlers/'+encodeURIComponent(n)+'/limits','POST',{maxRps:+document.getElementById('hRps').value||0,maxInFlight:+document.getElementById('hInflight').value||0}).then(load)}
function saveDP(){api('dataplane','POST',{enabled:document.getElementById('dpEnabled').checked,tcpListen:document.getElementById('dpTcp').value,udpListen:document.getElementById('dpUdp').value,quic:{enabled:document.getElementById('qEnabled').checked,block:document.getElementById('qBlock').checked,intercept:document.getElementById('qIntercept').checked}}).then(load)}
function saveQUIC(){api('quic','POST',{enabled:document.getElementById('qEnabled').checked,block:document.getElementById('qBlock').checked,intercept:document.getElementById('qIntercept').checked}).then(load)}
function putKey(){api('keys','POST',{scope:document.getElementById('kScope').value,name:document.getElementById('kName').value,value:document.getElementById('kValue').value}).then(load)}
function exportKeys(){api('keys/export','POST',{passphrase:document.getElementById('kPass').value}).then(d=>{show('keys',d);if(d.backup)document.getElementById('kValue').value=d.backup})}
function importKeys(){var b=document.getElementById('kValue').value;api('keys/import','POST',{passphrase:document.getElementById('kPass').value,backup:b}).then(load)}
function loadSpecs(){api('specs').then(d=>show('specs',d))}
function loadExt(){api('extensions').then(d=>show('ext',d))}
load();loadSpecs();
</script></body></html>`

func (m *Manager) ui(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		sendJSON(w, 405, map[string]any{"error": "method not allowed"})
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(200)
	_, _ = w.Write([]byte(protocolUIHTML))
}
