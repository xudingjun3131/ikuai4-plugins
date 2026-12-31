#!/bin/bash /etc/ikcommon
__src="${BASH_SOURCE[0]:-$0}"; __slf="$(readlink -f "$__src")"
. "$(cd "$(dirname "$__slf")" && pwd)/plugin_lan_bind.sh" || { echo "plugin_lan_bind.sh 加载失败(软链自定位): $(dirname "$__slf")" >&1; __lan_bind_unavailable=1; }
	__lan_ip=$(lan_bind_addr)
	# [no-unknown-cmd] 取不到地址时不在此 return(否则整个 func 未注册 → 框架报 unknown command)。
	# 仅标记启动禁用, start 判空安全失败; show/status/stop 等函数正常注册可用。
	[ -z "$__lan_ip" ] && __lan_bind_unavailable=1
# NetFence 一体化防火墙 · 插件服务脚本
# 契约: 经 /usr/ikuai/function/plugin_netfence 软链被 ikcommon 调用;
# 动作函数由框架的 Command 分发, 参数以局部变量形式注入。
# 所有配置/日志/列表落存储卷 $EXT_PLUGIN_CONFIG_DIR/netfence, 不落 sda3。
PLUGIN_NAME="netfence"
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null

# [self-locate] v1.0.1 真机 P1 修复(测试报告 TEST-REPORT-2026-11-20-netfence):
# 框架是经 /usr/ikuai/function/plugin_netfence 软链调用本脚本的, $0 是软链路径。
# 旧版直接用 dirname "$0" -> INSTALL_DIR 落到 /usr/ikuai/function, BIN 指向不存在的
# /usr/ikuai/bin/netfenced -> start 的 __bin_check 失败返回 1(响应空)、show 读不到
# 版本回 unknown、按钮文案不变。三个现象互锁。修法照同仓库 runhooks 的
# [self-locate]: 先 readlink 解析软链再取目录。
# 目录关系: <EXT_PLUGIN_INSTALL_DIR>/<PLUGIN_NAME>/script/service.sh
#           退一层 = 插件目录, 退两层 = EXT_PLUGIN_INSTALL_DIR
# 包内二进制在 <插件目录>/bin/netfenced (metadata.bin 映射, 源码侧是 bins/netfence-x86_64)。
__slf="$0"
if [ -L "$__slf" ]; then
    __t=$(readlink "$__slf" 2>/dev/null)
    if [ -n "$__t" ]; then
        case "$__t" in
            /*) __slf="$__t" ;;
            *)  __slf="$(dirname "$0")/$__t" ;;
        esac
    fi
fi
[ -n "$__slf" ] || __slf="$0"
__slfdir=$(cd "$(dirname "$__slf")" 2>/dev/null && pwd)
__pdir=$(cd "$__slfdir/.." 2>/dev/null && pwd)       # 插件目录
__idir=$(cd "$__slfdir/../.." 2>/dev/null && pwd)    # EXT_PLUGIN_INSTALL_DIR
if [ -n "$__pdir" ] && [ -f "$__pdir/bin/netfenced" ]; then
    [ -n "$__idir" ] && [ "$__idir" != "$EXT_PLUGIN_INSTALL_DIR" ] && EXT_PLUGIN_INSTALL_DIR="$__idir"
fi
INSTALL_DIR="$__pdir"
unset __slf __t __slfdir __pdir __idir

# 不同固件 ikcommon 传给脚本的 $0 形态不完全一致(有的给软链路径、有的给
# /etc/ikcommon 自身)。逐候选探测真实二进制位置, 命中即用, 不再单点押注 $0。
BIN=""
for __cand in \
    "$INSTALL_DIR/bin/netfenced" \
    "$EXT_PLUGIN_INSTALL_DIR/$PLUGIN_NAME/bin/netfenced" \
    "$(dirname "$0")/../bin/netfenced"; do
    if [ -f "$__cand" ]; then BIN="$__cand"; break; fi
done
[ -n "$BIN" ] || BIN="$INSTALL_DIR/bin/netfenced"
unset __cand

# 旧固件(无 helper)兜底, 避免路径拼到 / 根目录
[ -n "$EXT_PLUGIN_CONFIG_DIR" ] || EXT_PLUGIN_CONFIG_DIR="$INSTALL_DIR/../.netfence_config"
DATA_DIR="$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME"
[ -n "$EXT_PLUGIN_LOG_DIR" ] || EXT_PLUGIN_LOG_DIR="$DATA_DIR"
PIDFILE="$DATA_DIR/netfenced.pid"
LOGFILE="$EXT_PLUGIN_LOG_DIR/$PLUGIN_NAME.log"
PORTS_CONF="$DATA_DIR/ports.conf"
API_PORT=18111
DNS_PORT=18110
UPSTREAM="223.5.5.5:53"

[ -f "$PORTS_CONF" ] && . "$PORTS_CONF"

# [plugin-proxy] v1.0.1: 固件 OpenResty 按插件名查此文件找本地端口。
# 旧版没写这个文件, 引擎起来后 /plugin_proxy/netfence/* 仍 502
# ("plugin web ui not available: netfence"), 页面所有 API 都拿不到。
# 新固件(Build202611181800+)引擎只绑 127.0.0.1 走同源代理; 旧固件绑 0.0.0.0 直连。
__PROXY_MIN_BUILD=202611181800
PP_PORT_FILE=/tmp/iktmp/plugin_web/$PLUGIN_NAME
__web_bind_addr()
{
    local __bd
    __bd=$(grep '^BUILD_DATE=' /etc/release 2>/dev/null | cut -d= -f2)
    case "$__bd" in ''|*[!0-9]*) lan_bind_addr; return ;; esac
    if [ "$__bd" -ge "$__PROXY_MIN_BUILD" ]; then echo 127.0.0.1; else lan_bind_addr; fi
}
__write_port_file()
{
    # 无论绑 127.0.0.1(新固件同源代理)还是 0.0.0.0(旧固件直连), 一律写端口文件:
    # 新固件 OpenResty 靠它转发, 旧固件没有该代理、写了也无人读, 无副作用。
    # 这样不依赖 BUILD_DATE 判定就能保证新固件上 /plugin_proxy/netfence/* 可达。
    mkdir -p "$(dirname "$PP_PORT_FILE")" 2>/dev/null
    echo "$API_PORT" > "$PP_PORT_FILE" 2>/dev/null
}

mkdir -p "$DATA_DIR/lists" "$DATA_DIR/threat" 2>/dev/null

# ============================================================================
# [data-plane] D1 P0: 把 LAN 的 53 端口 DNS 查询重定向到本引擎的 DNS_PORT。
# 旧版只把「需配合防火墙规则」写在页面上, 却没有任何下发代码 -> 域名过滤
# 对真实流量完全不生效。这里照 runhooks 的 RUNHOOKS_REDIRECT 先例实现:
#  - 专用链 NETFENCE_DNS, 幂等建链/挂 PREROUTING/清空, 不动别人的规则
#  - 排除路由器自身所有 IPv4(否则 LAN 访问管理页/路由器自身 DNS 也被截)
#  - 排除本引擎发往上游的查询: 用 --sport 排除 DNS_PORT 且按目标上游 IP RETURN,
#    避免「重定向到自己的 DNS_PORT -> 引擎再查上游 -> 又被重定向」的回环
#  - 同时覆盖 udp/tcp 53; 仅当 dnsEnable=1 时下发, stop 时整链撤销
#  - 每次 -C 检查再 -I, 避免重复插入
# ============================================================================
IPT_CHAIN="NETFENCE_DNS"

# 与 AdGuard/OpenClash/ShellCrash 的 53 接管互斥。只读识别，不删他方规则。
__dns_foreign_rules()
{
    command -v iptables >/dev/null 2>&1 || return 0
    iptables -t nat -S 2>/dev/null | awk -v self="$IPT_CHAIN" '
        { split($0,f," "); chain=f[2] }
        f[1]=="-A" && chain=="PREROUTING" { pre[++n]=$0 }
        f[1]=="-A" && chain!="PREROUTING" && chain!=self && /--dport 53/ && /-j REDIRECT/ { bad[chain]=1 }
        END {
            for(i=1;i<=n;i++) {
                line=pre[i]; if(line ~ /-j RETURN/) continue
                if(line ~ /--dport 53/ && line ~ /-j REDIRECT/) { print line; continue }
                split(line,f," ")
                for(j=1;j<=length(f);j++) if(f[j]=="-j" && bad[f[j+1]]) { print line; break }
            }
        }'
}

__nf_dns_ready()
{
    local p="$1" tries=0
    case "$p" in ''|*[!0-9]*) return 1;; esac
    [ "$p" -ge 1 ] && [ "$p" -le 65535 ] && [ "$p" != "53" ] || return 1
    while [ "$tries" -lt "${NF_DNS_READY_RETRIES:-15}" ]; do
        if netstat -lnt 2>/dev/null | awk '{print $4}' | grep -Eq "[:.]$p$" && \
            netstat -lnu 2>/dev/null | awk '{print $4}' | grep -Eq "[:.]$p$"; then return 0; fi
        tries=$((tries+1)); sleep 1
    done
    return 1
}

__dns_rules_on()
{
    mkdir -p /tmp/iktmp
    ( flock -x 9 || exit 1; __dns_rules_on_body ) 9>"${NF_NET_LOCK:-/tmp/iktmp/ikuai-net-plugins.lock}"
}
__dns_rules_on_body()
{
    command -v iptables >/dev/null 2>&1 || { echo "iptables 不可用, DNS 重定向未下发" >&1; return 1; }
    local foreign
    foreign=$(__dns_foreign_rules)
    [ -z "$foreign" ] || { echo "DNS 53 已由其他插件接管，NetFence 未抢规则: $foreign" >&2; return 1; }
    local __port="${DNS_PORT:-18110}"
    __nf_dns_ready "$__port" || { echo "NetFence DNS $__port 未同时监听 TCP/UDP，未下发 53 REDIRECT" >&2; return 1; }
    iptables -t nat -N "$IPT_CHAIN" 2>/dev/null
    iptables -t nat -C PREROUTING -j "$IPT_CHAIN" 2>/dev/null || iptables -t nat -I PREROUTING 1 -j "$IPT_CHAIN"
    iptables -t nat -F "$IPT_CHAIN" 2>/dev/null

    # 1) 排除路由器自身全部 IPv4
    local lip
    for lip in $(ip -o -4 addr show 2>/dev/null | awk '{print $4}' | cut -d/ -f1); do
        iptables -t nat -A "$IPT_CHAIN" -d "$lip" -j RETURN 2>/dev/null
    done
    # 2) 排除上游 DNS 服务器(引擎转发查询的目标), 防回环
    local upip
    upip=$(printf '%s' "${UPSTREAM:-223.5.5.5:53}" | cut -d: -f1)
    [ -n "$upip" ] && iptables -t nat -A "$IPT_CHAIN" -d "$upip" -j RETURN 2>/dev/null
    # 3) 排除来自本引擎自身端口的报文(二次保险)
    iptables -t nat -A "$IPT_CHAIN" -p udp --sport "$__port" -j RETURN 2>/dev/null
    iptables -t nat -A "$IPT_CHAIN" -p tcp --sport "$__port" -j RETURN 2>/dev/null
    # 4) 其余 LAN 客户端的 53 查询 -> 本引擎
    iptables -t nat -A "$IPT_CHAIN" -p udp --dport 53 -j REDIRECT --to-ports "$__port" 2>/dev/null
    iptables -t nat -A "$IPT_CHAIN" -p tcp --dport 53 -j REDIRECT --to-ports "$__port" 2>/dev/null
    echo "DNS 重定向已下发: LAN 53 -> $__port (链 $IPT_CHAIN)"
    return 0
}

__dns_rules_off()
{
    mkdir -p /tmp/iktmp
    ( flock -x 9 || exit 1; __dns_rules_off_body ) 9>"${NF_NET_LOCK:-/tmp/iktmp/ikuai-net-plugins.lock}"
}
__dns_rules_off_body()
{
    command -v iptables >/dev/null 2>&1 || return 0
    iptables -t nat -D PREROUTING -j "$IPT_CHAIN" 2>/dev/null
    iptables -t nat -F "$IPT_CHAIN" 2>/dev/null
    iptables -t nat -X "$IPT_CHAIN" 2>/dev/null
    return 0
}

# [v1.2.1] 停止/卸载时同步撤销已手工下发的 L3 ACL, 避免「引擎停了但内核还在
# drop」的状态不透明。只动自有链 NETFENCE_FWD 与自有 nft 表 netfence,
# 不碰官方 ACL 与其他插件的规则; 与引擎侧 FlushACL 的撤销范围逐条对齐。
__acl_rules_off()
{
    if command -v iptables >/dev/null 2>&1; then
        local i=0
        while [ $i -lt 8 ] && iptables -t filter -C FORWARD -j NETFENCE_FWD 2>/dev/null; do
            iptables -t filter -D FORWARD -j NETFENCE_FWD 2>/dev/null
            i=$((i+1))
        done
        iptables -t filter -F NETFENCE_FWD 2>/dev/null
        iptables -t filter -X NETFENCE_FWD 2>/dev/null
    fi
    if command -v nft >/dev/null 2>&1; then
        nft delete table inet netfence 2>/dev/null
    fi
    return 0
}

# [v1.2.1] 与其他插件的 DNS 劫持共存检测(只读, 不自动改别人的规则):
#  - PREROUTING 里非本插件的 53 端口跳转链(adguard / ShellCrash 系等)
#  - 5353(AdGuardHome) / 1053(Clash/OpenClash/SK5 mihomo) DNS 端口监听
# 结果经 show 带给页面做黄色提示; 多套 DNS 劫持同时抢 LAN 53 时规则顺序
# 决定谁生效, 过滤表现会时好时坏, 必须让用户感知。
__dns_conflict_check()
{
    local out=""
    if command -v iptables >/dev/null 2>&1; then
        local chains
        chains=$(iptables -t nat -S PREROUTING 2>/dev/null | grep -- '--dport 53' | grep -v "$IPT_CHAIN" | sed -n 's/.*-j \([A-Za-z0-9_-]*\).*/\1/p' | sort -u | tr '\n' ' ')
        [ -n "$chains" ] && out="PREROUTING 存在其他 53 劫持链: $chains;"
    fi
    local ports p desc=""
    ports=$( { netstat -lnu 2>/dev/null; netstat -lnt 2>/dev/null; } | awk '{print $4}' | grep -E ':(5353|1053)$' | sed 's/.*://' | sort -u )
    for p in $ports; do
        case "$p" in
            5353) desc="$desc AdGuardHome(5353)";;
            1053) desc="$desc Clash/OpenClash/SK5(1053)";;
        esac
    done
    [ -n "$desc" ] && out="$out 检测到其他 DNS 服务:$desc"
    printf '%s' "$out"
    return 0
}

