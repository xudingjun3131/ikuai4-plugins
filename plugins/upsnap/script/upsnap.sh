#!/bin/bash /etc/ikcommon
__src="${BASH_SOURCE[0]:-$0}"; __slf="$(readlink -f "$__src")"
. "$(cd "$(dirname "$__slf")" && pwd)/plugin_lan_bind.sh" || { echo "plugin_lan_bind.sh 加载失败(软链自定位): $(dirname "$__slf")" >&1; __lan_bind_unavailable=1; }
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null
PLUGIN_NAME=upsnap
BIN_DIR="$(cd "$(dirname "$__slf")/.." && pwd)/bins"
CONF_DIR=$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME
mkdir -p "$CONF_DIR"
chmod +x $BIN_DIR/* 2>/dev/null
export XDG_CONFIG_HOME=$CONF_DIR
export UPSNAP_DEFAULT_LOCALE=zh
# [引入适配] serve 绑定地址从 0.0.0.0 改为 lan1 网卡 IP(lan_bind_addr), 配置目录改存数据卷。

start(){
	if killall -q -0 upsnap 2>/dev/null; then return; fi
	# [bug-fix] helper 未加载成功时 lan_bind_addr 未定义, 绑定地址退化为空(可能 0.0.0.0 通配)。
	# 安全失败: helper 缺失或取不到 lan1 地址就不启动, 绝不绑 0.0.0.0。
	if ! type lan_bind_addr >/dev/null 2>&1; then
		echo "lan_bind_addr 未定义(helper 未加载), 安全失败不启动(不绑 0.0.0.0)" >&2; return 1
	fi
	local __lan_ip=$(lan_bind_addr)
	[ -z "$__lan_ip" ] && { echo "取不到 lan1 网卡地址, 安全失败不启动(不绑 0.0.0.0)" >&2; return 1; }
	$BIN_DIR/upsnap serve --http=$__lan_ip:8090 --dir "$CONF_DIR" >>$EXT_PLUGIN_LOG_DIR/$PLUGIN_NAME.log 2>&1 &
}
stop(){ killall upsnap 2>/dev/null; }

__show_status(){
	local status=0
	killall -q -0 upsnap 2>/dev/null && status=1
	json_append __json_result__ status:int
}
show(){ Show __json_result__; }

case "$1" in
	start) start ;;
	stop) stop ;;
esac
