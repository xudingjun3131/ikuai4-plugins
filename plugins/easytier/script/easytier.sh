#!/bin/bash /etc/ikcommon
__src="${BASH_SOURCE[0]:-$0}"; __slf="$(readlink -f "$__src")"
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null
PLUGIN_NAME=easytier
BIN_DIR="$(cd "$(dirname "$__slf")/.." && pwd)/bins"
CORE=$BIN_DIR/easytier-core
CLI=$BIN_DIR/easytier-cli
CONF_DIR=$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME
mkdir -p "$CONF_DIR"
chmod +x $BIN_DIR/* 2>/dev/null
# [引入适配] 剥离 Naixi genuine activate 授权检查; 配置目录改存数据卷(原 /etc/mnt/ikuai/easytier)。

start(){
	if killall -q -0 easytier-core 2>/dev/null; then return; fi
	if [ -f "$CONF_DIR/easytier.yaml" ]; then
		$CORE -c "$CONF_DIR/easytier.yaml" >>$EXT_PLUGIN_LOG_DIR/$PLUGIN_NAME.log 2>&1 &
	elif [ -f "$CONF_DIR/easytier.usr" ]; then
		local usrname=$(cat "$CONF_DIR/easytier.usr")
		if [ -f "$CONF_DIR/easytier.ser" ]; then
			local server=$(cat "$CONF_DIR/easytier.ser")
			$CORE --config-server udp://$server:22020/$usrname >>$EXT_PLUGIN_LOG_DIR/$PLUGIN_NAME.log 2>&1 &
		else
			$CORE --config-server $usrname >>$EXT_PLUGIN_LOG_DIR/$PLUGIN_NAME.log 2>&1 &
		fi
	fi
}
stop(){ killall easytier-core 2>/dev/null; }

update_config(){
	[ -n "$token" ] && { echo "$token" >"$CONF_DIR/easytier.usr"; rm -f "$CONF_DIR/easytier.yaml"; }
	if [ -n "$server" ]; then echo "$server" >"$CONF_DIR/easytier.ser"; else rm -f "$CONF_DIR/easytier.ser"; fi
	killall -q -0 easytier-core 2>/dev/null && killall easytier-core
	start
}

__show_status(){
	local status=0
	killall -q -0 easytier-core 2>/dev/null && status=1
	[ -f "$CONF_DIR/easytier.usr" ] && token=$(cat "$CONF_DIR/easytier.usr")
	json_append __json_result__ status:int
	json_append __json_result__ token:str
}
show(){ Show __json_result__; }

case "$1" in
	start) start ;;
	stop) stop ;;
esac
