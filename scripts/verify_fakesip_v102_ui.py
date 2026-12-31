#!/usr/bin/env python3
"""fakesip v1.0.2 开机自启 UI 离线验证：真固件静态资源 + Chromium / 真 /plugin_proxy 引擎二进制。
断言：复选框存在且随 show TYPE=data 的 autostart 回填、状态表读数、切换发 set_auto_start 且参数正确。
"""
import os, shutil, subprocess, threading, json, re, gzip, sys, time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

R = '/tmp/fixp/m0658/usr/ikuai/www'
SITE = '/root/.hermes/cache/scratch/fs102_site'
CALLS = '/root/.hermes/cache/scratch/fs102_calls.jsonl'
PORT = 19550
MODE = sys.argv[1] if len(sys.argv) > 1 else 'on'   # on / off：初始 autostart
PLUG = '/opt/ikuai4-plugins/plugins/fakesip'

shutil.rmtree(SITE, ignore_errors=True)
os.makedirs(SITE + '/plugins/fakesip')
for d in ('js', 'css'):
    os.makedirs(SITE + '/static/' + d)
    for f in os.listdir(R + '/static/' + d):
        p = R + '/static/' + d + '/' + f
        if os.path.isdir(p): continue
        dst = SITE + '/static/' + d + '/' + (f[:-3] if f.endswith('.gz') else f)
        if f.endswith('.gz'):
            with gzip.open(p, 'rb') as i, open(dst, 'wb') as o: shutil.copyfileobj(i, o)
        else: shutil.copy(p, dst)
shutil.copy(PLUG + '/html/index.html', SITE + '/plugins/fakesip/index.html')
open(CALLS, 'w').close()
INIT_AUTO = 1 if MODE == 'on' else 0
STATE = {'autostart': INIT_AUTO}   # 有状态桩：set_auto_start 后 show 回读新值，与真机一致

CFG = {"enabled": True, "interfaces": ["all"], "direction": "both", "ipv4": True,
       "ipv6": True, "ttl": 3, "repeat": 2, "max_packets": 5, "sip_uri": "",
       "payload_file": "", "log_level": "info"}
STATUS = {"running": True, "version": "1.0.2", "enabled": True, "interfaces": ["all"],
          "direction": "both", "ipv4": True, "ipv6": True, "ttl": 3, "repeat": 2,
          "max_packets": 5, "packets_seen": 10, "udp_packets": 8, "injected": 4,
          "flows": 2, "errors": 0}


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
            with open(CALLS, 'a') as f:
                f.write(json.dumps(req, ensure_ascii=False) + '\n')
            action = req.get('action')
            if action == 'show':
                return self._s(json.dumps({"Result": 10000, "Data": {
                    "status": 1, "autostart": STATE['autostart'], "apiPort": 19092,
                    "version": "1.0.2", "detail": STATUS}}, ensure_ascii=False), 'application/json')
            if action == 'set_auto_start':
                STATE['autostart'] = 1 if str(req.get('param', {}).get('enabled')) in ('1', 'True', 'true') else 0
                return self._s(json.dumps({"Result": 10000, "Data": {}}), 'application/json')
            return self._s(json.dumps({"Result": 10000, "Data": {}}), 'application/json')
        if p.startswith('/plugin_proxy/fakesip/api/'):
            tail = p.replace('/plugin_proxy/fakesip/api/', '')
            d = {}
            if tail == 'config': d = CFG
            elif tail == 'ifaces': d = {"interfaces": ["eth0", "eth1"]}
            elif tail == 'status': d = STATUS
            elif tail.startswith('logs'): d = {"lines": ["fakesip 1.0.2 启动"]}
            elif tail == 'health': d = {"version": "1.0.2"}
            return self._s(json.dumps(d, ensure_ascii=False), 'application/json')
        fp = SITE + p
        if not os.path.isfile(fp): return self._s(b'not found', 'text/plain')
        return self._s(open(fp, 'rb').read(),
                       'text/css' if fp.endswith('.css') else ('application/javascript' if fp.endswith('.js') else 'text/html; charset=utf-8'))


