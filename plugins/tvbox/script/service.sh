#!/bin/bash /etc/ikcommon
PLUGIN_NAME="tvbox"
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null

__src="${BASH_SOURCE[0]:-$0}"; __slf="$__src"
if [ -L "$__slf" ]; then
    __t=$(readlink "$__slf" 2>/dev/null)
    case "$__t" in
        /*) __slf="$__t" ;;
        *)  __slf="$(dirname "$__src")/$__t" ;;
    esac
fi
__slfdir=$(cd "$(dirname "$__slf")" 2>/dev/null && pwd)
__pdir=$(cd "$__slfdir/.." 2>/dev/null && pwd)
__idir=$(cd "$__slfdir/../.." 2>/dev/null && pwd)
if [ -n "$__pdir" ] && [ -f "$__pdir/bin/tvboxd" ] && [ -n "$__idir" ] && [ "$__idir" != "/" ]; then
    EXT_PLUGIN_INSTALL_DIR="$__idir"
fi
INSTALL_DIR="$__pdir"
# 统一的默认只绑 lan1 helper（取不到地址则回退 127.0.0.1）
. "$__slfdir/plugin_lan_bind.sh" 2>/dev/null
unset __src __slf __t __slfdir __pdir __idir

BIN="$INSTALL_DIR/bin/tvboxd"
[ -f "$BIN" ] || BIN="$EXT_PLUGIN_INSTALL_DIR/$PLUGIN_NAME/bin/tvboxd"
[ -n "$EXT_PLUGIN_CONFIG_DIR" ] || EXT_PLUGIN_CONFIG_DIR="$INSTALL_DIR/../.tvbox_config"
DATA_DIR="$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME"
[ -n "$EXT_PLUGIN_LOG_DIR" ] || EXT_PLUGIN_LOG_DIR="$DATA_DIR"
PIDFILE="$DATA_DIR/tvboxd.pid"
LOGFILE="$EXT_PLUGIN_LOG_DIR/$PLUGIN_NAME.log"
PORTS_CONF="$DATA_DIR/ports.conf"
API_PORT=19093
PP_PORT_FILE=/tmp/iktmp/plugin_web/$PLUGIN_NAME
[ -f "$PORTS_CONF" ] && . "$PORTS_CONF"
mkdir -p "$DATA_DIR" "$(dirname "$PP_PORT_FILE")" "$(dirname "$LOGFILE")" 2>/dev/null

__lan_ip() {
    local ip
    type lan_bind_addr >/dev/null 2>&1 || { echo 127.0.0.1; return; }
    ip=$(lan_bind_addr 2>/dev/null | head -1)
    case "$ip" in ''|169.254.*|0.*|255.*) ip=127.0.0.1 ;; esac
    echo "$ip"
}

__pid() {
    local p
    p=$(cat "$PIDFILE" 2>/dev/null)
    case "$p" in ''|*[!0-9]*) return 1 ;; esac
    printf '%s\n' "$p"
}

__exe_matches() {
    local target="${1% (deleted)}"
    [ "$target" = "$BIN" ] && return 0
    case "$target" in
        */tvbox/bin/tvboxd) return 0 ;;
    esac
    return 1
}

__pid_matches() {
    local p="$1" exe
    case "$p" in ''|*[!0-9]*) return 1 ;; esac
    [ -d "/proc/$p" ] || return 1
    exe=$(readlink "/proc/$p/exe" 2>/dev/null) || return 1
    __exe_matches "$exe"
}

