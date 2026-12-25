#!/bin/bash
BASH_SOURCE=$0
INSTALL_DIR="$(cd "$(dirname "$0")" && pwd)"
PLUGIN_NAME="$(jq -r '.name' $INSTALL_DIR/html/metadata.json)"
chmod +x $INSTALL_DIR/script/*
# [storage-anchor] 环境变量由框架 helper 解析(存储卷上的 config.sh / p5 默认值),
# 旧固件(无 helper)回退 sda3 引导文件
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null

debug() {
	debuglog=$( [ -s /tmp/debug_on ] && cat /tmp/debug_on || echo -n /tmp/debug.log )
    if [ "$1" = "clear" ]; then
        rm -f $debuglog && return
    fi

    if [ -f /tmp/debug_on ]; then
        TIME_STAMP=$(date +"%Y%m%d %H:%M:%S")
        echo "[$TIME_STAMP]: PL> $1" >>$debuglog
    fi
}

install()
{
	# [lan1-bind] 默认只绑 lan1: 非 lan1 入站(含 WAN)对这些端口一律 DROP
	__lbd="${INSTALL_DIR:-$(cd "$(dirname "$0")" && pwd)}"
	[ -f "$__lbd/script/plugin_lan_bind.sh" ] && . "$__lbd/script/plugin_lan_bind.sh" && lan_guard_all >/dev/null 2>&1

	# 安装类型如下：
	# 1、new:新安装; 
	# 2、upgrade:保留配置更新; 
	# 3、reinstall:不保留配置更新; 
	# 4、boot:开机启动
	type=$1 
	rm -f /tmp/iktmp/plugins/vnt_installed

	rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
	ln -sf $INSTALL_DIR/html /usr/ikuai/www/plugins/$PLUGIN_NAME
	ln -sf $INSTALL_DIR/script/service.sh /usr/ikuai/function/plugin_$PLUGIN_NAME
	ln -sf ./install.sh $INSTALL_DIR/uninstall.sh

	mkdir -p $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME
	
	chmod +x $INSTALL_DIR/bin/vnt-cli
	ln -s $INSTALL_DIR/bin/vnt-cli /usr/bin/vnt

	# 自动启动插件
	if [ -f "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/autostart" ]; then
		(
			while true; do
				# killall -q -0 vnt && break
				/usr/ikuai/function/plugin_$PLUGIN_NAME start
				[ $? -eq 0 ] && break
				debug "VNT自动启动失败，30秒后重试！"
				sleep 30
			done
			debug "VNT自动启动成功！"
			touch /tmp/iktmp/plugins/vnt_installed
		) >/dev/null 2>&1 &
	else
	 	touch /tmp/iktmp/plugins/vnt_installed
	fi

	
}

__uninstall()
{
	/usr/ikuai/function/plugin_$PLUGIN_NAME stop

	rm -rf $INSTALL_DIR
	rm -f /tmp/iktmp/plugins/vnt_installed
	rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
	rm -rf $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME
	rm -f $EXT_PLUGIN_IPK_DIR/$PLUGIN_NAME.ipk
	rm -f $EXT_PLUGIN_LOG_DIR/$PLUGIN_NAME.log
	rm -f /usr/ikuai/function/plugin_$PLUGIN_NAME
	rm -f /usr/bin/vnt
}

uninstall()
{
	__uninstall >/dev/null 2>&1
}

procname=$(basename $BASH_SOURCE)
if [ "$procname" = "install.sh" ];then
        install ${1-boot}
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
