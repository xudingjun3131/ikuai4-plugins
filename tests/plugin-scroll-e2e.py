#!/usr/bin/env python3
"""[SCROLL] 真浏览器(Chromium)滚动能力 E2E 验证。

用真机抓下来的固件 /static/css/plugin.css 在本地复现插件页的渲染环境。

判据说明(踩过坑, 勿简化):
  1. 不能用 scrollTop 是否变化来判「用户能不能滚」—— overflow:hidden 的元素
     scrollTop 仍可被 JS 赋值, 会把「用户滚不动」误判成「能滚」。真正的判据是
     用户语义: 该容器的 overflow-y 属于 auto/scroll(允许用户用滚轮/触摸滚动)
     且确有溢出内容(scrollHeight > clientHeight)。
  2. 候选容器只取 documentElement / body / body 的直接子元素。页面内部的小
     滚动区(如 .reqable-devices{max-height:180px;overflow-y:auto})不是页面级
     滚动容器, 拿它当判据会漏判「页面本身滚不动」。

固件 CSS 实测(未修复的插件页, Chromium):
  htmlOv=hidden  htmlH=800px(=视口高)  htmlMaxH=100%  bodyOv=hidden
  → 文档高度被锁成视口高且禁用溢出滚动, 长内容被整页裁切, 滚不动。

用法: python3 tests/plugin-scroll-e2e.py
"""
import http.server
import os
import shutil
import socketserver
import sys
import threading

REPO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
WORK = "/tmp/scrolltest"
PORT = int(os.environ.get("SCROLL_E2E_PORT", "8899"))

TALL = 3000  # 注入的高内容块高度(px), 用来制造溢出

PROBE_JS = """(tall) => {
    const mkTall = () => {
        const d = document.createElement('div');
        d.style.height = tall + 'px';
        d.style.width = '100%';
        return d;
    };
    const desc = (el) => (el.tagName || '?') + '#' + (el.id || '-') + '.' +
        (typeof el.className === 'string' ? el.className : '');
    // 候选: 文档根 / body / body 的直接子元素(页面主容器)
    const cands = [];
    const push = (el) => { if (el && cands.indexOf(el) < 0) cands.push(el); };
    push(document.documentElement);
    push(document.body);
    for (const el of document.body.children) push(el);

    for (const el of cands) {
        const ov = getComputedStyle(el).overflowY;
        if (ov !== 'auto' && ov !== 'scroll') continue;   // 用户不可滚
        const d = mkTall();
        el.appendChild(d);
        const sh = el.scrollHeight, ch = el.clientHeight;
        d.remove();
        if (sh > ch) {
            return {scrollable: true, who: desc(el), ov: ov, sh: sh, ch: ch,
                    htmlOv: getComputedStyle(document.documentElement).overflowY,
                    bodyOv: getComputedStyle(document.body).overflowY};
        }
    }
    return {scrollable: false, who: '', ov: '', sh: 0, ch: 0,
            htmlOv: getComputedStyle(document.documentElement).overflowY,
            bodyOv: getComputedStyle(document.body).overflowY,
            htmlH: getComputedStyle(document.documentElement).height,
            htmlMaxH: getComputedStyle(document.documentElement).maxHeight};
}"""


class Handler(http.server.SimpleHTTPRequestHandler):
    def log_message(self, *a):
        pass


def serve():
    os.chdir(WORK)
    socketserver.TCPServer.allow_reuse_address = True
    httpd = socketserver.TCPServer(("127.0.0.1", PORT), Handler)
    threading.Thread(target=httpd.serve_forever, daemon=True).start()
    return httpd


def stage():
    css = os.path.join(WORK, "static/css/plugin.css")
    if not os.path.isfile(css):
        print(f"缺少固件 CSS: {css}\n请先从真机抓取 /static/css/plugin.css")
        return None
    pages = []
    for name in sorted(os.listdir(os.path.join(REPO, "plugins"))):
        hdir = os.path.join(REPO, "plugins", name, "html")
        if not os.path.isdir(hdir):
            continue
        for fn in sorted(os.listdir(hdir)):
            if not fn.endswith(".html"):
                continue
            dst_dir = os.path.join(WORK, "plugins", name)
            os.makedirs(dst_dir, exist_ok=True)
            shutil.copy2(os.path.join(hdir, fn), os.path.join(dst_dir, fn))
            pages.append((name, fn))
    os.makedirs(os.path.join(WORK, "synth"), exist_ok=True)
    with open(os.path.join(WORK, "synth/before.html"), "w", encoding="utf-8") as f:
        f.write('<!DOCTYPE html><html><head>'
                '<link rel="stylesheet" href="/static/css/plugin.css">'
                '</head><body><div id="tall"></div></body></html>')
    return pages


def probe(page, url):
    page.goto(url, wait_until="domcontentloaded")
    return page.evaluate(PROBE_JS, TALL)


def main():
    pages = stage()
    if pages is None:
        return 2
    try:
        from playwright.sync_api import sync_playwright
    except ImportError:
        print("未安装 playwright, 跳过 E2E")
        return 2

    httpd = serve()
    fails = []
    try:
        with sync_playwright() as pw:
            launch_kw = {"args": ["--no-sandbox", "--disable-dev-shm-usage"]}
            for exe in ("/usr/bin/chromium", "/usr/bin/chromium-browser",
                        "/usr/bin/google-chrome"):
                if os.path.isfile(exe):
                    launch_kw["executable_path"] = exe
                    break
            browser = pw.chromium.launch(**launch_kw)
            ctx = browser.new_context(viewport={"width": 1280, "height": 800})
            page = ctx.new_page()

            r = probe(page, f"http://127.0.0.1:{PORT}/synth/before.html")
            if r["scrollable"]:
                fails.append(f"对照组未复现缺陷: {r['who']} 竟然可滚")
            print(f"[对照] 未修复页 可滚={r['scrollable']} "
                  f"htmlOv={r['htmlOv']} htmlH={r.get('htmlH')} htmlMaxH={r.get('htmlMaxH')} "
                  f"bodyOv={r['bodyOv']}   (期望 可滚=False)")

            for name, fn in pages:
                r = probe(page, f"http://127.0.0.1:{PORT}/plugins/{name}/{fn}")
                if not r["scrollable"]:
                    fails.append(f"{name}/{fn}: 无用户可滚容器 htmlOv={r['htmlOv']} "
                                 f"bodyOv={r['bodyOv']} htmlH={r.get('htmlH')}")
                    print(f"FAIL  {name}/{fn} htmlOv={r['htmlOv']} bodyOv={r['bodyOv']} "
                          f"htmlH={r.get('htmlH')} htmlMaxH={r.get('htmlMaxH')}")
                else:
                    print(f"PASS  {name}/{fn} 可滚容器={r['who']} ov={r['ov']} "
                          f"内容={r['sh']}>视口={r['ch']}")
            browser.close()
    finally:
        httpd.shutdown()

    print()
    print("-------------------------------------")
    if fails:
        print(f"E2E 失败 {len(fails)} 项:")
        for f in fails:
            print("  - " + f)
        return 1
    print(f"E2E 全部通过({len(pages)} 个插件页 + 1 个对照组)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
