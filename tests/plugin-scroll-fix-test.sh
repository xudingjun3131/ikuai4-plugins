#!/bin/bash
# ==============================================================
#  plugin_scroll_fix.sh 行为测试 (沙箱: 路径重定向到临时目录)
# ==============================================================
set -u
REPO="$(cd "$(dirname "$0")/.." && pwd)"
SH="$REPO/plugins/tailscale/script/plugin_scroll_fix.sh"
TMP="$(mktemp -d)"
FAKE="$TMP/usr/ikuai/www"
PASS=0; FAIL=0
ok()  { PASS=$((PASS+1)); echo "  PASS | $1"; }
bad() { FAIL=$((FAIL+1)); echo "  FAIL | $1"; }

# 造沙箱
mkdir -p "$FAKE/static/css" "$FAKE/plugins/tailscale"
printf 'html,body{height:100%%!important;overflow:hidden!important}\n' > "$FAKE/static/css/plugin.css"
printf '<html><head><title>x</title></head><body><div id="app">hi</div></body></html>\n' \
    > "$FAKE/plugins/tailscale/index.html"
mkdir -p "$TMP/pkg/html" "$TMP/pkg/script"
printf '{"name":"tailscale","version":"1.2.3.8"}\n' > "$TMP/pkg/html/metadata.json"

# 路径重定向
sed "s#/usr/ikuai/www#$FAKE#g; s#/tmp/iktmp/scroll_fix.log#$TMP/scroll_fix.log#g" \
    "$SH" > "$TMP/pkg/script/plugin_scroll_fix.sh"

echo "=== 1) 首次执行: 追加固件补丁 + 兜底修正 index.html ==="
(
  cd "$TMP/pkg/script"
  . ./plugin_scroll_fix.sh
  scroll_fix_apply "$TMP/pkg"
) >/dev/null 2>&1

if grep -q "scroll-fix-v5" "$FAKE/static/css/plugin.css"; then
    ok "固件 plugin.css 已追加 scroll-fix-v5 补丁"
else
    bad "固件 plugin.css 未被追加"
fi
if grep -q "not(:has(.box))" "$FAKE/static/css/plugin.css"; then
    ok "补丁含宿主页排除选择器"
else
    bad "补丁缺宿主页排除选择器"
fi
if grep -q 'id="plugin-scroll-fix"' "$FAKE/plugins/tailscale/index.html"; then
    ok "index.html 已兜底注入修复块"
else
    bad "index.html 未被兜底修正"
fi
if grep -q '</head>' "$FAKE/plugins/tailscale/index.html"; then
    ok "index.html 结构完整 (</head> 保留)"
else
    bad "index.html 结构被破坏"
fi

echo
echo "=== 2) 幂等性: 重复执行 3 次, 固件 CSS 只追加一次 ==="
BEFORE=$(grep -c "scroll-fix-v5" "$FAKE/static/css/plugin.css")
for i in 1 2 3; do
  ( cd "$TMP/pkg/script"; . ./plugin_scroll_fix.sh; scroll_fix_apply "$TMP/pkg" ) >/dev/null 2>&1
done
AFTER=$(grep -c "scroll-fix-v5" "$FAKE/static/css/plugin.css")
if [ "$BEFORE" = "$AFTER" ]; then
    ok "重复执行未重复追加 (scroll-fix-v5 出现 $AFTER 次)"
else
    bad "重复执行导致重复追加 ($BEFORE -> $AFTER)"
fi
CNT=$(grep -c 'id="plugin-scroll-fix"' "$FAKE/plugins/tailscale/index.html")
if [ "$CNT" = "1" ]; then
    ok "index.html 修复块未重复插入"
else
    bad "index.html 修复块重复插入 ($CNT 次)"
fi

echo
echo "=== 3) 真实 CSS 追加内容可解析 (括号配平/含关键声明) ==="
python3 - "$FAKE/static/css/plugin.css" <<'PYEOF'
import sys, re
css = open(sys.argv[1], encoding="utf-8").read()
seg = css[css.index("scroll-fix-v5"):]
# 取补丁里的规则部分(去掉注释)
rules = re.findall(r"([^{}]+)\{([^{}]*)\}", seg)
assert rules, "补丁里没解析出规则"
need = ["height:auto!important", "max-height:none!important", "overflow-y:auto!important"]
allbody = "".join(b for _, b in rules)
missing = [n for n in need if n not in allbody]
assert not missing, "缺关键声明: %s" % missing
assert "not(:has(.box))" in seg and "not(:has(.plugin_mgmt))" in seg
print("    规则数 %d, 关键声明齐全, 排除选择器完整" % len(rules))
PYEOF
if [ $? -eq 0 ]; then ok "补丁 CSS 解析校验通过"; else bad "补丁 CSS 解析校验失败"; fi

echo
echo "=== 4) 无固件 plugin.css 时不报错 (优雅降级) ==="
rm -f "$FAKE/static/css/plugin.css"
(
  cd "$TMP/pkg/script"; . ./plugin_scroll_fix.sh; scroll_fix_apply "$TMP/pkg"
) >/dev/null 2>&1
RC=$?
if [ "$RC" = "0" ]; then ok "缺少 plugin.css 时仍返回 0"; else bad "缺少 plugin.css 时返回 $RC"; fi

echo
echo "=== 5) 卸载场景 (页面文件已删) 不报错 ==="
rm -f "$FAKE/plugins/tailscale/index.html"
(
  cd "$TMP/pkg/script"; . ./plugin_scroll_fix.sh; scroll_fix_apply "$TMP/pkg"
) >/dev/null 2>&1
RC=$?
if [ "$RC" = "0" ]; then ok "页面已删时仍返回 0"; else bad "页面已删时返回 $RC"; fi

echo
echo "=== 6) 日志已写入 ==="
if [ -s "$TMP/scroll_fix.log" ]; then
    ok "日志已写: $(wc -l < "$TMP/scroll_fix.log") 行"
else
    bad "日志未写入"
fi

rm -rf "$TMP"
echo
echo "=============================================="
echo "PASS = $PASS    FAIL = $FAIL"
echo "=============================================="
[ "$FAIL" -eq 0 ]
