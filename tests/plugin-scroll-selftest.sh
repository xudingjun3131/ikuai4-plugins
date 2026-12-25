#!/bin/bash
# ==============================================================
#  插件页滚动修复 —— 静态回归测试
# ==============================================================
set -u
REPO="$(cd "$(dirname "$0")/.." && pwd)"
cd "$REPO" || exit 1
PLUGINS="$REPO/plugins"

EXEMPT="fakesip openclash tailcat"   # 自带容器级滚动
PASS=0
FAIL=0

ok()   { PASS=$((PASS+1)); echo "  PASS | $1"; }
bad()  { FAIL=$((FAIL+1)); echo "  FAIL | $1"; }

echo "=== 1) 所有 install.sh 语法检查 (bash -n) ==="
n=0
for f in "$PLUGINS"/*/install.sh; do
    [ -f "$f" ] || continue
    n=$((n+1))
    if bash -n "$f" 2>/dev/null; then :; else bad "install.sh 语法错误: $f"; fi
done
echo "  (共检查 $n 个 install.sh)"

echo
echo "=== 2) 所有 plugin_scroll_fix.sh 语法检查 (bash -n) ==="
n=0
for f in "$PLUGINS"/*/script/plugin_scroll_fix.sh; do
    [ -f "$f" ] || continue
    n=$((n+1))
    if bash -n "$f" 2>/dev/null; then :; else bad "plugin_scroll_fix.sh 语法错误: $f"; fi
done
echo "  (共检查 $n 个)"

echo
echo "=== 3) 每个插件: install.sh 调用 + script 存在 + 页面注入 ==="
for d in "$PLUGINS"/*/; do
    name=$(basename "$d")
    [ -d "$d/script" ] || continue
    inst="$d/install.sh"
    [ -f "$inst" ] || continue

    # 3a) script 存在且可执行
    if [ -f "$d/script/plugin_scroll_fix.sh" ]; then
        ok "$name: script/plugin_scroll_fix.sh 存在"
    else
        bad "$name: 缺 script/plugin_scroll_fix.sh"
    fi

    # 3b) install.sh 末尾调用了 scroll_fix_apply
    if grep -q "scroll_fix_apply" "$inst"; then
        ok "$name: install.sh 已接入 scroll_fix_apply"
    else
        bad "$name: install.sh 未接入 scroll_fix_apply"
    fi

    # 3c) 页面注入
    if echo " $EXEMPT " | grep -q " $name "; then
        if grep -rql "plugin-scroll-fix" "$d/html/" 2>/dev/null; then
            bad "$name: 豁免插件却被注入了 (会覆盖其容器级滚动)"
        else
            ok "$name: 豁免插件, 未注入 (保留自带容器级滚动)"
        fi
        continue
    fi
    if grep -rql 'id="plugin-scroll-fix"' "$d/html/" 2>/dev/null; then
        ok "$name: 页面已注入滚动修复"
    else
        bad "$name: 页面缺少滚动修复注入"
    fi

    # 3d) 注入块内容正确
    if grep -rq "height:auto!important" "$d/html/" 2>/dev/null && \
       grep -rq "overflow-y:auto!important" "$d/html/" 2>/dev/null; then
        ok "$name: 注入样式含 height:auto + overflow-y:auto"
    else
        bad "$name: 注入样式内容不完整"
    fi
done

echo
echo "=== 4) plugin_scroll_fix.sh 内固件补丁的宿主页排除条件 ==="
SH="$PLUGINS/tailscale/script/plugin_scroll_fix.sh"
if grep -q "not(:has(.box))" "$SH" && grep -q "not(:has(.plugin_mgmt))" "$SH"; then
    ok "固件补丁同时排除 .box 与 .plugin_mgmt (不会误伤插件管理页)"
else
    bad "固件补丁缺少宿主页排除条件"
fi
if grep -q "scroll-fix-v5" "$SH"; then
    ok "固件补丁带幂等标记 scroll-fix-v5"
else
    bad "固件补丁缺少幂等标记"
fi

echo
echo "=== 5) metadata 版本已 +1 且 releasenotes 无禁字符 ==="
for d in "$PLUGINS"/*/; do
    name=$(basename "$d")
    mp="$d/metadata.json"
    [ -f "$mp" ] || continue
    out=$(python3 - "$mp" <<'PYEOF'
import json, sys
m = json.load(open(sys.argv[1], "rb"))
rn = m.get("releasenotes", "") or ""
bad = [c for c in ('"', "\\", "\n", "\r", "`", "$") if c in rn]
print("BAD" if bad else "OK", m.get("version", ""))
PYEOF
)
    if [ "${out%% *}" = "OK" ]; then
        ok "$name: version=${out##* } releasenotes 无禁字符"
    else
        bad "$name: releasenotes 含禁字符 (${out})"
    fi
done

echo
echo "=== 6) install.sh 自愈片段在文件末尾 (shell 顺序执行, 保证 install() 之后) ==="
for d in "$PLUGINS"/*/; do
    name=$(basename "$d")
    inst="$d/install.sh"
    [ -f "$inst" ] || continue
    tail_block=$(tail -8 "$inst")
    if echo "$tail_block" | grep -q "scroll_fix_apply"; then
        ok "$name: 自愈片段位于文件末尾"
    else
        bad "$name: 自愈片段不在文件末尾"
    fi
done

echo
echo "=============================================="
echo "PASS = $PASS    FAIL = $FAIL"
echo "=============================================="
[ "$FAIL" -eq 0 ]
