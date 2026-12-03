#!/usr/bin/env python3
"""openclash v1.0.13 插件页真 Chrome 渲染验证。

桩: 固件真实静态件(vue.js/element.js/plugin.js/css, gzip_static 解压直出)
+ mock /Action/call(show 返运行态) 与 /plugin_proxy/openclash/api/*(最小 JSON)。
断言(渲染后 DOM, 非静态 grep):
  1. Vue 挂载成功(无 {{ }} 残留)
  2. 「打开控制面板（新窗口）」可见且 target=_blank rel=noopener
  3. 不存在「当前窗口跳转」入口
  4. 流量引导卡只列可用方法(4 条), 无端口分流/nftables 长废话
  5. 权限说明与 CDN 更新文案在
用法: python3 scripts/verify_openclash_metacubexd_ui.py [固件www根] [chrome路径]
"""
import gzip
import json
import subprocess
import sys
import tempfile
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

REPO = Path(__file__).resolve().parents[1]
PAGE = REPO / "plugins/openclash/html/index.html"
WWW = Path(sys.argv[1]) if len(sys.argv) > 1 else Path(
    "/Users/xudingjun/ai/ikuai4/ikuai4-enterprise/.work/202612031402/proxy-perms/new-tree/usr/ikuai/www")
CHROME = sys.argv[2] if len(sys.argv) > 2 else "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"

SHOW = {"status": 1, "autostart": 1, "configReady": 1, "apiPort": 19091, "corePort": 9090,
        "version": "1.0.13", "coreVersion": "1.19.34", "apiUp": 1, "coreRunning": 1,
        "subscriptions": 1, "dashboard": "/plugin_proxy/openclash/ui/"}
APIS = {
    "/api/status": {"health": {"version": "1.0.13", "core_running": True, "core_version": "1.19.34"},
                    "config": {"mode": "rule", "proxies": 3, "proxy_groups": 2, "rules": 5, "mixed_port": 7890},
                    "subscriptions": 1, "settings": {}},
    "/api/dashboard": {"ok": True, "version": "1.277.1", "source": "embedded", "embedded_version": "1.277.1",
                       "latest": "v1.278.1", "available": True, "channel": "cdn"},
    "/api/rules/custom": {"ok": True, "text": "MATCH,DIRECT", "count": 1},
    "/api/transparent": {"ok": True, "ext_deployed": 3, "libdir_ready": True},
    "/api/config": {"mode": "rule", "mixed-port": 7890},
    "/api/subscriptions": {"items": [], "total": 0},
    "/api/settings": {},
    "/api/proxies": {"proxies": {}},
    "/api/connections": {"connections": []},
    "/api/rules": {"rules": []},
}


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass

    def _send(self, body, ctype="text/html; charset=utf-8"):
        if isinstance(body, str):
            body = body.encode()
        self.send_response(200)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        p = self.path.split("?")[0]
        if p in ("/plugins/openclash/index.html", "/plugins/openclash/"):
            return self._send(PAGE.read_bytes())
        for rel in ("static/js/vue.js", "static/js/plugin.js", "static/js/element.js",
                    "static/css/plugin.css", "static/css/element.css"):
            if p == "/" + rel:
                f = WWW / rel
                if not f.exists() and (WWW / (rel + ".gz")).exists():
                    return self._send(gzip.decompress((WWW / (rel + ".gz")).read_bytes()),
                                      "application/javascript" if rel.endswith(".js") else "text/css")
                if f.exists():
                    return self._send(f.read_bytes(),
                                      "application/javascript" if rel.endswith(".js") else "text/css")
        if p == "/plugin_proxy/openclash/api/config/raw":
            return self._send("mode: rule\nmixed-port: 7890\n", "text/plain")
        if p == "/plugin_proxy/openclash/api/logs":
            return self._send("log line\n", "text/plain")
        for k, v in APIS.items():
            if p == "/plugin_proxy/openclash" + k:
                return self._send(json.dumps(v), "application/json")
        if p.startswith("/plugin_proxy/openclash/api/"):
            return self._send("{}", "application/json")
        self.send_error(404)

    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        self.rfile.read(n)
        if self.path == "/Action/call":
            return self._send(json.dumps({"code": 0, "results": json.dumps(SHOW)}), "application/json")
        return self._send("{}", "application/json")


def main():
    srv = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    port = srv.server_address[1]
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    with tempfile.TemporaryDirectory() as td:
        out = Path(td) / "dom.html"
        cmd = [CHROME, "--headless=new", "--disable-gpu", "--no-sandbox",
               "--virtual-time-budget=9000", "--window-size=1400,900",
               "--dump-dom", f"http://127.0.0.1:{port}/plugins/openclash/index.html"]
        r = subprocess.run(cmd, capture_output=True, text=True, timeout=90)
        out.write_text(r.stdout)
        dom = r.stdout  # 在临时目录存活期内取结果; 出 with 后目录即删
        print(f"chrome rc={r.returncode} dom_bytes={len(dom)} stderr={r.stderr.strip()[:200]}")
    srv.shutdown()
    checks = [
        ("Vue 已挂载(无模板残留)", "{{" not in dom),
        ("新窗口按钮已渲染", "打开控制面板（新窗口）" in dom),
        ("按钮 target=_blank + noopener", 'target="_blank" rel="noopener noreferrer"' in dom),
        ("无当前窗口跳转入口", "当前窗口跳转" not in dom),
        ("流量引导卡标题", "可用的流量引导方式" in dom),
        ("显式代理方法", "显式代理：客户端代理设置为 iKuai LAN IP:7890" in dom),
        ("透明代理方法", "iptables 透明代理" in dom),
        ("TUN 方法", "tun.enable、auto-route、dns-hijack" in dom),
        ("无端口分流废话", "端口分流" not in dom and "stream_ipport" not in dom),
        ("权限说明", "已登录且具备 OpenClash 权限" in dom),
        ("CDN 更新文案", "软件源 CDN" in dom),
        ("运行状态数据已填", "1.19.34" in dom and "内核运行中" in dom),
    ]
    bad = 0
    for name, ok in checks:
        print(("PASS" if ok else "FAIL"), name)
        bad += 0 if ok else 1
    print(f"== {len(checks)-bad} PASS / {bad} FAIL ==")
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
