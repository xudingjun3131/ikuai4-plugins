#!/bin/bash
BASH_SOURCE=$0
INSTALL_DIR="$(cd "$(dirname "$0")" && pwd)"
PLUGIN_NAME="$(jq -r '.name' $INSTALL_DIR/html/metadata.json 2>/dev/null)"
[ -n "$PLUGIN_NAME" ] || PLUGIN_NAME=fakesip
chmod +x $INSTALL_DIR/script/* $INSTALL_DIR/bin/* 2>/dev/null
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null
[ -n "$EXT_PLUGIN_CONFIG_DIR" ] || EXT_PLUGIN_CONFIG_DIR="$INSTALL_DIR/../.fakesip_config"

install() {
	# [lan1-bind] 默认只绑 lan1: 非 lan1 入站(含 WAN)对这些端口一律 DROP
	__lbd="${INSTALL_DIR:-$(cd "$(dirname "$0")" && pwd)}"
	[ -f "$__lbd/script/plugin_lan_bind.sh" ] && . "$__lbd/script/plugin_lan_bind.sh" && lan_guard_all >/dev/null 2>&1

    local type="${1-boot}" was_running=0 size
    size=$(wc -c < "$INSTALL_DIR/bin/fakesipd" 2>/dev/null)
    case "$size" in ''|*[!0-9]*) size=0 ;; esac
    if [ "$size" -lt 1000000 ]; then
        echo "FakeSIP 引擎缺失、不可执行或包不完整" >&2
        return 1
    fi
    rm -f /tmp/iktmp/plugins/${PLUGIN_NAME}_installed
    rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
    ln -sf $INSTALL_DIR/html /usr/ikuai/www/plugins/$PLUGIN_NAME
    ln -sf $INSTALL_DIR/script/service.sh /usr/ikuai/function/plugin_$PLUGIN_NAME
    ln -sf ./install.sh $INSTALL_DIR/uninstall.sh
    mkdir -p $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME /tmp/iktmp/plugin_web /tmp/iktmp/plugins

    if /usr/ikuai/function/plugin_$PLUGIN_NAME show 2>/dev/null | grep -q '"status":1'; then
        was_running=1
    fi
    /usr/ikuai/function/plugin_$PLUGIN_NAME stop >/dev/null 2>&1
    if [ "$type" = "boot" ]; then
        if [ -f "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/autostart" ]; then
            if ! /usr/ikuai/function/plugin_$PLUGIN_NAME start; then
                echo "FakeSIP 开机自启失败，请进入插件页查看状态" >&2
            fi
        fi
    elif [ "$was_running" = "1" ]; then
        if ! /usr/ikuai/function/plugin_$PLUGIN_NAME start; then
            echo "FakeSIP 新引擎启动失败，安装未完成" >&2
            return 1
        fi
    fi
    touch /tmp/iktmp/plugins/${PLUGIN_NAME}_installed
    return 0
}

__uninstall() {
    /usr/ikuai/function/plugin_$PLUGIN_NAME stop >/dev/null 2>&1
    rm -f /tmp/iktmp/plugins/${PLUGIN_NAME}_installed
    rm -f /tmp/iktmp/plugin_web/${PLUGIN_NAME}
    rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
    rm -f /usr/ikuai/function/plugin_$PLUGIN_NAME
    if [ -n "$INSTALL_DIR" ] && [ "$INSTALL_DIR" != "/" ] && [ -d "$INSTALL_DIR" ]; then
        rm -rf "$INSTALL_DIR"
    fi
}

__proc=$(basename "$BASH_SOURCE")
if [ "$1" = "uninstall" ] || [ "$1" = "remove" ] || [ "$__proc" = "uninstall.sh" ]; then
    __uninstall
else
    install "${1-boot}"
fi

# [SCROLL-FIX] 插件页滚动修复自愈(幂等): 给固件共享样式追加"仅插件功能页生效"的文档滚动覆盖,
# 并兜底修正本插件页面文件(实测固件升级插件时可能只更新 metadata.json 而不覆盖 index.html)。
__sf_dir="$(cd "$(dirname "$0")" && pwd)"
if [ -f "$__sf_dir/script/plugin_scroll_fix.sh" ]; then
	. "$__sf_dir/script/plugin_scroll_fix.sh"
	scroll_fix_apply "$__sf_dir"
fi
