#!/bin/bash /etc/ikcommon
# Tailcat independent plugin: no tailscaled, no Tailscale control plane.
__src="${BASH_SOURCE[0]:-$0}"; __slf="$(readlink -f "$__src")"
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null
PLUGIN_NAME=tailcat
PLUGIN_DIR="$(cd "$(dirname "$__slf")/.." && pwd)"
if [ -x "$PLUGIN_DIR/bin/tailcat" ]; then BIN="$PLUGIN_DIR/bin/tailcat"; else BIN="$PLUGIN_DIR/bins/tailcat-x86_64"; fi
CONF_DIR="$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME"
RUN_DIR="$CONF_DIR/run"
LOG_DIR="$CONF_DIR/logs"
export XDG_CONFIG_HOME="$CONF_DIR/xdg"
VERSION=0.8.0.1
UPSTREAM_VERSION=0.8.0
mkdir -p "$RUN_DIR" "$LOG_DIR" "$XDG_CONFIG_HOME"
chmod 700 "$CONF_DIR" "$RUN_DIR" "$LOG_DIR" "$XDG_CONFIG_HOME" 2>/dev/null
[ -x "$BIN" ] || chmod +x "$BIN" 2>/dev/null

__trim() { printf '%s' "$1" | tr -d '\r\n' | sed 's/^[[:space:]]*//;s/[[:space:]]*$//'; }
__valid_key() { [[ "$1" =~ ^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$ ]] || [ "$1" = new ]; }
__port() { [[ "$1" =~ ^[0-9]{1,5}$ ]] || return 1; local p=$((10#$1)); ((p>=1 && p<=65535)); }
__local_port() { [[ "$1" =~ ^[0-9]{1,5}$ ]] || return 1; local p=$((10#$1)); ((p<=65535)); }
__ipv4() {
    local ip="$1" part; local -a parts
    IFS='.' read -r -a parts <<< "$ip"; [ "${#parts[@]}" = 4 ] || return 1
    for part in "${parts[@]}"; do
        [[ "$part" =~ ^[0-9]{1,3}$ ]] || return 1
        [ "$part" = "${part#0}" ] || [ "$part" = 0 ] || return 1
        ((10#$part<=255)) || return 1
    done
}
__valid_service_token() {
    local tok="$1" left right ip
    case "$tok" in all|exit-node|perf) return 0;; esac
    __port "$tok" && return 0
    if [[ "$tok" =~ ^([0-9]+)-([0-9]+)$ ]]; then
        left="${BASH_REMATCH[1]}"; right="${BASH_REMATCH[2]}"
        __port "$left" && __port "$right" && ((10#$left<=10#$right)); return
    fi
    if [[ "$tok" =~ ^([0-9]+):([0-9]+)$ ]]; then
        left="${BASH_REMATCH[1]}"; right="${BASH_REMATCH[2]}"
        __port "$left" && __port "$right"; return
    fi
    if [[ "$tok" =~ ^([0-9]+):([0-9.]+):([0-9]+)$ ]]; then
        left="${BASH_REMATCH[1]}"; ip="${BASH_REMATCH[2]}"; right="${BASH_REMATCH[3]}"
        __port "$left" && __ipv4 "$ip" && __port "$right"; return
    fi
    return 1
}
__valid_services() {
    local s="$1" tok; local -a toks
    [ -n "$s" ] && [ ${#s} -le 512 ] || return 1
    IFS=',' read -r -a toks <<< "$s"
    for tok in "${toks[@]}"; do __valid_service_token "$tok" || return 1; done
}
__valid_allow() {
    local a="$1" tok; local -a toks
    [ -z "$a" ] && return 0
    [ ${#a} -le 2048 ] || return 1
    IFS=',' read -r -a toks <<< "$a"
    for tok in "${toks[@]}"; do [[ "$tok" =~ ^nodekey:[0-9a-f]{64}$ ]] || return 1; done
}
__valid_addr() { [[ "$1" =~ ^tc[A-Za-z0-9_-]{10,2046}$ ]]; }
__valid_mappings() {
    local m="$1" tok local_port remote_port ip; local -a toks
    [ -n "$m" ] && [ ${#m} -le 512 ] || return 1
    IFS=',' read -r -a toks <<< "$m"
    for tok in "${toks[@]}"; do
        if [[ "$tok" =~ ^[0-9]+$ ]]; then __port "$tok" || return 1
        elif [[ "$tok" =~ ^([0-9]+):([0-9]+)$ ]]; then
            local_port="${BASH_REMATCH[1]}"; remote_port="${BASH_REMATCH[2]}"
            __local_port "$local_port" && __port "$remote_port" || return 1
        elif [[ "$tok" =~ ^([0-9]+):([0-9.]+):([0-9]+)$ ]]; then
            local_port="${BASH_REMATCH[1]}"; ip="${BASH_REMATCH[2]}"; remote_port="${BASH_REMATCH[3]}"
            __local_port "$local_port" && __ipv4 "$ip" && __port "$remote_port" || return 1
        else return 1; fi
    done
}
__pid_matches() {
    local pid="$1" exe want
    [[ "$pid" =~ ^[0-9]+$ ]] || return 1
    kill -0 "$pid" 2>/dev/null || return 1
    exe="$(readlink "/proc/$pid/exe" 2>/dev/null)"; want="$(readlink -f "$BIN" 2>/dev/null)"
    [ -n "$want" ] && { [ "$exe" = "$want" ] || [ "$exe" = "$want (deleted)" ]; }
}
__running() {
    local pf="$1" pid
    [ -f "$pf" ] || return 1
    pid="$(cat "$pf" 2>/dev/null)"
    __pid_matches "$pid"
}
__stop_pid() {
    local pf="$1" pid i
    [ -f "$pf" ] || return 0
    pid="$(cat "$pf" 2>/dev/null)"
    if __pid_matches "$pid"; then
        kill "$pid" 2>/dev/null
        for i in 1 2 3 4 5 6 7 8 9 10; do __pid_matches "$pid" || break; sleep 1; done
        __pid_matches "$pid" && kill -9 "$pid" 2>/dev/null
    fi
    __pid_matches "$pid" && return 1
    rm -f "$pf"; return 0
}
__save() { local f="$1" v="$2"; printf '%s\n' "$v" >"$f.tmp" && chmod 600 "$f.tmp" && mv "$f.tmp" "$f"; }
__read() { [ -f "$1" ] && cat "$1" || printf '%s' "$2"; }
__log_tail() { [ -f "$1" ] && tail -n 20 "$1" 2>/dev/null; }
# 固件 json_append 只转义双引号；日志先压成单行并去掉反斜杠，避免破坏整个响应。
__safe_text() { printf '%s' "$1" | sed ':a;N;$!ba;s#\\#/#g;s#\r# #g;s#\t# #g;s#\n# | #g'; }
# 固件没有 timeout/nohup。同步有界等待由 Bash 自己实现，输出仍回传给 show。
__bounded() {
    local limit="$1" out="$RUN_DIR/cmd.$$.out" pid rc=0 i
    shift
    "$@" >"$out" 2>&1 </dev/null & pid=$!
    for ((i=0;i<limit;i++)); do
        if ! kill -0 "$pid" 2>/dev/null; then
            wait "$pid" || rc=$?
            cat "$out"; rm -f "$out"; return "$rc"
        fi
        sleep 1
    done
    kill "$pid" 2>/dev/null; wait "$pid" 2>/dev/null || true
    cat "$out"; rm -f "$out"; return 124
}
__result() {
    local ok="$1" message="$2"
    message="$(__safe_text "$message")"
    json_append __json_result__ ok:int message:str
}
__server_status() {
    __running "$RUN_DIR/server.pid" && serverStatus=1 || serverStatus=0
    serverAddress="$(__read "$RUN_DIR/server.addr" '')"
    services="$(__read "$CONF_DIR/server.services" '18080')"
    keyName="$(__read "$CONF_DIR/server.key" 'new')"
    allow="$(__read "$CONF_DIR/server.allow" '')"
    fullAddress="$(__read "$CONF_DIR/server.full" '0')"
    serverLog="$(__safe_text "$(__log_tail "$LOG_DIR/server.log")")"
}
__forward_status() {
    __running "$RUN_DIR/forward.pid" && forwardStatus=1 || forwardStatus=0
    forwardAddress="$(__read "$CONF_DIR/forward.address" '')"
    mappings="$(__read "$CONF_DIR/forward.mappings" '18080:8080')"
    forwardLog="$(__safe_text "$(__log_tail "$LOG_DIR/forward.log")")"
}
__key_list() {
    local f base out=""
    for f in "$XDG_CONFIG_HOME"/tailcat/keys/*.private.json; do
        [ -f "$f" ] || continue
        base="$(basename "$f" .private.json)"
        out="${out:+$out,}$base"
    done
    keys="$out"
}
__server_launch() {
    local services key allow full
    services="$(__read "$CONF_DIR/server.services" '')"
    key="$(__read "$CONF_DIR/server.key" 'new')"
    allow="$(__read "$CONF_DIR/server.allow" '')"
    full="$(__read "$CONF_DIR/server.full" '0')"
    __valid_services "$services" && __valid_key "$key" && __valid_allow "$allow" || return 1
    __running "$RUN_DIR/server.pid" && return 0
    rm -f "$RUN_DIR/server.addr"
    local args=(--key="$key" serve --log)
    [ "$full" = 1 ] && args+=(--full-address)
    [ -n "$allow" ] && args+=(--allow="$allow")
    IFS=',' read -r -a __launch_svcs <<< "$services"
    args+=("${__launch_svcs[@]}")
    TAILCAT_ADDR_FILE="$RUN_DIR/server.addr" XDG_CONFIG_HOME="$XDG_CONFIG_HOME" "$BIN" "${args[@]}" >>"$LOG_DIR/server.log" 2>&1 </dev/null &
    printf '%s\n' "$!" >"$RUN_DIR/server.pid"
    local i
    for i in $(seq 1 30); do
        if [ -s "$RUN_DIR/server.addr" ] && __running "$RUN_DIR/server.pid"; then
            sleep 1
            [ -s "$RUN_DIR/server.addr" ] && __running "$RUN_DIR/server.pid" && return 0
        fi
        __running "$RUN_DIR/server.pid" || return 1
        sleep 1
    done
    return 1
}
__forward_launch() {
    local addr maps key
    addr="$(__read "$CONF_DIR/forward.address" '')"
    maps="$(__read "$CONF_DIR/forward.mappings" '')"
    key="$(__read "$CONF_DIR/forward.key" '')"
    __valid_addr "$addr" && __valid_mappings "$maps" || return 1
    [ -z "$key" ] || __valid_key "$key" || return 1
    __running "$RUN_DIR/forward.pid" && return 0
    local args=()
    [ -n "$key" ] && args+=(--key="$key")
    args+=(forward --bind=127.0.0.1 "$addr")
    IFS=',' read -r -a __launch_maps <<< "$maps"
    args+=("${__launch_maps[@]}")
    local baseline ready i needed="${#__launch_maps[@]}"
    baseline="$(grep -c '^# forwarding 127.0.0.1:' "$LOG_DIR/forward.log" 2>/dev/null || true)"
    XDG_CONFIG_HOME="$XDG_CONFIG_HOME" "$BIN" "${args[@]}" >>"$LOG_DIR/forward.log" 2>&1 </dev/null &
    printf '%s\n' "$!" >"$RUN_DIR/forward.pid"
    for i in $(seq 1 15); do
        __running "$RUN_DIR/forward.pid" || return 1
        ready="$(grep -c '^# forwarding 127.0.0.1:' "$LOG_DIR/forward.log" 2>/dev/null || true)"
        [ $((ready-baseline)) -ge "$needed" ] && return 0
        sleep 1
    done
    return 1
}

start() {
    local rc=0
    if [ -f "$CONF_DIR/server.autostart" ]; then __server_launch || rc=1; fi
    if [ -f "$CONF_DIR/forward.autostart" ]; then __forward_launch || rc=1; fi
    return "$rc"
}
stop() {
    local rc=0
    __stop_pid "$RUN_DIR/server.pid" || rc=1; __stop_pid "$RUN_DIR/forward.pid" || rc=1
    rm -f "$CONF_DIR/server.autostart" "$CONF_DIR/forward.autostart" "$RUN_DIR/server.addr"
    return "$rc"
}
restart() {
    # 升级/重启用：撤进程但保留 autostart，确保加载新二进制。
    __stop_pid "$RUN_DIR/server.pid" || return 1
    __stop_pid "$RUN_DIR/forward.pid" || return 1
    rm -f "$RUN_DIR/server.addr"
    start
}
server_apply() {
    services="$(__trim "$services")"; key_name="$(__trim "$key_name")"; allow="$(__trim "$allow")"
    [ -n "$key_name" ] || key_name=new
    if ! __valid_services "$services"; then ok=0; message='服务列表无效；仅支持端口、端口映射、all、exit-node、perf，不开放 SSH、exec 和文件服务'; __result "$ok" "$message"; return; fi
    if ! __valid_key "$key_name"; then ok=0; message='密钥名称无效'; __result "$ok" "$message"; return; fi
    if ! __valid_allow "$allow"; then ok=0; message='客户端白名单须为逗号分隔的 nodekey'; __result "$ok" "$message"; return; fi
    [ "$full_address" = 1 ] && full=1 || full=0
    __save "$CONF_DIR/server.services" "$services"; __save "$CONF_DIR/server.key" "$key_name"; __save "$CONF_DIR/server.allow" "$allow"; __save "$CONF_DIR/server.full" "$full"
    if ! __stop_pid "$RUN_DIR/server.pid"; then ok=0; message='旧服务端进程未能停止，未覆盖 PID 文件'; __result "$ok" "$message"; return; fi
    rm -f "$RUN_DIR/server.addr"; : >>"$LOG_DIR/server.log"
    if __server_launch; then
        : >"$CONF_DIR/server.autostart"; ok=1; message='服务端已启动'
    else
        __stop_pid "$RUN_DIR/server.pid"; rm -f "$RUN_DIR/server.addr" "$CONF_DIR/server.autostart"
        ok=0; message="服务端启动失败：$(__log_tail "$LOG_DIR/server.log" | tail -n 3)"
    fi
    __result "$ok" "$message"
}
server_stop() {
    rm -f "$CONF_DIR/server.autostart" "$RUN_DIR/server.addr"
    if __stop_pid "$RUN_DIR/server.pid"; then ok=1; message='服务端已停止，开机自启已关闭'; else ok=0; message='开机自启已关闭，但旧服务端进程停止失败'; fi
    __result "$ok" "$message"
}
forward_apply() {
    address="$(__trim "$address")"; mappings="$(__trim "$mappings")"; key_name="$(__trim "$key_name")"
    if ! __valid_addr "$address"; then ok=0; message='请输入有效的 tc 开头服务端地址'; __result "$ok" "$message"; return; fi
    if ! __valid_mappings "$mappings"; then ok=0; message='端口映射无效，示例 18080:8080 或 13306:192.168.1.10:3306'; __result "$ok" "$message"; return; fi
    if [ -n "$key_name" ] && ! __valid_key "$key_name"; then ok=0; message='客户端密钥名称无效'; __result "$ok" "$message"; return; fi
    __save "$CONF_DIR/forward.address" "$address"; __save "$CONF_DIR/forward.mappings" "$mappings"; __save "$CONF_DIR/forward.key" "$key_name"
    if ! __stop_pid "$RUN_DIR/forward.pid"; then ok=0; message='旧转发进程未能停止，未覆盖 PID 文件'; __result "$ok" "$message"; return; fi
    : >>"$LOG_DIR/forward.log"
    if __forward_launch; then
        : >"$CONF_DIR/forward.autostart"; ok=1; message='端口转发已启动，仅监听 127.0.0.1'
    else
        __stop_pid "$RUN_DIR/forward.pid"; rm -f "$CONF_DIR/forward.autostart"
        ok=0; message="转发启动失败：$(__log_tail "$LOG_DIR/forward.log" | tail -n 3)"
    fi
    __result "$ok" "$message"
}
forward_stop() {
    rm -f "$CONF_DIR/forward.autostart"
    if __stop_pid "$RUN_DIR/forward.pid"; then ok=1; message='端口转发已停止，开机自启已关闭'; else ok=0; message='开机自启已关闭，但旧转发进程停止失败'; fi
    __result "$ok" "$message"
}
genkey() {
    key_name="$(__trim "$key_name")"
    if ! __valid_key "$key_name" || [ "$key_name" = new ]; then ok=0; message='密钥名称无效'; __result "$ok" "$message"; return; fi
    local args=(genkey --key="$key_name") output rc
    [ "$client" = 1 ] && args+=(--client)
    [ "$client" != 1 ] && [ "$fixed_region" = 1 ] && args+=(--fixed-region)
    output="$(__bounded 60 "$BIN" "${args[@]}" 2>&1)"; rc=$?
    keyValue="$(printf '%s\n' "$output" | tail -n 1)"
    if [ $rc -eq 0 ]; then ok=1; message='密钥已生成'; else ok=0; message="密钥生成失败：$output"; fi
    message="$(__safe_text "$message")"; keyValue="$(__safe_text "$keyValue")"
    json_append __json_result__ ok:int message:str keyValue:str
}
ping() {
    address="$(__trim "$address")"
    [ -n "$address" ] || address="$(__read "$RUN_DIR/server.addr" '')"
    if ! __valid_addr "$address"; then ok=0; message='ping 需要有效的 tc 服务端地址'; __result "$ok" "$message"; return; fi
    pingRaw="$(__bounded 25 "$BIN" ping --timeout=10s "$address" 2>&1)"; pingRc=$?
    pingOutput="$(__safe_text "$pingRaw")"
    [ $pingRc -eq 0 ] && ok=1 || ok=0
    [ $pingRc -eq 0 ] && message='ping 成功' || message='ping 失败'
    json_append __json_result__ ok:int message:str pingOutput:str pingRc:int
}
show() { Show __json_result__; }
# 带 results 的管理动作只经 show TYPE 调用；TYPE=all 绝不触发写操作。
__show_all() { __show_status; }
__show_server_apply() { server_apply; }
__show_server_stop() { server_stop; }
__show_forward_apply() { forward_apply; }
__show_forward_stop() { forward_stop; }
__show_genkey() { genkey; }
__show_ping() { ping; }
__show_status() {
    __server_status; __forward_status; __key_list
    json_append __json_result__ serverStatus:int forwardStatus:int serverAddress:str services:str keyName:str allow:str fullAddress:str forwardAddress:str mappings:str keys:str serverLog:str forwardLog:str
    version="$VERSION"; upstreamVersion="$UPSTREAM_VERSION"
    json_append __json_result__ version:str upstreamVersion:str
}
case "${1:-}" in start) start;; stop) stop;; restart) restart;; esac
