#!/bin/bash
BASH_SOURCE=$0
INSTALL_DIR="$(cd "$(dirname "$0")" && pwd)"
PLUGIN_NAME="$(jq -r '.name' $INSTALL_DIR/html/metadata.json 2>/dev/null)"
[ -n "$PLUGIN_NAME" ] || PLUGIN_NAME=tvbox
chmod +x $INSTALL_DIR/script/* $INSTALL_DIR/bin/* 2>/dev/null
# [storage-anchor] 环境变量由框架 helper 解析(存储卷上的 config.sh / p5 默认值)
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null
[ -n "$EXT_PLUGIN_CONFIG_DIR" ] || EXT_PLUGIN_CONFIG_DIR="$INSTALL_DIR/../.tvbox_config"

__bin_preflight() {
    local bin="$INSTALL_DIR/bin/tvboxd" sz
    if [ ! -f "$bin" ] || [ ! -x "$bin" ]; then
        echo "TVBox 聚合安装自检失败: 引擎二进制缺失或不可执行 ($bin)" >&2
        df -h "$INSTALL_DIR" >&2 2>/dev/null
        return 1
    fi
    sz=$(wc -c < "$bin" 2>/dev/null); [ -z "$sz" ] && sz=0
    if [ "$sz" -lt 1000000 ]; then
        echo "TVBox 聚合安装自检失败: 引擎二进制不完整 (${sz} 字节), 常见原因是磁盘空间不足" >&2
        df -h "$INSTALL_DIR" >&2 2>/dev/null
        return 1
    fi
    return 0
}

install() {
	# [lan1-bind] 默认只绑 lan1: 非 lan1 入站(含 WAN)对这些端口一律 DROP
	__lbd="${INSTALL_DIR:-$(cd "$(dirname "$0")" && pwd)}"
	[ -f "$__lbd/script/plugin_lan_bind.sh" ] && . "$__lbd/script/plugin_lan_bind.sh" && lan_guard_all >/dev/null 2>&1

    __bin_preflight || return 1
    rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
    ln -sf $INSTALL_DIR/html /usr/ikuai/www/plugins/$PLUGIN_NAME
    ln -sf $INSTALL_DIR/script/service.sh /usr/ikuai/function/plugin_$PLUGIN_NAME
    ln -sf ./install.sh $INSTALL_DIR/uninstall.sh
    mkdir -p $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME /tmp/iktmp/plugin_web 2>/dev/null

    # 升级/重装时旧进程仍持旧二进制: 在跑就先停后启(换到新版本); 未运行则尊重用户保持停止
    local was_running=0
    if /usr/ikuai/function/plugin_$PLUGIN_NAME show 2>/dev/null | grep -q '"status":1'; then
        was_running=1
        /usr/ikuai/function/plugin_$PLUGIN_NAME stop >/dev/null 2>&1
    fi
    if [ "$was_running" = "1" ] || [ -f "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/autostart" ]; then
        if ! /usr/ikuai/function/plugin_$PLUGIN_NAME start >/dev/null 2>&1; then
            echo "TVBox 聚合启动失败，请进入插件页查看日志/手动启动" >&2
        fi
    fi
    return 0
}

__uninstall() {
    /usr/ikuai/function/plugin_$PLUGIN_NAME stop >/dev/null 2>&1
    rm -f /tmp/iktmp/plugin_web/$PLUGIN_NAME
    rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
    rm -f /usr/ikuai/function/plugin_$PLUGIN_NAME
    rm -rf "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME"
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
