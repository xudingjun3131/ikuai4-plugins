#!/bin/bash
# FakeSIP 插件安装脚本 (iKuai OS V4)
# 契约: 插件市场下载 ipk 后执行; 建立 www/function 软链, 配置落存储卷。
BASH_SOURCE=$0
INSTALL_DIR="$(cd "$(dirname "$0")" && pwd)"
PLUGIN_NAME="$(jq -r '.name' $INSTALL_DIR/html/metadata.json 2>/dev/null)"
[ -n "$PLUGIN_NAME" ] || PLUGIN_NAME=fakesip
chmod +x $INSTALL_DIR/script/* $INSTALL_DIR/bin/* 2>/dev/null
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null
[ -n "$EXT_PLUGIN_CONFIG_DIR" ] || EXT_PLUGIN_CONFIG_DIR="$INSTALL_DIR/../.fakesip_config"

install()
{
    local type="${1-boot}"
    rm -f /tmp/iktmp/plugins/${PLUGIN_NAME}_installed
    rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
    ln -sf $INSTALL_DIR/html /usr/ikuai/www/plugins/$PLUGIN_NAME
    ln -sf $INSTALL_DIR/script/service.sh /usr/ikuai/function/plugin_$PLUGIN_NAME
    ln -sf ./install.sh $INSTALL_DIR/uninstall.sh
    mkdir -p $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME
    mkdir -p /tmp/iktmp/plugin_web

    # 升级分支: 先停旧引擎, 保留数据目录(config.json 不动)
    /usr/ikuai/function/plugin_$PLUGIN_NAME stop >/dev/null 2>&1
    if [ "$type" = "boot" ]; then
        # [autostart] 开机: 只按「开机自启」标志拉起; 未开启则保持停止态,
        # 与 NetFence / 房间内其它插件的 boot 分支一致。
        if [ -f "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/autostart" ]; then
            /usr/ikuai/function/plugin_$PLUGIN_NAME start >/dev/null 2>&1 || true
        fi
    else
        # 新装/升级/重装: 无论标志如何都拉回运行态(BUG-2 纪律),
        # 用户随后可在页面关掉自启, 下次开机生效。
        /usr/ikuai/function/plugin_$PLUGIN_NAME start >/dev/null 2>&1
    fi
    touch /tmp/iktmp/plugins/${PLUGIN_NAME}_installed
}

__uninstall()
{
    /usr/ikuai/function/plugin_$PLUGIN_NAME stop >/dev/null 2>&1
    rm -f /tmp/iktmp/plugins/${PLUGIN_NAME}_installed
    rm -f /tmp/iktmp/plugin_web/${PLUGIN_NAME}
    rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
    rm -f /usr/ikuai/function/plugin_$PLUGIN_NAME
    # 与 NetFence 等插件一致: 清掉安装目录本身(带护栏, 防路径异常误删)
    if [ -n "$INSTALL_DIR" ] && [ "$INSTALL_DIR" != "/" ] && [ -d "$INSTALL_DIR" ]; then
        rm -rf "$INSTALL_DIR"
    fi
}

# [uninstall-dispatch] 与 NetFence 同款: 软链 uninstall.sh 调用时 $1 为空,
# 旧写法会落进 install 分支把插件重装一遍; 用 BASH_SOURCE 的文件名判定。
__proc=$(basename "$BASH_SOURCE")
if [ "$1" = "uninstall" ] || [ "$1" = "remove" ] || [ "$__proc" = "uninstall.sh" ]; then
    __uninstall
else
    install "${1-boot}"
fi
