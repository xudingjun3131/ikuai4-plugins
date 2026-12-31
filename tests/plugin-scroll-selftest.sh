#!/bin/sh
# [SCROLL] 插件页面滚动能力回归测试
#
# 背景(真机实测, 2026-12-25):
#   iKuai 固件全局 /static/css/plugin.css 里有一条
#     html,body{height:100%!important;max-height:100%!important;margin:0!important;
#               padding:0!important;overflow:hidden!important}
#   把文档高度锁成视口高并禁用溢出滚动, 滚动本来是靠主 SPA 的 #app>.box
#   (flex:1 1 0;min-height:0) 这个子容器承接的。而插件页面被单独加载成
#   独立文档(/plugins/<name>/index.html), 页面里根本没有 .box 子容器,
#   于是超出视口的长内容被整页裁切 —— 页面无法上下滚动, 内容看不全。
#   实锤: tailscale 等 30 个插件页无任何页面级滚动覆盖, 逐页打开都滚不动;
#   已自行覆盖过的 fakesip(html,body 级) / openclash,tailcat(#app 容器级) 正常。
#
# 判定规则(页面满足其一即视为已具备滚动能力):
#   A) 文档级: 存在 html/body 选择器且声明 overflow(-y) 为 auto/scroll/visible
#   B) 容器级: 存在 #<根id> 选择器且声明 overflow-y 为 auto/scroll
#   并且覆盖必须带 !important —— 固件那条规则带 !important, 不带就压不过。
#
# 用法: sh tests/plugin-scroll-selftest.sh   (退出码 0 = 全过)

set -u
ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT" || exit 2

PASS=0
FAIL=0
FAILED_LIST=""

# 取页面里所有 CSS 规则块: "选择器{声明}"
rules_of() {
  tr '\n' ' ' < "$1" | sed 's/</\n</g' \
    | sed -n 's/.*\({[^}]*}\).*/&/p' \
    | tr '{' '\n' | sed 's/}.*//' \
    | grep -v '^$'
}

has_scroll_cover() {
  f="$1"
  # A) 文档级: html/body 选择器 + overflow 放开 + !important
  if tr '\n' ' ' < "$f" | grep -qE '(^|[,{};[:space:]])(html|body)([,{};[:space:]]|$)[^{]*\{[^}]*overflow(-y)?[[:space:]]*:[[:space:]]*(auto|scroll|visible)[^}]*\}'
  then
    if tr '\n' ' ' < "$f" | grep -qE '(^|[,{};[:space:]])(html|body)([,{};[:space:]]|$)[^{]*\{[^}]*overflow(-y)?[[:space:]]*:[[:space:]]*(auto|scroll|visible)[^}]*!important'
    then
      return 0
    fi
  fi
  # B) 容器级: #<id> 选择器 + overflow-y 放开 + !important
  if tr '\n' ' ' < "$f" | grep -qE '#[A-Za-z_][A-Za-z0-9_-]*[^{]*\{[^}]*overflow-y[[:space:]]*:[[:space:]]*(auto|scroll)[^}]*!important'
  then
    return 0
  fi
  return 1
}

echo "=== [SCROLL] 插件页面滚动能力回归测试 ==="
echo "仓库: $ROOT"
echo

for f in plugins/*/html/*.html; do
  [ -f "$f" ] || continue
  if has_scroll_cover "$f"; then
    PASS=$((PASS+1))
    printf 'PASS  %s\n' "$f"
  else
    FAIL=$((FAIL+1))
    FAILED_LIST="$FAILED_LIST $f"
    printf 'FAIL  %s  (无页面级滚动覆盖: 固件 html,body overflow:hidden!important 生效)\n' "$f"
  fi
done

echo
echo "-------------------------------------"
echo "PASS=$PASS FAIL=$FAIL"
if [ "$FAIL" -ne 0 ]; then
  echo "以下页面缺少滚动覆盖(打开后无法上下滚动):"
  for f in $FAILED_LIST; do echo "  - $f"; done
  echo
  echo "修法: 在页面的 </head> 前注入文档级滚动覆盖"
  echo "  <style id=\"plugin-scroll-fix\">"
  echo "  html,body{height:auto!important;max-height:none!important;overflow:auto!important;}"
  echo "  </style>"
  exit 1
fi
echo "全部插件页面均具备滚动能力"
exit 0
