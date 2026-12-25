#!/bin/bash
BASH_SOURCE=$0
INSTALL_DIR="$(cd "$(dirname "$0")" && pwd)"
PLUGIN_NAME="$(jq -r '.name' $INSTALL_DIR/html/metadata.json)"
chmod +x $INSTALL_DIR/script/* $INSTALL_DIR/bins/*
# [storage-anchor] 环境变量由框架 helper 解析(存储卷上的 config.sh / p5 默认值),
# 旧固件(无 helper)回退 sda3 引导文件
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null
# [bin-preflight] 框架解压 ipk 时把 tar 错误静默了(2>/dev/null 且不查退出码),
# 磁盘不足时小文件解压成功、末尾的 bins/ 失败, 安装却显示成功 —— 后果是插件页
# 能打开但一启动就 "No such file or directory", 极难排查。这里装完立即自检。
if [ ! -s "$INSTALL_DIR/bins/runhooks-x86_64" ]; then
	echo "runhooks 安装异常: 引擎二进制缺失或为空($INSTALL_DIR/bins/runhooks-x86_64)"
	echo "  已解压出来的文件: $(ls -la $INSTALL_DIR/ 2>/dev/null | tr '\n' ' ')"
	echo "  最可能原因是插件存储分区空间不足, 请清理后重新安装"
	df -h 2>/dev/null | head -20
fi
install()
{
	# [lan1-bind] 默认只绑 lan1: 非 lan1 入站(含 WAN)对这些端口一律 DROP
	__lbd="${INSTALL_DIR:-$(cd "$(dirname "$0")" && pwd)}"
	[ -f "$__lbd/script/plugin_lan_bind.sh" ] && . "$__lbd/script/plugin_lan_bind.sh" && lan_guard_all >/dev/null 2>&1

	# 安装类型: new 新装 / upgrade 保留配置更新 / reinstall 不保留配置更新 / boot 开机
	# (框架每次开机对每个已装插件跑 install.sh boot, 见 init_plugins.sh boot())
	type=$1
	rm -rf /usr/ikuai/www/plugins/$PLUGIN_NAME
	ln -sf $INSTALL_DIR/html /usr/ikuai/www/plugins/$PLUGIN_NAME
	ln -sf $INSTALL_DIR/script/service.sh /usr/ikuai/function/plugin_$PLUGIN_NAME
	ln -sf ./install.sh $INSTALL_DIR/uninstall.sh
	if [ "$type" = "new" -o "$type" = "reinstall" ]; then
		mkdir -p $EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME
	fi
	# [stale-proc-fix] 升级(upgrade/new/reinstall)时框架已把新二进制拷到磁盘, 但**旧引擎
	# 进程还在跑旧 inode**(Linux 删运行中文件不影响已加载的进程)——service.sh 的 start()
	# 见到活 PID 直接 return 0, 于是新二进制要到重启才生效。用户视角: "升级成功了但
	# 功能没变化"(2026-11-17 实测: 1.0.39 的断点全匹配修复装完后仍不生效, 重启引擎才好)。
	# 修法: 升级类安装前先探活, 在跑就停+起(不在跑则保持停止, 尊重用户关掉引擎的状态)。
	if [ "$type" = "new" -o "$type" = "upgrade" -o "$type" = "reinstall" ]; then
		local __svc=/usr/ikuai/function/plugin_$PLUGIN_NAME
		if [ -x "$__svc" ] && "$__svc" show TYPE=data 2>/dev/null | grep -q '"status":1'; then
			debug "检测到引擎在运行, 升级后重启以加载新二进制"
			"$__svc" stop >/dev/null 2>&1
			sleep 1
			"$__svc" start >/dev/null 2>&1 || true
		fi
	fi
	debug "runhooks 插件就绪(类型: ${type:-boot})"
	# [v1.1.37] 升级后引擎必须回到运行态。upgrade_online 会先停旧引擎再解包,
	# 等 install.sh 跑到这里时 status 已经是 0, 上面「检测到引擎在运行」分支根本不触发;
	# 而 autostart=0 时下面也没有启动动作 —— 结果每次升级完引擎都是停的,
	# /plugin_proxy 502, 运维工具箱(含使用说明里的 CA 指南)整个进不去。
	# 契约: new/upgrade/reinstall 后无条件 start(autostart 只管开机自启, 不管运行态);
	# start() 自带 __alive 幂等, 上面已经起过也不会重复拉起。
	if [ "$type" = "new" -o "$type" = "upgrade" -o "$type" = "reinstall" ]; then
		/usr/ikuai/function/plugin_$PLUGIN_NAME start >/dev/null 2>&1 || true
	fi
	# 开机自启: 用户在页面开过"开机自启"才在 boot 分支拉引擎(与 lucky 等同构)。
	# [exit-code-fix] 原来写成 `[ -f ... ] && ... start` 收尾, 新装时 autostart 文件
	# 不存在 → `[ -f ]` 返回 1 → && 短路 → install() 返回 1 → 框架判定"安装失败"。
	# 但文件和软链接早已建好, 重进页面显示已安装 —— 就是用户遇到的
	# "第一次安装提示失败, 重新进入又显示成功"。改为 if 块 + 显式 return 0。
	if [ -f "$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME/autostart" ]; then
		/usr/ikuai/function/plugin_$PLUGIN_NAME start || true
	fi
	return 0
}
__uninstall()
{
	/usr/ikuai/function/plugin_$PLUGIN_NAME stop >/dev/null 2>&1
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
