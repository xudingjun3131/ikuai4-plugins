#!/bin/bash /etc/ikcommon
# FakeSIP · 插件服务脚本
# 契约: 经 /usr/ikuai/function/plugin_fakesip 软链被 ikcommon 调用。
# 管理口只绑回环(新固件) / 直连(旧固件), 端口文件供 OpenResty 同源代理转发。
PLUGIN_NAME="fakesip"
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null

# [self-locate] 框架经软链调用, $0 可能是软链路径; 解析后回推插件目录
__slf="$0"
if [ -L "$__slf" ]; then
    __t=$(readlink "$__slf" 2>/dev/null)
    if [ -n "$__t" ]; then
        case "$__t" in
            /*) __slf="$__t" ;;
            *) __slf="$(dirname "$0")/$__t" ;;
        esac
    fi
fi
[ -n "$__slf" ] || __slf="$0"
__slfdir=$(cd "$(dirname "$__slf")" 2>/dev/null && pwd)
__pdir=$(cd "$__slfdir/.." 2>/dev/null && pwd)
__idir=$(cd "$__slfdir/../.." 2>/dev/null && pwd)
if [ -f "$__pdir/bin/fakesipd" ]; then
    [ -n "$__idir" ] && [ "$__idir" != "$EXT_PLUGIN_INSTALL_DIR" ] && EXT_PLUGIN_INSTALL_DIR="$__idir"
fi
INSTALL_DIR="$__pdir"
unset __slf __t __slfdir __pdir __idir

BIN="$INSTALL_DIR/bin/fakesipd"
[ -f "$BIN" ] || BIN="$EXT_PLUGIN_INSTALL_DIR/$PLUGIN_NAME/bin/fakesipd"
[ -n "$EXT_PLUGIN_CONFIG_DIR" ] || EXT_PLUGIN_CONFIG_DIR="$INSTALL_DIR/../.fakesip_config"
DATA_DIR="$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME"
[ -n "$EXT_PLUGIN_LOG_DIR" ] || EXT_PLUGIN_LOG_DIR="$DATA_DIR"
PIDFILE="$DATA_DIR/fakesipd.pid"
LOGFILE="$EXT_PLUGIN_LOG_DIR/$PLUGIN_NAME.log"
CONFIG="$DATA_DIR/config.json"
API_PORT=19092
PORTS_CONF="$DATA_DIR/ports.conf"
[ -f "$PORTS_CONF" ] && . "$PORTS_CONF"
PP_PORT_FILE=/tmp/iktmp/plugin_web/$PLUGIN_NAME

mkdir -p "$DATA_DIR" "$(dirname "$PP_PORT_FILE")" 2>/dev/null

__web_bind_addr()
{
    local __bd
    __bd=$(grep '^BUILD_DATE=' /etc/release 2>/dev/null | cut -d= -f2)
    case "$__bd" in ''|*[!0-9]*) echo 0.0.0.0; return ;; esac
    if [ "$__bd" -ge 202611181800 ]; then echo 127.0.0.1; else echo 0.0.0.0; fi
}

__write_port_file()
{
    mkdir -p "$(dirname "$PP_PORT_FILE")" 2>/dev/null
    echo "$API_PORT" > "$PP_PORT_FILE" 2>/dev/null
}

__alive() { [ -f "$PIDFILE" ] && kill -0 "$(cat "$PIDFILE" 2>/dev/null)" 2>/dev/null; }

__bin_check()
{
    if [ ! -f "$BIN" ] || [ ! -x "$BIN" ]; then
        echo "引擎二进制缺失或不可执行: $BIN (argv0=$0)" >&1
        return 1
    fi
    return 0
}

start()
{
    __bin_check || return 1
    if __alive; then __write_port_file; return 0; fi
    local __web_bind
    __web_bind=$(__web_bind_addr)
    "$BIN" -api "$__web_bind:$API_PORT" -config "$CONFIG" -data-dir "$DATA_DIR" \
        -port-file "$PP_PORT_FILE" >>"$LOGFILE" 2>&1 </dev/null &
    echo $! > "$PIDFILE"
    __write_port_file
    local i=0
    while [ $i -lt 25 ]; do
        __alive && break
        i=$((i+1)); sleep 0.2
    done
    if ! __alive; then
        echo "引擎启动失败: 进程未存活, 详见 $LOGFILE" >&1
        rm -f "$PP_PORT_FILE"
        return 1
    fi
    return 0
}

stop()
{
    rm -f "$PP_PORT_FILE"
    [ -f "$PIDFILE" ] && kill "$(cat "$PIDFILE" 2>/dev/null)" 2>/dev/null
    local i=0
    while [ $i -lt 25 ] && __alive; do i=$((i+1)); sleep 0.2; done
    __alive && kill -9 "$(cat "$PIDFILE" 2>/dev/null)" 2>/dev/null
    rm -f "$PIDFILE"
    return 0
}

restart() { stop; start; }
reload() { [ -f "$PIDFILE" ] && kill -HUP "$(cat "$PIDFILE" 2>/dev/null)" 2>/dev/null; return 0; }

set_auto_start()
{
    local on="${enabled:-${autostart:-0}}"
    if [ "$on" = "1" ] || [ "$on" = "true" ]; then
        echo 1 > "$DATA_DIR/autostart"
    else
        rm -f "$DATA_DIR/autostart"
    fi
    return 0
}

set_ports()
{
    [ -n "$apiPort" ] && API_PORT="$apiPort"
    printf 'API_PORT=%s\n' "$API_PORT" > "$PORTS_CONF"
    restart
    return 0
}

__json_escape() { printf '%s' "$1" | tr -d '\n\r' | sed 's/\\/_/g; s/"/_/g'; }

__show_data()
{
    local status=0 autostart=0 version="unknown" st
    # [BUG-2] 端口文件在 RAM 盘会被清理, 引擎存活时每次 show 重建
    if __alive; then __write_port_file; fi
    __alive && status=1
    [ -f "$DATA_DIR/autostart" ] && autostart=1
    version=$("$BIN" -version 2>/dev/null | head -1)
    [ -z "$version" ] && version="unknown"
    st=$(wget -q -O - -T2 "http://127.0.0.1:$API_PORT/api/status" 2>/dev/null)
    [ -z "$st" ] && st="{\"running\":false,\"last_error\":\"engine api unreachable\"}"
    local v
    v=$(__json_escape "$version")
    __json_result__="{\"status\":$status,\"autostart\":$autostart,\"apiPort\":$API_PORT,\"version\":\"$v\",\"detail\":$st}"
    return 0
}

show() { Show __json_result__; }
