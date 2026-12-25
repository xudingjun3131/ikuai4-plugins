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
	# [lan1-bind] 默认只绑 lan1: 非 lan1 入站(含 WAN)对这些端口一律 DROP
	__lbd="${INSTALL_DIR:-$(cd "$(dirname "$0")" && pwd)}"
	[ -f "$__lbd/script/plugin_lan_bind.sh" ] && . "$__lbd/script/plugin_lan_bind.sh" && lan_guard_all >/dev/null 2>&1

    # [autostart-fix] 框架每次开机跑 install.sh boot；new/upgrade/reinstall 是安装升级。
    # 旧版不区分类型、无条件 start → 关掉开机自启后重启仍自动起来(用户实报)。
    local type="${1-boot}"
    # [v1.0.25] 记录升级前透明规则是否在下发态(下方 stop() 会 remove 并删 state)。
    # 升级完成后用新脚本自动重建, 让「私网源限定」立刻生效, 同时不让透明代理
    # 长期停留在撤除态。只读会话无法调 /api/transparent apply, 必须走安装脚本。
    local oc_was_active=0
    [ -f "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/transparent.state" ] && oc_was_active=1
    rm -f /tmp/iktmp/plugins/${PLUGIN_NAME}_installed
    rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
    ln -sf $INSTALL_DIR/html /usr/ikuai/www/plugins/$PLUGIN_NAME
    ln -sf $INSTALL_DIR/script/service.sh /usr/ikuai/function/plugin_$PLUGIN_NAME
    ln -sf ./install.sh $INSTALL_DIR/uninstall.sh
    mkdir -p $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/logs
    mkdir -p /tmp/iktmp/plugin_web

    # [v1.0.11] 内核 tun 驱动已 built-in，但设备节点 /dev/net/tun 未必存在。
    # 幂等自建 c 10 200；失败不阻断安装（真机复核项，页面另有「创建节点」按钮）。
    if [ ! -e /dev/net/tun ]; then
        mkdir -p /dev/net 2>/dev/null
        mknod /dev/net/tun c 10 200 2>/dev/null && chmod 0666 /dev/net/tun 2>/dev/null
    fi
    # [v1.0.11] 3 个 uClibc iptables 扩展随包放在 ext/，运行时由 transparent.sh
    # 合并进 XTABLES_LIBDIR 目录加载，不写固件 /usr/lib/iptables（可能只读）。

    # 升级分支: 先停旧引擎, 保留数据目录
    /usr/ikuai/function/plugin_$PLUGIN_NAME stop >/dev/null 2>&1

    # [watchdog] 开机/升级拉引擎前, 先做 pending 自恢复(带破坏态重启兜底)。
    # 引擎随后读回磁盘 config.yaml 基线, 故 boot 不主动 restart。
    if [ -f "$INSTALL_DIR/script/oc_watchdog.sh" ]; then
        OC_DATA_DIR="$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME" \
        OC_WD_REMOVE_CMD="/bin/bash $INSTALL_DIR/script/transparent.sh remove" \
          /bin/bash "$INSTALL_DIR/script/oc_watchdog.sh" boot >/dev/null 2>&1 || true
    fi

    # [BUG-2] 无论 autostart 是否开启, 安装/升级完成后都必须把引擎拉回运行态。
    # autostart 只决定下次开机是否自启, 不该决定升级后是否启动。旧版仅当
    # autostart 文件存在才 start: 设备 autostart=0 时升级完引擎是停的, stop()
    # 已删掉 /tmp/iktmp/plugin_web/openclash, 固件 /plugin_proxy 回 502 纯文本
    # plugin web ui not available, 页面点「添加订阅」直接抛 SyntaxError。
    if [ "$type" = "boot" ]; then
        # 开机: 只按「开机自启」标志拉起, 未开启则保持停止态。
        if [ -f "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/autostart" ]; then
            /usr/ikuai/function/plugin_$PLUGIN_NAME start >/dev/null 2>&1 || true
        fi
    else
        # 新装/升级/重装: 无条件拉回运行态, 避免 502；用户随后可在页面关自启。
        /usr/ikuai/function/plugin_$PLUGIN_NAME start >/dev/null 2>&1
    fi
    # [v1.0.25] 升级/开机前若透明规则处于下发态, 用新脚本重建(带私网源限定)。
    # best-effort: 失败只记日志、不阻断安装, 页面仍可手动「应用」。
    if [ "$oc_was_active" = "1" ] && [ -f "$INSTALL_DIR/script/transparent.sh" ]; then
        OC_DATA_DIR="$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME" OC_INSTALL_DIR="$INSTALL_DIR" \
          /bin/bash "$INSTALL_DIR/script/transparent.sh" apply \
          >>"$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/logs/transparent.log" 2>&1 || true
    fi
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
        install "${1-boot}"
elif [ "$procname" = "uninstall.sh" ];then
        uninstall
fi

# [SCROLL-FIX] 插件页滚动修复自愈(幂等): 给固件共享样式追加"仅插件功能页生效"的文档滚动覆盖,
# 并兜底修正本插件页面文件(实测固件升级插件时可能只更新 metadata.json 而不覆盖 index.html)。
__sf_dir="$(cd "$(dirname "$0")" && pwd)"
if [ -f "$__sf_dir/script/plugin_scroll_fix.sh" ]; then
	. "$__sf_dir/script/plugin_scroll_fix.sh"
	scroll_fix_apply "$__sf_dir"
fi