# [v1.2.2] 53 归属只读可观测: 只输出 PREROUTING 顺序事实, 不下发/撤销任何规则,
# 不改 dnsEnable, 不推断「谁该生效」。三方(AGH / OpenClash / NetFence)都抢
# PREROUTING 第 1 位, 重启/升级后归属可能漂移; 把这些读数放进 show, 让漂移
# 变成可查事实。apply 前后各调一次 show 即得到 diff, 无需改动下发函数。
# 注意: 本插件自建跳链不带 --dport 53(链内才筛 53), 故必须单列
# selfChainPresent / selfFirst, 不能只看 dns53Chains。
__dns_owner_json()
{
    local rules="" top="" d53="" first_dns="" self=0 self_first=0 desc=""
    if command -v iptables >/dev/null 2>&1; then
        rules=$(iptables -t nat -S PREROUTING 2>/dev/null)
        top=$(printf '%s\n' "$rules" | sed -n 's/.*-j \([A-Za-z0-9_-]*\).*/\1/p' | head -n 5 | tr '\n' ',' | sed 's/,$//')
        d53=$(printf '%s\n' "$rules" | grep -- '--dport 53' | sed -n 's/.*-j \([A-Za-z0-9_-]*\).*/\1/p' | sort -u | tr '\n' ',' | sed 's/,$//')
        first_dns=$(printf '%s\n' "$rules" | grep -- '--dport 53' | sed -n 's/.*-j \([A-Za-z0-9_-]*\).*/\1/p' | head -n 1)
        printf '%s\n' "$rules" | grep -q -- "-j $IPT_CHAIN" && self=1
        case "$top" in "$IPT_CHAIN"*) self_first=1;; esac
    fi
    local ports p
    ports=$( { netstat -lnu 2>/dev/null; netstat -lnt 2>/dev/null; } | awk '{print $4}' | grep -E ':(5353|1053)$' | sed 's/.*://' | sort -u )
    for p in $ports; do
        case "$p" in
            5353) desc="$desc AdGuardHome(5353)";;
            1053) desc="$desc Clash/OpenClash/SK5(1053)";;
        esac
    done
    desc=$(printf '%s' "$desc" | sed 's/^ *//' | tr ' ' ',' | sed 's/,$//')
    printf '{"preroutingTop":"%s","dns53Chains":"%s","firstDns53Chain":"%s","listeners":"%s","selfChainPresent":%s,"selfFirst":%s}' \
        "$top" "$d53" "$first_dns" "$desc" "$self" "$self_first"
    return 0
}

