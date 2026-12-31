#!/bin/bash /etc/ikcommon
PLUGIN_NAME="fakehttp"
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
INSTALL_DIR=$(cd "$__slfdir/.." 2>/dev/null && pwd)
unset __slf __t __slfdir

BIN="$INSTALL_DIR/bin/fakehttp"
[ -f "$BIN" ] || BIN="$EXT_PLUGIN_INSTALL_DIR/$PLUGIN_NAME/bin/fakehttp"
[ -n "$EXT_PLUGIN_CONFIG_DIR" ] || EXT_PLUGIN_CONFIG_DIR="$INSTALL_DIR/../.fakehttp_config"
DATA_DIR="$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME"
[ -n "$EXT_PLUGIN_LOG_DIR" ] || EXT_PLUGIN_LOG_DIR="$DATA_DIR"
PIDFILE="$DATA_DIR/fakehttp.pid"
LOGFILE="$EXT_PLUGIN_LOG_DIR/$PLUGIN_NAME.log"
CONFIG="$DATA_DIR/config"
NFT_KO_DIR="/lib/modules/5.10.194/nft"
NFT_MODS="nf_tables nft_chain_nat nft_compat nft_connlimit nft_counter nft_ct nft_fib nft_fib_ipv4 nft_fib_ipv6 nft_fib_inet nft_flow_offload nft_hash nft_limit nft_log nft_masq nft_nat nft_numgen nft_objref nft_osf nft_queue nft_quota nft_redir nft_reject nft_reject_inet nft_reject_ipv4 nft_reject_ipv6 nft_socket nft_synproxy nft_tproxy nft_tunnel nft_xfrm"
mkdir -p "$DATA_DIR" "$(dirname "$LOGFILE")" 2>/dev/null

__load_nft() {
    grep -q "^nf_tables " /proc/modules && return 0
    local m
    for m in $NFT_MODS; do
        insmod "$NFT_KO_DIR/$m.ko" 2>/dev/null
    done
    return 0
}

__default_config() {
    cat > "$CONFIG" <<'EOF'
FAKEHTTP_HOST=www.example.com
FAKEHTTP_IFACE=
FAKEHTTP_IPV4=1
FAKEHTTP_IPV6=0
FAKEHTTP_INBOUND=1
FAKEHTTP_OUTBOUND=1
FAKEHTTP_USE_IPTABLES=0
FAKEHTTP_SKIP_FW=0
EOF
}

__read_cfg() {
    local key="$1" def="$2" val=""
    [ -f "$CONFIG" ] || __default_config
    val=$(grep -m1 "^${key}=" "$CONFIG" 2>/dev/null | cut -d= -f2-)
    printf '%s' "${val:-$def}"
}

__bin_check() {
    if [ ! -f "$BIN" ] || [ ! -x "$BIN" ]; then
        echo "FakeHTTP 引擎二进制缺失或不可执行: $BIN" >&2
        return 1
    fi
    return 0
}

__pid() {
    local p
    p=$(pidof fakehttp 2>/dev/null | awk '{print $NF}')
    [ -n "$p" ] || p=$(cat "$PIDFILE" 2>/dev/null)
    case "$p" in ''|*[!0-9]*) return 1 ;; esac
    [ -d "/proc/$p" ] || return 1
    printf '%s\n' "$p"
}

__cleanup_rules() {
    if command -v nft >/dev/null 2>&1; then
        nft delete table ip fakehttp 2>/dev/null
        nft delete table ip6 fakehttp 2>/dev/null
    fi
    if command -v iptables >/dev/null 2>&1; then
        iptables -t mangle -D FORWARD -j NFQUEUE --queue-num 512 2>/dev/null
    fi
    return 0
}

