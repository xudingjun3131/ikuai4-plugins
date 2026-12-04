#!/bin/bash /etc/ikcommon
PLUGIN_NAME="fakesip"
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null

__slf="${BASH_SOURCE[0]:-$0}"
if [ -L "$__slf" ]; then
    __t=$(readlink "$__slf" 2>/dev/null)
    case "$__t" in
        /*) __slf="$__t" ;;
        *) __slf="$(dirname "${BASH_SOURCE[0]:-$0}")/$__t" ;;
    esac
fi
__slfdir=$(cd "$(dirname "$__slf")" 2>/dev/null && pwd)
__pdir=$(cd "$__slfdir/.." 2>/dev/null && pwd)
__idir=$(cd "$__slfdir/../.." 2>/dev/null && pwd)
if [ -f "$__pdir/bin/fakesipd" ] && [ -n "$__idir" ] && [ "$__idir" != "/" ]; then
    EXT_PLUGIN_INSTALL_DIR="$__idir"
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
mkdir -p "$DATA_DIR" "$(dirname "$PP_PORT_FILE")" "$(dirname "$LOGFILE")" 2>/dev/null

__pid() {
    local p
    p=$(cat "$PIDFILE" 2>/dev/null)
    case "$p" in ''|*[!0-9]*) return 1 ;; esac
    printf '%s\n' "$p"
}

__alive() {
    local p exe
    p=$(__pid) || return 1
    [ -d "/proc/$p" ] || return 1
    exe=$(readlink "/proc/$p/exe" 2>/dev/null) || return 1
    [ "$exe" = "$BIN" ] || [ "$exe" = "$BIN (deleted)" ]
}

__health() {
    wget -q -O - -T1 "http://127.0.0.1:$API_PORT/api/health" 2>/dev/null | grep -q '"ok":true'
}

__write_port_file() {
    mkdir -p "$(dirname "$PP_PORT_FILE")" 2>/dev/null
    echo "$API_PORT" > "$PP_PORT_FILE" 2>/dev/null
}

__bin_check() {
    if [ ! -f "$BIN" ] || [ ! -x "$BIN" ]; then
        echo "引擎二进制缺失或不可执行: $BIN" >&2
        return 1
    fi
    return 0
}

start() {
    __bin_check || return 1
    if __alive; then
        if __health; then
            __write_port_file
            return 0
        fi
        echo "引擎进程存在但健康检查失败: $(__pid)" >&2
        return 1
    fi
    rm -f "$PIDFILE" "$PP_PORT_FILE"
    start-stop-daemon -S -x "$BIN" -b -m -p "$PIDFILE" -- \
        -api "127.0.0.1:$API_PORT" -config "$CONFIG" -data-dir "$DATA_DIR" -port-file "$PP_PORT_FILE" \
        >>"$LOGFILE" 2>&1 </dev/null || return 1
    local i=0
    while [ $i -lt 50 ]; do
        if __alive && __health; then
            __write_port_file
            return 0
        fi
        __alive || break
        i=$((i+1))
        sleep 0.2
    done
    echo "引擎启动失败，最近日志：" >&2
    tail -n 20 "$LOGFILE" >&2 2>/dev/null
    stop
    return 1
}

stop() {
    rm -f "$PP_PORT_FILE"
    if __alive; then
        kill "$(__pid)" 2>/dev/null
        local i=0
        while [ $i -lt 25 ] && __alive; do
            i=$((i+1))
            sleep 0.2
        done
        if __alive; then
            kill -9 "$(__pid)" 2>/dev/null
        fi
    fi
    rm -f "$PIDFILE"
    return 0
}

restart() {
    stop
    start
}

reload() {
    __alive || return 1
    kill -HUP "$(__pid)" 2>/dev/null
}

set_auto_start() {
    local on="${enabled:-${autostart:-0}}"
    if [ "$on" = "1" ] || [ "$on" = "true" ]; then
        echo 1 > "$DATA_DIR/autostart"
    else
        rm -f "$DATA_DIR/autostart"
    fi
    return 0
}

set_ports() {
    case "$apiPort" in ''|*[!0-9]*) echo "API 端口必须是数字" >&2; return 1 ;; esac
    if [ "$apiPort" -lt 1024 ] || [ "$apiPort" -gt 65535 ]; then
        echo "API 端口必须在 1024..65535" >&2
        return 1
    fi
    API_PORT="$apiPort"
    printf 'API_PORT=%s\n' "$API_PORT" > "$PORTS_CONF"
    . "$PORTS_CONF"
    restart
}

__json_escape() { printf '%s' "$1" | tr -d '\n\r' | sed 's/\\/_/g; s/"/_/g'; }

__show_data() {
    local status=0 autostart=0 version="unknown" st
    if __alive; then
        status=1
        __health && __write_port_file
    fi
    [ -f "$DATA_DIR/autostart" ] && autostart=1
    version=$("$BIN" -version 2>/dev/null | head -1)
    [ -z "$version" ] && version="unknown"
    st=$(wget -q -O - -T2 "http://127.0.0.1:$API_PORT/api/status" 2>/dev/null)
    [ -z "$st" ] && st="{\"running\":false,\"last_error\":\"engine api unreachable\"}"
    version=$(__json_escape "$version")
    __json_result__="{\"status\":$status,\"autostart\":$autostart,\"apiPort\":$API_PORT,\"version\":\"$version\",\"detail\":$st}"
    return 0
}

show() { Show __json_result__; }
