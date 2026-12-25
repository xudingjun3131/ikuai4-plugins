#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
为插件页 index.html 注入纵向滚动修复 (幂等)。

根因 (真机实测 2026-12-25):
  iKuai 固件共享样式 /static/css/plugin.css 内含
      html,body{height:100%!important;max-height:100%!important;overflow:hidden!important}
      #app{height:100%!important;overflow:hidden!important;display:flex!important;...}
  该规则是为"插件管理页"(02.pgstore, 宿主结构 #app > .box, 由 .box 内部 overflow-y:auto 承接滚动) 设计的,
  但插件功能页是独立文档 (/plugins/<name>/index.html, 被 02.pgstore 用 iframe 嵌入),
  同样加载 plugin.css, 且页面里没有 .box 来承接滚动 ->
  文档高度被锁死为视口高, 内容超出被整页裁切, 用户滚轮/触摸都滚不动。

修复:
  把 html/body/#app 改回"高度自适应 + 允许纵向滚动", 让插件页自己成为滚动容器。
  只作用于插件页自己的文档, 不触碰设备全局其它页面。
  (固件侧同一修复另由 plugins/<name>/script/plugin_scroll_fix.sh 幂等追加到
   /usr/ikuai/www/static/css/plugin.css, 用 html:not(:has(.box)) 精准排除宿主页)

注意:
  - 本脚本只处理 plugins/<name>/html/index.html, 不动 fakesip/openclash/tailcat
    (这三个自带容器级滚动, 见 tests/plugin-scroll-selftest.sh 的豁免名单)
  - 幂等: 已含 id="plugin-scroll-fix" 的文件跳过
"""
import os
import re
import sys

REPO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
PLUGINS_DIR = os.path.join(REPO, "plugins")

MARKER = 'id="plugin-scroll-fix"'

BLOCK = """<!-- [SCROLL-FIX] iKuai 固件共享样式 /static/css/plugin.css 里
     html,body{height:100%!important;max-height:100%!important;overflow:hidden!important}
     与 #app{height:100%!important;overflow:hidden!important} 是为"插件管理页"(02.pgstore,
     宿主结构 #app > .box, 由 .box 内部 overflow-y:auto 承接滚动)设计的; 但插件功能页是独立文档
     (/plugins/<name>/index.html, 被 02.pgstore 以 iframe 嵌入), 同样加载 plugin.css, 页面里却
     没有 .box 承接滚动 -> 文档高度锁死为视口高, 内容超出被整页裁切且滚不动(屏幕缩放后更明显)。
     这里把文档与 #app 改回"高度自适应 + 允许纵向滚动", 仅作用于本插件页自己的文档。 -->
<style id="plugin-scroll-fix">
html,body{height:auto!important;max-height:none!important;overflow-y:auto!important;overflow-x:hidden!important;}
body>#app{height:auto!important;min-height:0!important;overflow:visible!important;}
</style>
"""

# 自带容器级滚动, 无需注入
EXEMPT = {"fakesip", "openclash", "tailcat"}


def already(text):
    return MARKER in text


def inject(text):
    if already(text):
        return text, False
    if "</head>" not in text:
        # 没有 head, 退到 <body ...> 之后
        m = re.search(r"<body[^>]*>", text, re.I)
        if not m:
            return text, False
        return text[:m.end()] + "\n" + BLOCK + text[m.end():], True
    return text.replace("</head>", BLOCK + "</head>", 1), True


def main():
    apply = "--apply" in sys.argv
    names = [a for a in sys.argv[1:] if not a.startswith("-")]
    if not names:
        names = sorted(d for d in os.listdir(PLUGINS_DIR)
                       if os.path.isdir(os.path.join(PLUGINS_DIR, d)))
    changed, skipped, exempt = [], [], []
    for name in names:
        p = os.path.join(PLUGINS_DIR, name, "html", "index.html")
        if not os.path.isfile(p):
            skipped.append((name, "无 html/index.html"))
            continue
        if name in EXEMPT:
            exempt.append(name)
            continue
        with open(p, "r", encoding="utf-8") as f:
            src = f.read()
        out, did = inject(src)
        if did:
            if apply:
                with open(p, "w", encoding="utf-8") as f:
                    f.write(out)
            changed.append(name)
        else:
            skipped.append((name, "已注入" if already(src) else "无 </head> 且无 <body>"))
    print("注入目标 %d 个, 变更 %d 个" % (len(names), len(changed)))
    for n in changed:
        print("   + %s" % n)
    if exempt:
        print("豁免(自带容器级滚动): %s" % ", ".join(exempt))
    if skipped:
        for n, why in skipped:
            print("   - %s (%s)" % (n, why))
    if not apply:
        print("\n(仅预演, 加 --apply 实际写入)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
