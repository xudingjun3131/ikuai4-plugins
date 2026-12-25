#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
行为级 E2E: 用真机固件样式复现插件页渲染, 验证滚动修复
  A) 修复前(963b23c 原版 html) + 真机 plugin.css  -> 不可滚 (对照组)
  B) 修复后(当前工作区 html)   + 真机 plugin.css  -> 可滚
  C) 宿主页 02.pgstore          + 真机 plugin.css + v5 补丁 -> 布局不受影响
判据: 用户可用滚轮/触摸滚动 = 存在 overflow-y ∈ {auto,scroll} 的容器且确实溢出
"""
import hashlib
import os
import re
import shutil
import subprocess
import sys
import time
import urllib.request

from playwright.sync_api import sync_playwright

REPO = "/opt/ikuai4/ikuai4-plugins"
SRV = "/opt/ikuai4/tmpwork/e2e"
IP = "10.10.10.1"
PORT = 8913

PROBE = """() => {
  const d=document.createElement('div'); d.style.height='4000px'; d.id='__tall';
  document.body.appendChild(d);
  const desc=el=>(el.tagName||'?')+(el.id?'#'+el.id:'')+
     (typeof el.className==='string'&&el.className?'.'+el.className.trim().split(/\\s+/).join('.'):'');
  const cands=[]; const push=el=>{if(el&&cands.indexOf(el)<0)cands.push(el)};
  push(document.documentElement); push(document.body);
  for(const el of document.body.children) push(el);
  let ok=null,list=[];
  for(const el of cands){
    const cs=getComputedStyle(el); const ov=cs.overflowY;
    const info={who:desc(el),ovY:ov,sh:el.scrollHeight,ch:el.clientHeight};
    list.push(info);
    if(!ok&&(ov==='auto'||ov==='scroll')&&el.scrollHeight>el.clientHeight) ok=info;
  }
  d.remove();
  const cs=getComputedStyle(document.documentElement);
  return {scrollable:!!ok, ok:ok, list:list,
          htmlOv:cs.overflowY, htmlH:cs.height, htmlMaxH:cs.maxHeight,
          appH: (document.getElementById('app')?getComputedStyle(document.getElementById('app')).height:'-'),
          appOv: (document.getElementById('app')?getComputedStyle(document.getElementById('app')).overflowY:'-'),
          hasBox: !!document.querySelector('.box'),
          hasMgmt: !!document.querySelector('.plugin_mgmt')};
}"""

FAIL = 0


def ok(cond, msg):
    global FAIL
    if not cond:
        FAIL += 1
    print(("  PASS | " if cond else "  FAIL | ") + msg)


def sh(*a):
    return subprocess.run(list(a), stdout=subprocess.PIPE, stderr=subprocess.STDOUT).stdout.decode()


def fetch(url, dest):
    import ssl
    ctx = ssl.create_default_context()
    ctx.check_hostname = False
    ctx.verify_mode = ssl.CERT_NONE
    req = urllib.request.Request(url, headers={"User-Agent": "curl/8"})
    with urllib.request.urlopen(req, timeout=60, context=ctx) as r:
        data = r.read()
    os.makedirs(os.path.dirname(dest), exist_ok=True)
    with open(dest, "wb") as f:
        f.write(data)
    return len(data)


def fetch_authed(url, dest):
    """带登录态取固件静态资源 (iKuai 静态资源需 session, 否则 404)"""
    import hashlib as _h
    import requests
    import urllib3
    urllib3.disable_warnings()

    def md5(s):
        return _h.md5(s.encode()).hexdigest()

    s = requests.Session()
    s.trust_env = False
    s.verify = False
    s.post("https://%s/Action/login" % IP,
           json={"username": "exporter", "passwd": md5("Xudingjun3131"),
                 "pass": md5("salt_11Xudingjun3131")}, timeout=20)
    r = s.get(url, timeout=60)
    if r.status_code != 200:
        raise RuntimeError("%s -> http %s" % (url, r.status_code))
    os.makedirs(os.path.dirname(dest), exist_ok=True)
    with open(dest, "wb") as f:
        f.write(r.content)
    return len(r.content)


def setup():
    shutil.rmtree(SRV, ignore_errors=True)
    os.makedirs(SRV + "/static/css", exist_ok=True)
    os.makedirs(SRV + "/static/js", exist_ok=True)
    # 真机 plugin.css
    n = fetch_authed("https://%s/static/css/plugin.css" % IP, SRV + "/static/css/plugin.css")
    print("  真机 plugin.css: %d bytes" % n)
    for js in ["vue.js", "plugin.js", "element.js"]:
        try:
            fetch_authed("https://%s/static/js/%s" % (IP, js), SRV + "/static/js/" + js)
        except Exception as e:
            print("  (跳过 %s: %s)" % (js, str(e)[:50]))
    for css in ["element.css"]:
        try:
            fetch_authed("https://%s/static/css/%s" % (IP, css), SRV + "/static/css/" + css)
        except Exception as e:
            print("  (跳过 %s: %s)" % (css, str(e)[:50]))

    # 插件页: 修复前(git 963b23c) / 修复后(工作区) —— 必须分目录, 否则互相覆盖
    d_old = os.path.join(SRV, "plugins", "tailscale_old")
    d_new = os.path.join(SRV, "plugins", "tailscale")
    for d in (d_old, d_new):
        os.makedirs(d, exist_ok=True)
    blob = subprocess.run(["git", "-C", REPO, "show",
                           "963b23c:plugins/tailscale/html/index.html"],
                          stdout=subprocess.PIPE).stdout
    open(os.path.join(d_old, "index.html"), "wb").write(blob)
    shutil.copyfile(os.path.join(REPO, "plugins/tailscale/html/index.html"),
                    os.path.join(d_new, "index.html"))
    # 宿主页 02.pgstore
    d = os.path.join(SRV, "plugins", "02.pgstore")
    os.makedirs(d, exist_ok=True)
    shutil.copyfile("/opt/ikuai4/tmpwork/pgstore.html", os.path.join(d, "index.html"))

    # C) 选择器构造页
    head = '<!doctype html><html><head><link rel="stylesheet" href="/static/css/plugin.css"></head><body>'
    open(SRV + "/sel_host.html", "w", encoding="utf-8").write(
        head + '<div id="app"><div class="box plugin_frame"><div class="plugin_mgmt">M</div></div></div></body></html>')
    open(SRV + "/sel_plugin.html", "w", encoding="utf-8").write(
        head + '<div id="app"><div class="myform">P</div></div></body></html>')
    print("  测试页面就绪")


def serve():
    p = subprocess.Popen([sys.executable, "-m", "http.server", str(PORT), "--bind", "127.0.0.1"],
                         cwd=SRV, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    for _ in range(40):
        time.sleep(0.25)
        try:
            urllib.request.urlopen("http://127.0.0.1:%d/plugins/tailscale/index.html" % PORT, timeout=3).read()
            return p
        except Exception:
            pass
    p.kill()
    raise RuntimeError("http server 启动失败")


def main():
    print("=== 准备测试环境 ===")
    setup()
    srv = serve()
    try:
        with sync_playwright() as pw:
            kw = {"args": ["--no-sandbox", "--disable-dev-shm-usage"]}
            if os.path.isfile("/usr/bin/chromium"):
                kw["executable_path"] = "/usr/bin/chromium"
            b = pw.chromium.launch(**kw)
            ctx = b.new_context(viewport={"width": 1440, "height": 900})
            p = ctx.new_page()

            print()
            print("=== A) 对照组: 修复前 html + 真机 plugin.css (期望不可滚) ===")
            p.goto("http://127.0.0.1:%d/plugins/tailscale_old/index.html" % PORT, wait_until="load", timeout=20000)
            p.wait_for_timeout(800)
            r = p.evaluate(PROBE)
            print("   html(ovY=%s h=%s maxH=%s) #app(ovY=%s h=%s) hasBox=%s"
                  % (r["htmlOv"], r["htmlH"], r["htmlMaxH"], r["appOv"], r["appH"], r["hasBox"]))
            ok(r["scrollable"] is False, "修复前不可滚 (复现了用户报障)")

            print()
            print("=== B) 修复后 html + 真机 plugin.css (期望可滚) ===")
            p.goto("http://127.0.0.1:%d/plugins/tailscale/index.html" % PORT, wait_until="load", timeout=20000)
            p.wait_for_timeout(800)
            r = p.evaluate(PROBE)
            print("   html(ovY=%s h=%s maxH=%s) #app(ovY=%s h=%s)"
                  % (r["htmlOv"], r["htmlH"], r["htmlMaxH"], r["appOv"], r["appH"]))
            ok(r["scrollable"] is True, "修复后可滚")
            if r["ok"]:
                print("   -> 可滚容器: %s (sh=%s > ch=%s)" % (r["ok"]["who"], r["ok"]["sh"], r["ok"]["ch"]))

            print()
            print("=== C) 宿主页排除选择器 (构造性单元测试) ===")
            # 先把 v5 固件补丁注入本地 plugin.css (模拟 install.sh 自愈后的设备状态);
            # 补丁原文直接取自 plugin_scroll_fix.sh 的 heredoc, 避免测试与实现漂移
            sh_src = open(os.path.join(REPO, "plugins/tailscale/script/plugin_scroll_fix.sh"),
                          encoding="utf-8").read()
            m = re.search(r"cat >> \"\$css\" <<'EOF'\n(.*?)\nEOF", sh_src, re.S)
            assert m, "未能从 plugin_scroll_fix.sh 提取 heredoc 补丁"
            cssf = SRV + "/static/css/plugin.css"
            body = open(cssf, encoding="utf-8").read()
            if "scroll-fix-v5" not in body:
                body += "\n" + m.group(1) + "\n"
                open(cssf, "w", encoding="utf-8").write(body)
                print("   已注入 v5 固件补丁 (%d bytes)" % len(m.group(1)))
            # 02.pgstore 需宿主 SPA 环境才会渲染, 无法在本地静态服务里挂载;
            # 改为对 :has() 排除逻辑做构造性验证: 有 .box/.plugin_mgmt 的页面不被波及,
            # 没有的(插件功能页)被放开。真机 02.pgstore 的 DOM 实测含 .box 与 .plugin_mgmt。
            probe_sel = """() => {
              const h=document.documentElement, b=document.body;
              const cs=getComputedStyle(h), cb=getComputedStyle(b);
              return {htmlOv:cs.overflowY, bodyOv:cb.overflowY,
                      hasBox: !!document.querySelector('.box'),
                      hasMgmt: !!document.querySelector('.plugin_mgmt')};
            }"""
            # C1: 模拟宿主页(有 .box 与 .plugin_mgmt)
            p.goto("http://127.0.0.1:%d/sel_host.html" % PORT, wait_until="load", timeout=15000)
            p.wait_for_timeout(300)
            rh = p.evaluate(probe_sel)
            print("   宿主页模拟: html(ovY=%s) body(ovY=%s) hasBox=%s hasMgmt=%s"
                  % (rh["htmlOv"], rh["bodyOv"], rh["hasBox"], rh["hasMgmt"]))
            ok(rh["htmlOv"] == "hidden" and rh["bodyOv"] == "hidden",
               "含 .box/.plugin_mgmt 的宿主页未被插件页补丁波及 (仍 hidden)")
            # C2: 模拟插件功能页(无 .box / 无 .plugin_mgmt)
            p.goto("http://127.0.0.1:%d/sel_plugin.html" % PORT, wait_until="load", timeout=15000)
            p.wait_for_timeout(300)
            rp = p.evaluate(probe_sel)
            print("   插件页模拟: html(ovY=%s) body(ovY=%s) hasBox=%s hasMgmt=%s"
                  % (rp["htmlOv"], rp["bodyOv"], rp["hasBox"], rp["hasMgmt"]))
            ok(rp["htmlOv"] == "auto" and rp["bodyOv"] == "auto",
               "无 .box/.plugin_mgmt 的插件页被放开了纵向滚动")

            b.close()
    finally:
        srv.kill()
    print()
    print("=" * 60)
    print("失败项: %d" % FAIL)
    return 1 if FAIL else 0


if __name__ == "__main__":
    sys.exit(main())
