#!/bin/bash
BASH_SOURCE=$0
INSTALL_DIR="$(cd "$(dirname "$0")" && pwd)"
PLUGIN_NAME="$(jq -r '.name' $INSTALL_DIR/html/metadata.json)"
chmod +x $INSTALL_DIR/script/*
# [storage-anchor] 环境变量由框架 helper 解析(存储卷上的 config.sh / p5 默认值),
# 旧固件(无 helper)回退 sda3 引导文件
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null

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
	rm -f /tmp/iktmp/plugins/adguard_installed

	# Common 安装项
	rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
	ln -sf $INSTALL_DIR/html /usr/ikuai/www/plugins/$PLUGIN_NAME
	ln -sf $INSTALL_DIR/script/service.sh /usr/ikuai/function/plugin_$PLUGIN_NAME
	ln -sf ./install.sh $INSTALL_DIR/uninstall.sh

	# 专用安装项目
	if [ "$type" = "upgrade" -o "$type" = "reinstall" ]; then
		PID=$(pidof AdGuardHome | awk '{print $NF}')
		[ -n "$PID" ] && kill -9 $PID
		rm -rf /tmp/AdGuardHome
	fi

	if [ "$type" = "reinstall" ]; then
		rm -rf $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/*
	fi

	if [ "$type" = "new" -o "$type" = "reinstall"  ]; then
		mkdir -p $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/filters
		cp $INSTALL_DIR/config/AdGuardHome.yaml $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME
		tar -xzf $INSTALL_DIR/config/filters.tar.gz -C $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/filters
	fi

	# [方案A] 端口迁移 5353 -> 53 (upgrade 保留配置, 模板改了 live yaml 不会跟着变)。
	# 只改 dns 段那一行 port, 其余配置(含用户改过的上游/过滤规则)一律保留。
	# 迁移后 AdGuardHome 直接 bind 53, 客户端查询直连本机 53, 源 IP 原样保留;
	# 代价是 5353 不再监听 -> OpenClash 的 nameserver 需同步改成 10.10.10.1:53。
	__ag_yaml=$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/AdGuardHome.yaml
	if [ -f "$__ag_yaml" ] && grep -q '^  port: 5353$' "$__ag_yaml" 2>/dev/null; then
		sed -i 's/^  port: 5353$/  port: 53/' "$__ag_yaml" 2>/dev/null && \
			echo "AdGuardHome DNS 端口已从 5353 迁移到 53 (独占 53)"
	fi
	
	# 自动启动插件
	if [ -f "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/autostart" ]; then
		/usr/ikuai/function/plugin_$PLUGIN_NAME start || return 1
	fi

	touch /tmp/iktmp/plugins/adguard_installed
}

__uninstall()
{
	# 专用卸载项
	PID=$(pidof AdGuardHome | awk '{print $NF}')
	[ -n "$PID" ] && kill -9 $PID
	rm -f /tmp/iktmp/plugins/adguard_installed
	rm -rf /tmp/AdGuardHome

	# 通用卸载项
	rm -rf $INSTALL_DIR
	rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
	rm -rf $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME
	rm -f $EXT_PLUGIN_IPK_DIR/$PLUGIN_NAME.ipk
	rm -f $EXT_PLUGIN_LOG_DIR/$PLUGIN_NAME.log
	rm -f /usr/ikuai/function/plugin_$PLUGIN_NAME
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
