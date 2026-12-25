#!/bin/bash
BASH_SOURCE=$0
INSTALL_DIR="$(cd "$(dirname "$0")" && pwd)"
PLUGIN_NAME="$(jq -r '.name' $INSTALL_DIR/html/metadata.json)"
chmod +x $INSTALL_DIR/script/*
[ ! -d "$INSTALL_DIR/bin" ] || chmod +x $INSTALL_DIR/bin/*
[ ! -d "$INSTALL_DIR/bins" ] || chmod +x $INSTALL_DIR/bins/*
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null
install()
{
    rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
    ln -sf $INSTALL_DIR/html /usr/ikuai/www/plugins/$PLUGIN_NAME
    ln -sf $INSTALL_DIR/script/tailcat.sh /usr/ikuai/function/plugin_$PLUGIN_NAME
    mkdir -p $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/logs $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/run $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/xdg
    chmod 700 $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/logs $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/run $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/xdg
    ln -sf ./install.sh $INSTALL_DIR/uninstall.sh
    # 升级只恢复用户明确开启的自启项；首次安装不启动、不联网。
    if [ -f "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/server.autostart" ] || [ -f "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/forward.autostart" ]; then
        /usr/ikuai/function/plugin_$PLUGIN_NAME restart
    fi
}
__uninstall()
{
    [ ! -x /usr/ikuai/function/plugin_$PLUGIN_NAME ] || /usr/ikuai/function/plugin_$PLUGIN_NAME stop >/dev/null 2>&1
    rm -rf $INSTALL_DIR
    rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
    rm -f /usr/ikuai/function/plugin_$PLUGIN_NAME
    rm -f $EXT_PLUGIN_IPK_DIR/$PLUGIN_NAME.ipk
    # 保留配置与密钥，避免卸载/重装导致身份丢失。
}
uninstall() { __uninstall >/dev/null 2>&1; }
procname=$(basename $BASH_SOURCE)
if [ "$procname" = "install.sh" ]; then install; elif [ "$procname" = "uninstall.sh" ]; then uninstall; fi

# [SCROLL-FIX] 插件页滚动修复自愈(幂等): 给固件共享样式追加"仅插件功能页生效"的文档滚动覆盖,
# 并兜底修正本插件页面文件(实测固件升级插件时可能只更新 metadata.json 而不覆盖 index.html)。
__sf_dir="$(cd "$(dirname "$0")" && pwd)"
if [ -f "$__sf_dir/script/plugin_scroll_fix.sh" ]; then
	. "$__sf_dir/script/plugin_scroll_fix.sh"
	scroll_fix_apply "$__sf_dir"
fi