# [D5] 威胁情报/过滤列表订阅刷新: feeds.conf 每行 "<文件名> <URL>",
# busybox wget 下载到 lists/ 与 threat/ 后由引擎 SIGHUP 重载。
# 旧版页面承诺「service.sh 负责刷新」却无任何下载逻辑, 这里补齐。
__feeds_refresh()
{
    local feeds="$DATA_DIR/feeds.conf" n=0 line name url dest
    [ -f "$feeds" ] || { echo "无 feeds.conf, 跳过订阅刷新"; return 0; }
    while read -r line; do
        line=$(printf '%s' "$line" | sed 's/#.*//')
        [ -z "$line" ] && continue
        name=$(printf '%s' "$line" | awk '{print $1}')
        url=$(printf '%s' "$line" | awk '{print $2}')
        [ -z "$name" ] || [ -z "$url" ] && continue
        case "$name" in *.txt) ;; *) continue;; esac
        case "$name" in */*|*..*) continue;; esac
        dest="$DATA_DIR/threat/$name"
        case "$name" in ads*|*ads*|block*|*blocklist*) dest="$DATA_DIR/lists/$name";; esac
        if wget -q -O "$dest.tmp" -T 15 "$url" 2>/dev/null && [ -s "$dest.tmp" ]; then
            mv "$dest.tmp" "$dest"; n=$((n+1))
        else
            rm -f "$dest.tmp"
            echo "订阅下载失败: $name ($url)" >&1
        fi
    done < "$feeds"
    echo "订阅刷新完成: $n 个"
    return 0
}

# [jq-shim] 设备固件是裁剪版 jq, --argjson 恒返回空。所有 JSON 构造只用
# printf 与纯文本拼接, 不依赖 jq 的高级选项。
__json_escape() {
    printf '%s' "$1" | tr -d '\n\r' | sed 's/\\/_/g; s/"/_/g'
}

__alive() {
    [ -f "$PIDFILE" ] && kill -0 "$(cat "$PIDFILE" 2>/dev/null)" 2>/dev/null
}

# [diag-to-stdout] 框架对非 show 动作走 Exec_Return: 成功时 stdout 被整体丢弃,
# 失败(返回非 0)才把 stdout 原样回传。所以失败原因必须 echo 到 stdout 而不是
# stderr(stderr 被 2>/dev/null 吞掉, 现场表现就是"响应体仅一个换行"查不到原因)。
__bin_check() {
    if [ ! -f "$BIN" ] || [ ! -x "$BIN" ]; then
        echo "引擎二进制缺失或不可执行: $BIN (self-locate argv0=$0)" >&1
        echo "$(date) __bin_check FAIL BIN=$BIN argv0=$0" >>"$LOGFILE" 2>/dev/null
        return 1
    fi
    return 0
}

start()
{
    # [no-unknown-cmd] 地址不可用时不启动(顶层不 return, 保留 show/status);
    # 错误写 stdout(func 错误字段, Web 可见), 不再只写 stderr 被框架吞掉(测试②)。
    [ -n "$__lan_bind_unavailable" ] && { echo '{"ok":false,"error":"取不到 lan1 网卡地址, 安全失败不启动(不绑 0.0.0.0)"}'; return 1; }
    [ "$__lan_ip" = "127.0.0.1" ] && echo '# 提示: 取不到 lan1 真实 IP, 已回退 127.0.0.1(loopback, 仅本机+OpenResty 代理可达)'
    __bin_check || return 1
    if __alive; then
        __write_port_file     # 端口文件被清 /tmp 后自愈, 不重启引擎
        return 0
    fi
    local __web_bind
    __web_bind=$(__web_bind_addr)
    local dns_arg=""
    [ -n "$DNS_PORT" ] && [ "${DNS_ENABLE:-0}" = "1" ] && dns_arg="-dns $__lan_ip:$DNS_PORT"
    # 照 runhooks: 直接后台拉起 + stdout/stderr 全重定向到日志 + stdin /dev/null,
    # 避免子进程继承框架命令替换的管道导致调用挂住; 不依赖 pgrep/start-stop-daemon。
    "$BIN" -api "$__web_bind:$API_PORT" -config "$DATA_DIR" -upstream "$UPSTREAM" \
        $dns_arg >>"$LOGFILE" 2>&1 </dev/null &
    echo $! > "$PIDFILE"
    __write_port_file "$__web_bind"
    # 轮询等进程真正存活, 不押注后台立即就绪
    local i=0
    while [ $i -lt 20 ]; do
        if __alive; then break; fi
        i=$((i+1))
        sleep 0.2
    done
    if ! __alive; then
        echo "引擎启动失败: 进程未存活, 详见 $LOGFILE" >&1
        rm -f "$PP_PORT_FILE"
        return 1
    fi
    # [D1] 进程活了才下发重定向, 避免把 LAN 53 引到一个没人的端口
    if [ "${DNS_ENABLE:-0}" = "1" ]; then
        if ! __dns_rules_on; then
            echo "DNS 接管冲突，NetFence 启动已取消；未修改其他插件规则" >&2
            stop
            return 1
        fi
    else
        __dns_rules_off
    fi
    __feeds_refresh >/dev/null 2>&1
    return 0
}

stop()
{
    # [D1] 先撤重定向再停引擎, 避免窗口期 LAN 53 打到已死的端口
    __dns_rules_off
    # [v1.2.1] 停止防护同时撤销已下发的 L3 ACL, 不留「停了还在封网」的暗状态
    __acl_rules_off
    # [plugin-proxy] 停止即摘掉端口文件: 文件在=代理可转发, 不在=明确报插件未运行
    rm -f "$PP_PORT_FILE"
    if [ -f "$PIDFILE" ]; then
        kill "$(cat "$PIDFILE" 2>/dev/null)" 2>/dev/null
    fi
    # [stop-wait] 不等进程退出就紧接着 start 会 bind 失败: 轮询到真消失
    local i=0
    while [ $i -lt 25 ] && __alive; do
        i=$((i+1))
        sleep 0.2
    done
    __alive && kill -9 "$(cat "$PIDFILE" 2>/dev/null)" 2>/dev/null
    rm -f "$PIDFILE"
    return 0
}

restart()
{
    stop
    start
}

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
    if [ "${dnsEnable:-0}" = "1" ]; then
        local foreign
        foreign=$(__dns_foreign_rules)
        [ -z "$foreign" ] || { echo "DNS 53 已由其他插件接管，未保存 dnsEnable=1: $foreign"; return 1; }
    fi
    # [ports-reread] 写完必须立即重读, 否则本次 start 用的还是脚本加载时的旧值
    [ -n "$apiPort" ] && API_PORT="$apiPort"
    [ -n "$dnsPort" ] && DNS_PORT="$dnsPort"
    [ -n "$upstream" ] && UPSTREAM="$upstream"
    [ -n "$dnsEnable" ] && DNS_ENABLE="$dnsEnable"
    printf 'API_PORT=%s\nDNS_PORT=%s\nUPSTREAM=%s\nDNS_ENABLE=%s\n' \
        "$API_PORT" "$DNS_PORT" "$UPSTREAM" "${DNS_ENABLE:-0}" > "$PORTS_CONF"
    . "$PORTS_CONF"
    restart
}

reload()
{
    # SIGHUP 热重载策略/列表, 不重启进程、不断流量
    if [ -f "$PIDFILE" ]; then
        kill -HUP "$(cat "$PIDFILE" 2>/dev/null)" 2>/dev/null
    fi
    return 0
}

# [D5] 页面/定时调用: 下载订阅源后热重载, 不重启引擎
refresh_feeds()
{
    __feeds_refresh
    reload
    return 0
}

__show_data()
{
    local status=0
    __alive && status=1
    local autostart=0
    [ -f "$DATA_DIR/autostart" ] && autostart=1
    local dnsEnable=0
    [ "${DNS_ENABLE:-0}" = "1" ] && dnsEnable=1
    # [D1] 内核重定向链是否真的挂上了(iptables -C 判定, 只读)
    local dnsRedirect=0
    if [ "$dnsEnable" = "1" ] && command -v iptables >/dev/null 2>&1; then
        iptables -t nat -C PREROUTING -j "$IPT_CHAIN" 2>/dev/null && dnsRedirect=1
    fi
    local version
    version=$("$BIN" -version 2>/dev/null | head -1)
    [ -z "$version" ] && version="unknown"

    # [busybox-wget] 设备是裁剪版 busybox wget, 用 -T2 而不是 GNU 的 --timeout=2
    local api_up=0 blocked=0 total=0 rules=0 lists=0 threat=0
    local health
    health=$(wget -q -O - -T2 "http://127.0.0.1:$API_PORT/api/health" 2>/dev/null)
    [ -n "$health" ] && api_up=1
    local summ
    summ=$(wget -q -O - -T2 "http://127.0.0.1:$API_PORT/api/summary" 2>/dev/null)
    if [ -n "$summ" ]; then
        blocked=$(printf '%s' "$summ" | sed -n 's/.*"blocked":\([0-9]*\).*/\1/p')
        total=$(printf '%s' "$summ" | sed -n 's/.*"total":\([0-9]*\).*/\1/p')
        [ -z "$blocked" ] && blocked=0
        [ -z "$total" ] && total=0
    fi
    local stat
    stat=$(wget -q -O - -T2 "http://127.0.0.1:$API_PORT/api/status" 2>/dev/null)
    if [ -n "$stat" ]; then
        rules=$(printf '%s' "$stat" | sed -n 's/.*"policy_rules":\([0-9]*\).*/\1/p')
        lists=$(printf '%s' "$stat" | sed -n 's/.*"block":\([0-9]*\).*/\1/p')
        threat=$(printf '%s' "$stat" | sed -n 's/.*"ips":\([0-9]*\).*/\1/p')
        [ -z "$rules" ] && rules=0
        [ -z "$lists" ] && lists=0
        [ -z "$threat" ] && threat=0
    fi

    local v
    v=$(__json_escape "$version")
    # [v1.2.1] 共存冲突与实际下发状态: 页面据此显示黄色提示, 不靠用户猜
    local dc
    dc=$(__json_escape "$(__dns_conflict_check)")
    local aclApplied=0
    if command -v iptables >/dev/null 2>&1; then
        iptables -t filter -C FORWARD -j NETFENCE_FWD 2>/dev/null && aclApplied=1
    fi
    # [v1.2.2] 只读归属事实(不下发/撤销, 不改 DNS 路径)
    local do
    do=$(__dns_owner_json)
    if [ "$aclApplied" = "0" ] && command -v nft >/dev/null 2>&1; then
        nft list table inet netfence >/dev/null 2>&1 && aclApplied=1
    fi
    __json_result__="{\"status\":$status,\"autostart\":$autostart,\"dnsEnable\":$dnsEnable,\"dnsRedirect\":$dnsRedirect,\"apiPort\":$API_PORT,\"dnsPort\":$DNS_PORT,\"version\":\"$v\",\"apiUp\":$api_up,\"blocked\":$blocked,\"total\":$total,\"rules\":$rules,\"lists\":$lists,\"threat\":$threat,\"dnsConflict\":\"$dc\",\"aclApplied\":$aclApplied,\"dnsOwner\":$do}"
    return 0
}

show()
{
    Show __json_result__
}
