#!/bin/bash
# OpenClash 插件安装脚本 (iKuai OS V4)
# 契约: 由插件市场下载 ipk 后执行; 建立 www/function 软链, 配置留存储卷。
# 升级走 upgradetype=upgrade: 不删 $EXT_PLUGIN_CONFIG_DIR/openclash, 配置与订阅保留。
BASH_SOURCE=$0
INSTALL_DIR="$(cd "$(dirname "$0")" && pwd)"
PLUGIN_NAME="$(jq -r '.name' $INSTALL_DIR/html/metadata.json 2>/dev/null)"
[ -n "$PLUGIN_NAME" ] || PLUGIN_NAME=openclash
chmod +x $INSTALL_DIR/script/* $INSTALL_DIR/bin/* 2>/dev/null
# [storage-anchor] 环境变量由框架 helper 解析(存储卷上的 config.sh / p5 默认值)
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null
[ -n "$EXT_PLUGIN_CONFIG_DIR" ] || EXT_PLUGIN_CONFIG_DIR="$INSTALL_DIR/../.openclash_config"

install()
{
    rm -f /tmp/iktmp/plugins/${PLUGIN_NAME}_installed
    rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
    ln -sf $INSTALL_DIR/html /usr/ikuai/www/plugins/$PLUGIN_NAME
    ln -sf $INSTALL_DIR/script/service.sh /usr/ikuai/function/plugin_$PLUGIN_NAME
    ln -sf ./install.sh $INSTALL_DIR/uninstall.sh
    mkdir -p $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/logs
    mkdir -p /tmp/iktmp/plugin_web

    # 升级分支: 先停旧引擎, 保留数据目录
    /usr/ikuai/function/plugin_$PLUGIN_NAME stop >/dev/null 2>&1

    [ -f "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/autostart" ] && /usr/ikuai/function/plugin_$PLUGIN_NAME start
    touch /tmp/iktmp/plugins/${PLUGIN_NAME}_installed
}

__uninstall()
{
    /usr/ikuai/function/plugin_$PLUGIN_NAME stop >/dev/null 2>&1
    rm -f /tmp/iktmp/plugins/${PLUGIN_NAME}_installed
    rm -f /tmp/iktmp/plugin_web/${PLUGIN_NAME}
    rm -rf $INSTALL_DIR
    rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
    rm -f /usr/ikuai/function/plugin_$PLUGIN_NAME
    rm -rf $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME
    rm -f $EXT_PLUGIN_LOG_DIR/$PLUGIN_NAME.log
    rm -f $EXT_PLUGIN_IPK_DIR/$PLUGIN_NAME.ipk
}

uninstall()
{
    __uninstall >/dev/null 2>&1
}

procname=$(basename $BASH_SOURCE)
if [ "$procname" = "install.sh" ];then
        install
elif [ "$procname" = "uninstall.sh" ];then
        uninstall
fi
