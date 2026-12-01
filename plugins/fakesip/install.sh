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
    rm -f /tmp/iktmp/plugins/${PLUGIN_NAME}_installed
    rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
    ln -sf $INSTALL_DIR/html /usr/ikuai/www/plugins/$PLUGIN_NAME
    ln -sf $INSTALL_DIR/script/service.sh /usr/ikuai/function/plugin_$PLUGIN_NAME
    ln -sf ./install.sh $INSTALL_DIR/uninstall.sh
    mkdir -p $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME
    mkdir -p /tmp/iktmp/plugin_web

    # 升级分支: 先停旧引擎, 保留数据目录(config.json 不动)
    /usr/ikuai/function/plugin_$PLUGIN_NAME stop >/dev/null 2>&1
    # 与 openclash v1.0.2 同纪律: 无论 autostart 是否开启, 装完都拉回运行态
    /usr/ikuai/function/plugin_$PLUGIN_NAME start >/dev/null 2>&1
    touch /tmp/iktmp/plugins/${PLUGIN_NAME}_installed
}

__uninstall()
{
    /usr/ikuai/function/plugin_$PLUGIN_NAME stop >/dev/null 2>&1
    rm -f /tmp/iktmp/plugins/${PLUGIN_NAME}_installed
    rm -f /tmp/iktmp/plugin_web/${PLUGIN_NAME}
    rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
    rm -f /usr/ikuai/function/plugin_$PLUGIN_NAME
}

case "$1" in
    uninstall|remove) __uninstall ;;
    *) install "$1" ;;
esac