__all_pids() {
    {
        __pid 2>/dev/null
        local exe target p
        for exe in /proc/[0-9]*/exe; do
            target=$(readlink "$exe" 2>/dev/null) || continue
            if __exe_matches "$target"; then
                p=${exe#/proc/}
                printf '%s\n' "${p%/exe}"
            fi
        done
    } | awk 'NF && !seen[$1]++'
}

__find_pid() {
    local p
    for p in $(__all_pids); do
        if __pid_matches "$p"; then
            printf '%s\n' "$p"
            return 0
        fi
    done
    return 1
}

__alive() { __find_pid >/dev/null; }

__health() {
    wget -q -O - -T1 "http://127.0.0.1:$API_PORT/api/health" 2>/dev/null | grep -q '"ok":true'
}

__write_port_file() {
    mkdir -p "$(dirname "$PP_PORT_FILE")" 2>/dev/null
    echo "$API_PORT" > "$PP_PORT_FILE" 2>/dev/null
}

__bin_check() {
    if [ ! -f "$BIN" ] || [ ! -x "$BIN" ]; then
        echo "引擎二进制缺失或不可执行: $BIN (self-locate argv0=$0)" >&1
        echo "$(date) __bin_check FAIL BIN=$BIN argv0=$0" >>"$LOGFILE" 2>/dev/null
        return 1
    fi
    return 0
}

start() {
    __bin_check || return 1
    local p ip
    p=$(__find_pid)
    if [ -n "$p" ]; then
        echo "$p" > "$PIDFILE"
        if __health; then
            __write_port_file
            return 0
        fi
        echo "引擎进程存在但健康检查失败: $p，详见 $LOGFILE" >&1
        return 1
    fi
    rm -f "$PIDFILE" "$PP_PORT_FILE"
    ip=$(__lan_ip)
    "$BIN" -listen-api "127.0.0.1:$API_PORT" -listen-public "$ip:$API_PORT" \
        -data-dir "$DATA_DIR" -port-file "$PP_PORT_FILE" -pid-file "$PIDFILE" \
        -log-file "$LOGFILE" >>"$LOGFILE" 2>&1 </dev/null &
    echo $! > "$PIDFILE"
    local i=0
    while [ $i -lt 50 ]; do
        if __alive && __health; then
            __write_port_file
            echo "tvboxd 已启动，TVBox 入口: http://$ip:$API_PORT/tvbox/config.json"
            return 0
        fi
        __alive || break
        i=$((i+1))
        sleep 0.2
    done
    echo "引擎启动失败，最近日志：" >&1
    tail -n 20 "$LOGFILE" >&1 2>/dev/null
    stop
    return 1
}

stop() {
    rm -f "$PP_PORT_FILE"
    local p i=0
    for p in $(__all_pids); do
        __pid_matches "$p" && kill "$p" 2>/dev/null
    done
    while [ $i -lt 25 ] && __alive; do
        i=$((i+1)); sleep 0.2
    done
    for p in $(__all_pids); do
        __pid_matches "$p" && kill -9 "$p" 2>/dev/null
    done
    rm -f "$PIDFILE"
    return 0
}

restart() {
    stop
    start
}

reload() {
    local p
    p=$(__find_pid) || return 1
    kill -HUP "$p" 2>/dev/null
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

set_port() {
    local np="${port:-${apiPort:-}}"
    case "$np" in ''|*[!0-9]*) echo "端口必须是数字" >&1; return 1 ;; esac
    if [ "$np" -lt 1024 ] || [ "$np" -gt 65535 ]; then
        echo "端口必须在 1024..65535" >&1; return 1
    fi
    API_PORT="$np"
    printf 'API_PORT=%s\n' "$API_PORT" > "$PORTS_CONF"
    . "$PORTS_CONF"
    restart
}

__json_escape() { printf '%s' "$1" | tr -d '\n\r' | sed 's/\\/_/g; s/"/_/g'; }

__show_data() {
    local status=0 autostart=0 version="unknown" p pid=0 st ip bootlog="" lan=""
    p=$(__find_pid)
    if [ -n "$p" ]; then
        pid="$p"; status=1
        echo "$p" > "$PIDFILE"
        __health && __write_port_file
    fi
    [ -f "$DATA_DIR/autostart" ] && autostart=1
    version=$("$BIN" -version 2>/dev/null | head -1)
    [ -z "$version" ] && version="unknown"
    ip=$(__lan_ip)
    st=$(wget -q -O - -T2 "http://127.0.0.1:$API_PORT/api/status" 2>/dev/null)
    [ -z "$st" ] && st="{\"ok\":false,\"running\":false,\"error\":\"engine api unreachable\"}"
    if [ "$status" = "0" ] && [ -f "$LOGFILE" ]; then
        bootlog=$(tail -n 15 "$LOGFILE" 2>/dev/null)
    fi
    version=$(__json_escape "$version")
    bootlog=$(__json_escape "$bootlog")
    __json_result__="{\"status\":$status,\"autostart\":$autostart,\"apiPort\":$API_PORT,\"bindAddr\":\"$ip\",\"version\":\"$version\",\"pid\":$pid,\"startup_log\":\"$bootlog\",\"detail\":$st}"
    return 0
}

# 固件 Show 会先调 __show_<TYPE>（默认 data）再输出 $__json_result__；
# 缺 __show_data 时 show 返回 "unknown TYPE (data)"，页面读不到 autostart。
show() {
    Show __json_result__
}

show_port() {
    echo "$API_PORT"
}