start() {
    __bin_check || return 1
    [ -f "$CONFIG" ] || __default_config

    local use_ipt host iface ipv4 ipv6 inbound outbound skipfw
    use_ipt=$(__read_cfg FAKEHTTP_USE_IPTABLES 0)
    host=$(__read_cfg FAKEHTTP_HOST www.example.com)
    iface=$(__read_cfg FAKEHTTP_IFACE "")
    ipv4=$(__read_cfg FAKEHTTP_IPV4 1)
    ipv6=$(__read_cfg FAKEHTTP_IPV6 0)
    inbound=$(__read_cfg FAKEHTTP_INBOUND 1)
    outbound=$(__read_cfg FAKEHTTP_OUTBOUND 1)
    skipfw=$(__read_cfg FAKEHTTP_SKIP_FW 0)

    if [ "$use_ipt" != "1" ]; then
        __load_nft
        [ -x /usr/sbin/nft ] || { echo "nft 命令不可用, 请升级到含 nftables 的固件或改用 iptables 模式" >&2; return 1; }
        /usr/sbin/nft --version >/dev/null 2>&1 || { echo "nft 不可用" >&2; return 1; }
    else
        command -v iptables >/dev/null 2>&1 || { echo "iptables 不可用" >&2; return 1; }
    fi

    if [ -z "$iface" ]; then
        iface=$(ip route show default 2>/dev/null | awk 'NR==1 {for(i=1;i<=NF;i++) if($i=="dev") print $(i+1)}')
    fi
    [ -z "$iface" ] && iface="eth1"

    local args="-h $host -i $iface -s"
    [ "$ipv4" = "1" ] && args="$args -4"
    [ "$ipv6" = "1" ] && args="$args -6"
    [ "$inbound" = "1" ] && args="$args -0"
    [ "$outbound" = "1" ] && args="$args -1"
    [ "$skipfw" = "1" ] && args="$args -f"
    [ "$use_ipt" = "1" ] && args="$args -z"

    local p
    p=$(__pid) && { echo "$p" > "$PIDFILE"; return 0; }
    killall -q fakehttp 2>/dev/null
    __cleanup_rules

    # [4.x web栈适配] start-stop-daemon -b 脱离 func 的 $(...) 管道, stdio 全部重定向
    # shellcheck disable=SC2086
    start-stop-daemon -S -x "$BIN" -b -- $args >>"$LOGFILE" 2>&1 </dev/null
    local i=0
    while [ "$i" -lt 20 ]; do
        p=$(__pid) && { echo "$p" > "$PIDFILE"; return 0; }
        i=$((i+1))
        sleep 0.2
    done
    echo "FakeHTTP 启动失败, 最近日志:" >&2
    tail -n 20 "$LOGFILE" >&2 2>/dev/null
    return 1
}

stop() {
    killall -q fakehttp 2>/dev/null
    local i=0
    while [ "$i" -lt 20 ] && __pid >/dev/null; do
        i=$((i+1))
        sleep 0.2
    done
    __cleanup_rules
    rm -f "$PIDFILE"
    return 0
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

set_config() {
    mkdir -p "$DATA_DIR" 2>/dev/null
    [ -f "$CONFIG" ] || __default_config
    local k v
    for k in FAKEHTTP_HOST FAKEHTTP_IFACE FAKEHTTP_IPV4 FAKEHTTP_IPV6 FAKEHTTP_INBOUND FAKEHTTP_OUTBOUND FAKEHTTP_USE_IPTABLES FAKEHTTP_SKIP_FW; do
        v=$(eval "printf '%s' \"\${$k-}\"")
        case "$v" in
            ''|*[!A-Za-z0-9._-]*) continue ;;
        esac
        sed -i "s|^${k}=.*|${k}=${v}|" "$CONFIG"
    done
    if __pid >/dev/null; then
        stop
        start
    fi
    return 0
}

__json_escape() { printf '%s' "$1" | tr -d '\n\r\t' | sed 's/\\/_/g; s/"/_/g'; }

__show_data() {
    local status=0 autostart=0 pid=0 nftver="" rules="" logtail=""
    [ -f "$DATA_DIR/autostart" ] && autostart=1
    if __pid >/dev/null; then
        pid=$(__pid)
        echo "$pid" > "$PIDFILE"
        status=1
    fi
    if [ -x /usr/sbin/nft ]; then
        __load_nft
        nftver=$(/usr/sbin/nft --version 2>&1 | tr '\n' ' ')
        rules=$(/usr/sbin/nft list table ip fakehttp 2>/dev/null | tr '\n' '~')
    fi
    [ -f "$LOGFILE" ] && logtail=$(tail -n 20 "$LOGFILE" 2>/dev/null)
    nftver=$(__json_escape "$nftver")
    rules=$(__json_escape "$rules")
    logtail=$(__json_escape "$logtail")
    __json_result__="{\"status\":$status,\"autostart\":$autostart,\"pid\":$pid,\"host\":\"$(__read_cfg FAKEHTTP_HOST www.example.com)\",\"iface\":\"$(__read_cfg FAKEHTTP_IFACE '')\",\"ipv4\":\"$(__read_cfg FAKEHTTP_IPV4 1)\",\"ipv6\":\"$(__read_cfg FAKEHTTP_IPV6 0)\",\"inbound\":\"$(__read_cfg FAKEHTTP_INBOUND 1)\",\"outbound\":\"$(__read_cfg FAKEHTTP_OUTBOUND 1)\",\"use_iptables\":\"$(__read_cfg FAKEHTTP_USE_IPTABLES 0)\",\"nftver\":\"$nftver\",\"rules\":\"$rules\",\"log\":\"$logtail\"}"
    return 0
}

show() { Show __json_result__; }
