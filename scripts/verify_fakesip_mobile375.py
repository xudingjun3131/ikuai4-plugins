#!/usr/bin/env python3
"""fakesip v1.0.2（0756 出包后改的页面）在真 375px 手机视口下的补验。
同步 CDP 求值，避免 awaitPromise 挂起。"""
import os, json, time, subprocess, threading, tempfile, urllib.request, shutil
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import websocket

SITE = '/root/.hermes/cache/scratch/pgmobile_site2'
PORT = 19563
DBG = 19663
CFG = {"enabled": True, "interfaces": ["all"], "direction": "both", "ipv4": True,
       "ipv6": True, "ttl": 3, "repeat": 2, "max_packets": 5, "sip_uri": "",
       "payload_file": "", "log_level": "info"}
ST = {"running": True, "version": "1.0.2", "enabled": True, "interfaces": ["all"],
      "direction": "both", "ipv4": True, "ipv6": True, "ttl": 3, "repeat": 2,
      "max_packets": 5, "packets_seen": 10, "udp_packets": 8, "injected": 4,
      "flows": 2, "errors": 0}
STATE = {'autostart': 0}


class H(BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def _s(self, b, ct='text/html; charset=utf-8'):
        self.send_response(200); self.send_header('Content-Type', ct); self.end_headers()
        self.wfile.write(b if isinstance(b, bytes) else b.encode())
    def do_GET(self): self._h()
    def do_POST(self): self._h()
    def do_PUT(self): self._h()
    def _h(self):
        p = self.path.split('?')[0]
        n = int(self.headers.get('Content-Length') or 0)
        body = self.rfile.read(n) if n else b''
        if p == '/Action/call':
            req = json.loads(body or b'{}')
            if req.get('action') == 'show':
                return self._s(json.dumps({"Result": 10000, "Data": {
                    "status": 1, "autostart": STATE['autostart'], "apiPort": 19092,
                    "version": "fakesip 1.0.2", "detail": ST}}), 'application/json')
            if req.get('action') == 'set_auto_start':
                STATE['autostart'] = 1 if str(req.get('param', {}).get('enabled')) in ('1', 'True', 'true') else 0
            return self._s(json.dumps({"Result": 10000, "Data": {}}), 'application/json')
        if p.startswith('/plugin_proxy/fakesip/api/'):
            t = p.replace('/plugin_proxy/fakesip/api/', '')
            d = {'config': CFG, 'ifaces': {"interfaces": ["eth0", "eth1"]},
                 'status': ST, 'health': {"version": "1.0.2"}}.get(t, {"lines": ["fakesip 1.0.2"]})
            return self._s(json.dumps(d), 'application/json')
        fp = SITE + p
        if not os.path.isfile(fp): return self._s(b'not found', 'text/plain')
        return self._s(open(fp, 'rb').read(),
                       'text/css' if fp.endswith('.css') else ('application/javascript' if fp.endswith('.js') else 'text/html; charset=utf-8'))


srv = ThreadingHTTPServer(('127.0.0.1', PORT), H)
threading.Thread(target=srv.serve_forever, daemon=True).start()
prof = tempfile.mkdtemp(prefix='fs375_')
proc = subprocess.Popen(['chromium', '--headless', '--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage',
                         '--remote-debugging-address=127.0.0.1', '--remote-debugging-port=%d' % DBG,
                         '--user-data-dir=' + prof, 'about:blank'],
                        stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
ws = None
for _ in range(60):
    try:
        t = json.loads(urllib.request.urlopen('http://127.0.0.1:%d/json' % DBG, timeout=2).read())
        ws = websocket.create_connection([x['webSocketDebuggerUrl'] for x in t if x.get('type') == 'page'][0], timeout=30)
        break
    except Exception:
        time.sleep(0.3)
seq = [0]
def cmd(m, p=None):
    seq[0] += 1
    i = seq[0]
    ws.send(json.dumps({"id": i, "method": m, "params": p or {}}))
    while True:
        x = json.loads(ws.recv())
        if x.get('id') == i: return x
cmd('Runtime.enable'); cmd('Page.enable')
cmd('Emulation.setDeviceMetricsOverride', {"width": 375, "height": 812, "deviceScaleFactor": 2, "mobile": True})
cmd('Emulation.setTouchEmulationEnabled', {"enabled": True, "maxTouchPoints": 5})
cmd('Page.navigate', {"url": 'http://127.0.0.1:%d/plugins/fakesip/index.html' % PORT})
time.sleep(1.5)
ws.settimeout(60)

M1 = r'''JSON.stringify((function(){
 var w=innerWidth,out={vw:w};
 var act=document.querySelector('.fs-actions'),cb=document.querySelector('.fs-actions label.el-checkbox input');
 var lab=document.querySelector('.fs-actions label.el-checkbox');
 out.meta=document.querySelector('meta[name=viewport]')?'1':'0';
 out.css=document.querySelector('link[href*="ikuai4-mobile.css"]')?'1':'0';
 out.bodyPad=getComputedStyle(document.body).paddingLeft;
 out.actionsWrap=act?getComputedStyle(act).flexWrap:'-';
 var r=cb?cb.getBoundingClientRect():null;
 out.cbVisible=r?(r.width>0&&r.right<=w+2&&r.left>=-2?1:0):0;
 out.cbRight=r?Math.round(r.right):'-';
 out.cbText=lab?lab.textContent.trim():'-';
 var ov=0,els=document.body.querySelectorAll('*');
 for(var i=0;i<els.length;i++){var q=els[i].getBoundingClientRect();if(q.width>0&&q.right>w+2)ov++;}
 out.overflow=ov;
 return out;
})())'''

TOGGLE = r'''(function(){
 var tabs=document.querySelectorAll('.fs-tab');
 for(var i=0;i<tabs.length;i++)if(tabs[i].textContent.trim()==='运行状态')tabs[i].click();
 var cb=document.querySelector('.fs-actions label.el-checkbox input');
 if(cb){cb.checked=!cb.checked;cb.dispatchEvent(new Event('change',{bubbles:true}));}
 return 'toggled';
})()'''

M2 = r'''JSON.stringify((function(){
 var w=innerWidth,ov=0,els=document.body.querySelectorAll('*');
 for(var i=0;i<els.length;i++){var q=els[i].getBoundingClientRect();if(q.width>0&&q.right>w+2)ov++;}
 var tbl=document.querySelector('.fs-table'),tr=tbl?tbl.getBoundingClientRect():null;
 return {afterOverflow:ov,tableRight:tr?Math.round(tr.right):'-',
         autostartAfter:document.querySelector('#fs-app').__vue__.autostart,
         tableHasAutoRow:tbl?tbl.textContent.indexOf('开机自启')>=0:false,
         sw:document.documentElement.scrollWidth};
})())'''

def ev(expr):
    r = cmd('Runtime.evaluate', {"expression": expr, "returnByValue": True})
    if 'exceptionDetails' in r.get('result', {}):
        print('EVAL EXC', json.dumps(r['result']['exceptionDetails'].get('exception',{}).get('description', r['result']['exceptionDetails']))[:500], flush=True)
    return r.get('result', {}).get('result', {}).get('value')

print('=== fakesip v1.0.2 · 375px 真机视口补验 ===')
d1 = json.loads(ev(M1) or '{}')
ev(TOGGLE)
time.sleep(1.2)
d2 = json.loads(ev(M2) or '{}')
for k, v in d1.items(): print('%-14s %s' % (k, v))
print('--- 切换 + 切到运行状态 tab 后 ---')
for k, v in d2.items(): print('%-14s %s' % (k, v))
ok = (d1.get('vw') == 375 and d1.get('meta') == '1' and d1.get('css') == '1'
      and d1.get('actionsWrap') == 'wrap' and d1.get('cbVisible') == 1
      and d1.get('overflow') == 0 and d2.get('afterOverflow') == 0
      and d2.get('tableHasAutoRow') is True and d2.get('autostartAfter') == 1
      and d2.get('sw') <= 377)
print('ALL PASS =', ok)
ws.close(); proc.terminate(); shutil.rmtree(prof, ignore_errors=True); srv.shutdown()
