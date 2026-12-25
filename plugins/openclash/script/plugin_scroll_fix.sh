#!/bin/bash
# ==============================================================
#  插件功能页 纵向滚动修复 (幂等)
#
#  背景 (真机实测 2026-12-25, iKuai 4.x):
#    固件共享样式 /usr/ikuai/www/static/css/plugin.css 内含
#        html,body{height:100%!important;max-height:100%!important;overflow:hidden!important}
#        #app{height:100%!important;overflow:hidden!important;display:flex!important;...}
#    这条是为"插件管理页"(02.pgstore, 宿主结构 #app > .box, 由 .box 内部 overflow-y:auto 承接滚动) 设计的;
#    但插件功能页是独立文档 (/plugins/<name>/index.html, 被 02.pgstore 以 iframe 嵌入),
#    同样 <link> 同一份 plugin.css, 页面里却没有 .box 来承接滚动 ->
#    文档高度被锁死为视口高, 内容超出被整页裁切, 滚轮/触摸都滚不动(屏幕缩放后更明显)。
#
#  本脚本做两件事 (都幂等, 重复执行无副作用):
#    1) 往固件共享 plugin.css 末尾追加一段"只对无 .box / 无 .plugin_mgmt 的页面(即插件功能页)生效"
#       的文档滚动覆盖 -> 一次修复设备上所有插件页(含尚未升级到带修复包的插件)。
#    2) 若当前插件 web 目录的页面文件里没有滚动修复块, 直接补写进去
#       (实测固件升级插件时可能只更新 metadata.json 而不覆盖 index.html, 需要兜底)。
#
#  回滚: 删除 plugin.css 里 [scroll-fix-v5] 起始的那段注释到文件末尾即可;
#        插件页内的 <style id="plugin-scroll-fix"> 随插件包升级自动被新版覆盖。
# ==============================================================

__sf_marker='scroll-fix-v5'
__sf_log='/tmp/iktmp/scroll_fix.log'

__sf_page_css='html,body{height:auto!important;max-height:none!important;overflow-y:auto!important;overflow-x:hidden!important;}body>#app{height:auto!important;min-height:0!important;overflow:visible!important;}'

# 仅对"插件功能页"生效: 宿主页(02.pgstore)含 .box / .plugin_mgmt, 会被排除
__sf_host_css='html:not(:has(.box)):not(:has(.plugin_mgmt)){height:auto!important;max-height:none!important;overflow-y:auto!important;overflow-x:hidden!important;}html:not(:has(.box)):not(:has(.plugin_mgmt)) body{height:auto!important;max-height:none!important;margin:0!important;padding:0!important;overflow-y:auto!important;overflow-x:hidden!important;}html:not(:has(.box)):not(:has(.plugin_mgmt)) body>#app{height:auto!important;min-height:0!important;overflow:visible!important;padding:0!important;}'

__sf_say() {
    mkdir -p "$(dirname "$__sf_log")" 2>/dev/null
    echo "$(date '+%F %T') $*" >> "$__sf_log" 2>/dev/null
}

# 追加固件共享样式补丁
__sf_patch_shared_css() {
    local css
    for css in /usr/ikuai/www/static/css/plugin.css \
               /usr/ikuai/www/static/css/plugin.css.bak ; do
        [ -f "$css" ] || continue
        if grep -q "$__sf_marker" "$css" 2>/dev/null; then
            __sf_say "shared css already patched: $css"
            return 0
        fi
        cat >> "$css" <<'EOF'

/* [scroll-fix-v5] 插件功能页(无 .box / 无 .plugin_mgmt 的独立文档)纵向滚动修复
   固件默认 html,body{height:100%!important;max-height:100%!important;overflow:hidden!important}
   与 #app{height:100%!important;overflow:hidden!important} 是为插件管理页(02.pgstore)的
   #app > .box 卡片内部滚动设计的, 但插件功能页(/plugins/<name>/index.html, 以 iframe 嵌入)
   也加载同一份 plugin.css 且没有 .box 承接滚动 -> 文档高度锁死=视口高, 长内容被整页裁切且滚不动。
   这里只对"无 .box / 无 .plugin_mgmt"的页面(即插件功能页)把文档改回高度自适应并放开纵向滚动;
   宿主页命中排除条件, 完全不受影响。 */
html:not(:has(.box)):not(:has(.plugin_mgmt)){height:auto!important;max-height:none!important;overflow-y:auto!important;overflow-x:hidden!important;}
html:not(:has(.box)):not(:has(.plugin_mgmt)) body{height:auto!important;max-height:none!important;margin:0!important;padding:0!important;overflow-y:auto!important;overflow-x:hidden!important;}
html:not(:has(.box)):not(:has(.plugin_mgmt)) body>#app{height:auto!important;min-height:0!important;overflow:visible!important;padding:0!important;}
EOF
        __sf_say "shared css patched: $css"
        return 0
    done
    __sf_say "shared css NOT found (skipped)"
    return 1
}

# 兜底: 若本插件页面文件里没有修复块, 直接补写
__sf_patch_page() {
    local dir="$1"
    [ -n "$dir" ] || return 1
    local name=""
    [ -f "$dir/html/metadata.json" ] && name=$(jq -r '.name' "$dir/html/metadata.json" 2>/dev/null)
    [ -n "$name" ] && [ "$name" != "null" ] || return 1
    local web="/usr/ikuai/www/plugins/$name"
    local f
    for f in "$web/index.html" "$web"/*.html; do
        [ -f "$f" ] || continue
        if grep -q 'plugin-scroll-fix' "$f" 2>/dev/null; then
            __sf_say "page already fixed: $f"
            continue
        fi
        if grep -q '</head>' "$f" 2>/dev/null; then
            sed -i 's|</head>|<style id="plugin-scroll-fix">html,body{height:auto!important;max-height:none!important;overflow-y:auto!important;overflow-x:hidden!important;}body>#app{height:auto!important;min-height:0!important;overflow:visible!important;}</style></head>|' "$f" 2>/dev/null \
                && __sf_say "page patched: $f" \
                || __sf_say "page patch FAILED: $f"
        fi
    done
    return 0
}

scroll_fix_apply() {
    local dir="${1:-}"
    [ -n "$dir" ] || dir="$(cd "$(dirname "$0")" 2>/dev/null && pwd)"
    __sf_say "apply begin dir=$dir"
    __sf_patch_shared_css
    __sf_patch_page "$dir"
    __sf_say "apply end"
    return 0
}