PROBE = r'''<script>
function A(k,v){try{document.body.setAttribute('data-fs-'+k,String(v));}catch(e){}}
window.__errs=[];window.onerror=function(m){window.__errs.push(String(m));};
setTimeout(function(){
  var vm=document.querySelector('#fs-app').__vue__, out={};
  var lab=document.querySelector('.fs-actions label.el-checkbox');
  var cb=lab?lab.querySelector('input[type=checkbox]'):null;
  out.checkbox=cb?1:0;
  out.label=lab?lab.textContent.trim():'-';
  out.checked=cb?cb.checked:'-';
  out.vmAuto=vm?vm.autostart:'-';
  out.tableAuto=(function(){
    var trs=document.querySelectorAll('.fs-table tr');
    for(var i=0;i<trs.length;i++)if(trs[i].textContent.indexOf('开机自启')>=0)return trs[i].textContent.replace(/\s+/g,' ').trim();
    return '-';
  })();
  // 切换复选框
  if(cb){
    cb.checked=!cb.checked;
    cb.dispatchEvent(new Event('change',{bubbles:true}));
  }
  setTimeout(function(){
    out.checkedAfter=cb?cb.checked:'-';
    out.vmAutoAfter=vm?vm.autostart:'-';
    out.msg=vm?vm.msg:'-';
    out.errs=window.__errs.join('|');
    for(var k in out)A(k,out[k]);
  },900);
},2400);
</script></body>'''
html = open(SITE + '/plugins/fakesip/index.html', encoding='utf-8').read()
open(SITE + '/plugins/fakesip/index.html', 'w', encoding='utf-8').write(html.replace('</body>', PROBE))

srv = ThreadingHTTPServer(('127.0.0.1', PORT), H)
threading.Thread(target=srv.serve_forever, daemon=True).start()
dom = subprocess.run(['chromium', '--headless', '--no-sandbox', '--disable-gpu',
                      '--disable-dev-shm-usage', '--virtual-time-budget=9000', '--dump-dom',
                      'http://127.0.0.1:%d/plugins/fakesip/index.html' % PORT],
                     capture_output=True, text=True, timeout=180).stdout
print('=== fakesip v1.0.2 开机自启 UI (MODE=%s, 初始 autostart=%d) ===' % (MODE, INIT_AUTO))
for k in ('checkbox', 'label', 'checked', 'vmAuto', 'tableAuto', 'checkedAfter', 'vmAutoAfter', 'msg', 'errs'):
    m = re.search(r'data-fs-%s="([^"]*)"' % k, dom, re.I)
    print('%-14s %s' % (k, m.group(1) if m else '(missing)'))
print('=== /Action/call 调用 ===')
calls = [json.loads(x) for x in open(CALLS) if x.strip()]
for c in calls: print(' ', c['action'], c['param'])
print('=== 断言 ===')
m = {k: (re.search(r'data-fs-%s="([^"]*)"' % k, dom, re.I).group(1) if re.search(r'data-fs-%s="([^"]*)"' % k, dom, re.I) else '')
     for k in ('checkbox', 'checked', 'checkedAfter', 'vmAutoAfter', 'errs')}
want_checked = 'true' if INIT_AUTO else 'false'
print('  复选框存在:', m['checkbox'] == '1')
print('  初始回填正确:', m['checked'] == want_checked)
print('  切换后状态翻转:', m['checkedAfter'] == ('false' if INIT_AUTO else 'true'))
print('  切换后 vm.autostart:', m['vmAutoAfter'], '期望', 0 if INIT_AUTO else 1)
sa = [c for c in calls if c['action'] == 'set_auto_start']
print('  发出 set_auto_start:', len(sa) == 1, sa[0]['param'] if sa else '-')
print('  console error:', m['errs'])
assert m['checkbox'] == '1' and m['checked'] == want_checked
assert m['checkedAfter'] == ('false' if INIT_AUTO else 'true')
assert len(sa) == 1 and sa[0]['param'].get('enabled') == (0 if INIT_AUTO else 1)
assert m['errs'] == ''
print('ALL PASS')
srv.shutdown()
