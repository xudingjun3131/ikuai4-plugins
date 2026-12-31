#!/usr/bin/env python3
"""[SCROLL] 给插件页面注入页面级滚动覆盖(幂等)。

背景(真机实测, 2026-12-25):
  iKuai 固件全局 /static/css/plugin.css 里有
    html,body{height:100%!important;max-height:100%!important;margin:0!important;
              padding:0!important;overflow:hidden!important}
  文档高度被锁成视口高且禁用溢出滚动, 滚动原本靠主 SPA 的 #app>.box
  (flex:1 1 0;min-height:0) 子容器承接。插件页面则是独立文档
  (/plugins/<name>/index.html), 页面内没有 .box 子容器, 于是超出视口的
  长内容被整页裁切 —— 打开后无法上下滚动, 内容看不全(tailscale 等 32 个页面)。

修法:
  在每个插件页面的 </head> 前注入一段文档级滚动覆盖, 把高度改回内容自适应
  并放开 overflow。固件那条规则带 !important, 覆盖也必须带 !important;
  插件页的 <style> 在 <link> 之后加载, 同优先级后来居上, 可稳定压过固件。

  已自带滚动覆盖的页面(fakesip 文档级 / openclash,tailcat 全屏容器级)跳过不动。

注意: Python re 不支持 POSIX 字符类 [[:space:]], 一律用 \s。
"""
import os
import re
import sys

BLOCK = """<!-- [SCROLL] iKuai 固件全局 /static/css/plugin.css 对 html,body 下
     height:100%!important;max-height:100%!important;overflow:hidden!important,
     滚动靠主 SPA 的 #app>.box 承接; 插件页是独立文档(/plugins/<name>/index.html),
     页内没有 .box 子容器, 超出视口的长内容会被整页裁切、无法上下滚动。
     此处把文档高度改回内容自适应并放开滚动, 仅作用于本插件页, 不改设备全局。 -->
<style id="plugin-scroll-fix">
html,body{height:auto!important;max-height:none!important;overflow:auto!important;}
</style>
"""

MARK = 'id="plugin-scroll-fix"'

# 文档级: html/body 选择器 + overflow 放开(要求同一条规则里带 !important)
DOC_RE = re.compile(
    r'(^|[,{};\s])(html|body)([,{};\s]|$)[^{]*\{[^}]*'
    r'overflow(-y)?\s*:\s*(auto|scroll|visible)[^}]*\}', re.I | re.S)

# 全屏滚动容器级: #<id> 自身声明 100vh 高度 + overflow-y 放开。
# 页面内部的小滚动区(如 .xxx-devices{max-height:180px;overflow-y:auto})
# 不满足 100vh 特征, 不算页面级修复, 否则会漏修。
BOX_FULL_RE = re.compile(
    r'#[A-Za-z_][A-Za-z0-9_-]*[^{]*\{[^}]*(max-)?height\s*:\s*100vh'
    r'[^}]*overflow-y\s*:\s*(auto|scroll)[^}]*\}', re.I | re.S)


def has_cover(text: str) -> bool:
    for m in DOC_RE.finditer(text):
        if '!important' in m.group(0):
            return True
    return bool(BOX_FULL_RE.search(text))


def inject(text: str) -> str:
    if MARK in text:
        return text
    low = text.lower()
    i = low.rfind('</head>')
    if i != -1:
        return text[:i] + BLOCK + text[i:]
    j = low.find('<body')
    if j != -1:
        return text[:j] + BLOCK + text[j:]
    return text.rstrip('\n') + '\n' + BLOCK


def main() -> int:
    root = sys.argv[1] if len(sys.argv) > 1 else 'plugins'
    changed, skipped, failed = [], [], []
    for dirpath, _dirnames, filenames in os.walk(root):
        if os.path.basename(dirpath) != 'html':
            continue
        for fn in sorted(filenames):
            if not fn.endswith('.html'):
                continue
            path = os.path.join(dirpath, fn)
            with open(path, encoding='utf-8', errors='replace') as f:
                text = f.read()
            if has_cover(text):
                skipped.append(path)
                continue
            new = inject(text)
            if new == text:
                failed.append(path + ' (找不到 </head>/<body> 插入点)')
                continue
            with open(path, 'w', encoding='utf-8') as f:
                f.write(new)
            changed.append(path)
    print('=== [SCROLL] 注入结果 ===')
    print(f'已注入: {len(changed)}')
    for p in changed:
        print('  + ' + p)
    print(f'已自带覆盖(跳过): {len(skipped)}')
    for p in skipped:
        print('  = ' + p)
    if failed:
        print(f'失败: {len(failed)}')
        for p in failed:
            print('  ! ' + p)
        return 1
    return 0


if __name__ == '__main__':
    sys.exit(main())
