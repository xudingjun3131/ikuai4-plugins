#!/bin/bash /etc/ikcommon
__src="${BASH_SOURCE[0]:-$0}"; __slf="$(readlink -f "$__src")"
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null
PLUGIN_NAME=ddnstod
BIN_DIR="$(cd "$(dirname "$__slf")/.." && pwd)/bins"
CONF_DIR=$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME
mkdir -p "$CONF_DIR"
chmod +x $BIN_DIR/* 2>/dev/null
# [引入适配] token 配置落数据卷(原 /etc/mnt/ddnstod/toke), 配置目录改存数据卷。

start(){
	[ -f "$CONF_DIR/toke" ] || return
	local toke=$(cat "$CONF_DIR/toke")
	[ -z "$toke" ] && return
	local id=$(cat /sys/class/dmi/id/product_uuid 2>/dev/null || cat /etc/machine-id 2>/dev/null)
	if killall -q -0 ddnstod 2>/dev/null; then return; fi
	$BIN_DIR/ddnstod -u "$toke" -x "$id" >>$EXT_PLUGIN_LOG_DIR/$PLUGIN_NAME.log 2>&1 &
}
stop(){ killall ddnstod 2>/dev/null; }

update_config(){
	[ -n "$toke" ] && echo "$toke" >"$CONF_DIR/toke"
	killall -q -0 ddnstod 2>/dev/null && killall ddnstod
	start
}

__show_status(){
	local status=0
	killall -q -0 ddnstod 2>/dev/null && status=1
	json_append __json_result__ status:int
}
show(){ Show __json_result__; }

case "$1" in
	start) start ;;
	stop) stop ;;
esac
