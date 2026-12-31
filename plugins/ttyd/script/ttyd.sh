#!/bin/bash /etc/ikcommon
__src="${BASH_SOURCE[0]:-$0}"; __slf="$(readlink -f "$__src")"
. "$(cd "$(dirname "$__slf")" && pwd)/plugin_lan_bind.sh" || { echo "plugin_lan_bind.sh 加载失败(软链自定位): $(dirname "$__slf")" >&1; __lan_bind_unavailable=1; }
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null
PLUGIN_NAME=ttyd
BIN_DIR="$(cd "$(dirname "$__slf")/.." && pwd)/bins"
CONF_DIR=$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME
mkdir -p "$CONF_DIR"
chmod +x $BIN_DIR/* 2>/dev/null
# [安全红线修复] 原包 `ttyd -c admin:ttyd -i 0.0.0.0 /bin/bash`(root shell 绑全网 + 硬编码口令)。
# 改为: 绑 lan1 网卡 IP(lan_bind_addr) + basic auth 口令从配置读(不硬编码), 首次生成随机口令。

start(){
	if killall -q -0 ttyd 2>/dev/null; then return; fi
	# [bug-fix] helper 未加载成功时 lan_bind_addr 未定义, 绑定地址退化为空(可能 0.0.0.0 通配 root shell)。
	# 安全失败: helper 缺失或取不到 lan1 地址就不启动, 绝不绑 0.0.0.0。
	if ! type lan_bind_addr >/dev/null 2>&1; then
		echo "lan_bind_addr 未定义(helper 未加载), 安全失败不启动(不绑 0.0.0.0)" >&2; return 1
	fi
	local __lan_ip=$(lan_bind_addr)
	[ -z "$__lan_ip" ] && { echo "取不到 lan1 网卡地址, 安全失败不启动(不绑 0.0.0.0)" >&2; return 1; }
	[ -f "$CONF_DIR/credential" ] || echo "admin:$(head -c 12 /dev/urandom | base64 | tr -dc 'a-zA-Z0-9' | head -c 16)" >"$CONF_DIR/credential"
	local cred=$(cat "$CONF_DIR/credential")
	$BIN_DIR/ttyd -c "$cred" -p 2222 -i "$__lan_ip" /bin/bash >>$EXT_PLUGIN_LOG_DIR/$PLUGIN_NAME.log 2>&1 &
}
stop(){ killall ttyd 2>/dev/null; }

__show_status(){
	local status=0
	killall -q -0 ttyd 2>/dev/null && status=1
	json_append __json_result__ status:int
	# [credential-display] 返回数据卷里的真实随机口令, 供插件页显示(管理员需用此登录 ttyd)。
	# json_append 的值从同名变量读(参考 adguard runningTime:str), 不从参数传 —— 须先赋值变量 credential。
	# 含冒号值 admin:xxxx 会被正确序列化(json_append 只解析参数 credential:str 的冒号, 不动变量值内的冒号)。
	if [ -f "$CONF_DIR/credential" ]; then
		credential="$(cat "$CONF_DIR/credential")"
		json_append __json_result__ credential:str
	fi
}
show(){ Show __json_result__; }

case "$1" in
	start) start ;;
	stop) stop ;;
esac
