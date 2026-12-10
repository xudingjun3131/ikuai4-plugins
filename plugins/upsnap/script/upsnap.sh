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
	local __lan_ip=$(lan_bind_addr)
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
