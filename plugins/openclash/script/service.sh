#!/bin/bash /etc/ikcommon
# OpenClash · 插件服务脚本
# 契约: 经 /usr/ikuai/function/plugin_openclash 软链被 ikcommon 调用;
# 动作函数由框架 Command 分发, 参数以局部变量形式注入。
# 管理口只绑回环(新固件) / 直连(旧固件), 端口文件供 OpenResty 同源代理转发。
# 数据与日志全部落存储卷 $EXT_PLUGIN_CONFIG_DIR/openclash。
__src="${BASH_SOURCE[0]:-$0}"; __slf="$(readlink -f "$__src")"
. "$(cd "$(dirname "$__slf")" && pwd)/plugin_lan_bind.sh" || { echo "plugin_lan_bind.sh 加载失败(软链自定位): $(dirname "$__slf")" >&1; __lan_bind_unavailable=1; }
PLUGIN_NAME="openclash"
. /usr/ikuai/script/plugin_env.sh 2>/dev/null || . /etc/mnt/plugins/configs/config.sh 2>/dev/null

# [self-locate] 框架经软链调用。注意: 本脚本 shebang 是
#   #!/bin/bash /etc/ikcommon, ikcommon 末尾用 `. $1 ""` **source** 本文件,
# 此时 `$0` 是 /etc/ikcommon(不是软链!), 不是软链 -> 不进 readlink ->
# dirname=/etc -> cd .. = / -> INSTALL_DIR 被推成根 "/" -> 引擎拿到
# -install-dir "/" -> transparentScript() 拼成 /script/transparent.sh
# -> 真机 GET/POST /api/transparent 全 500「transparent.sh 不存在」。
# (BUG-OC1011-1, 与 netfence v1.0.1 self-locate 同类坑, 但根因是 source 下
#  $0 语义)。source 场景下唯一指向本软链的是 ${BASH_SOURCE[0]}, 必须以它为
# 起点; 直接执行脚本时 BASH_SOURCE[0]==$0, 兼容两种调用。
__src="${BASH_SOURCE[0]:-$0}"
__slf="$__src"
if [ -L "$__slf" ]; then
    __t=$(readlink "$__slf" 2>/dev/null)
    if [ -n "$__t" ]; then
        case "$__t" in
            /*) __slf="$__t" ;;
            *)  __slf="$(dirname "$__src")/$__t" ;;
        esac
    fi
fi
[ -n "$__slf" ] || __slf="$__src"
__slfdir=$(cd "$(dirname "$__slf")" 2>/dev/null && pwd)
__pdir=$(cd "$__slfdir/.." 2>/dev/null && pwd)
__idir=$(cd "$__slfdir/../.." 2>/dev/null && pwd)
# 健全性校验: 解析出的插件目录必须真含引擎二进制。若不含(例如又推成 /),
# 回退到 plugin_env.sh 提供的权威安装根, 绝不把 "/" 传给 -install-dir。
if [ -n "$__pdir" ] && [ -f "$__pdir/bin/openclashd" ]; then
    [ -n "$__idir" ] && [ "$__idir" != "$EXT_PLUGIN_INSTALL_DIR" ] && EXT_PLUGIN_INSTALL_DIR="$__idir"
    INSTALL_DIR="$__pdir"
elif [ -n "$EXT_PLUGIN_INSTALL_DIR" ] && [ -f "$EXT_PLUGIN_INSTALL_DIR/$PLUGIN_NAME/bin/openclashd" ]; then
    INSTALL_DIR="$EXT_PLUGIN_INSTALL_DIR/$PLUGIN_NAME"
else
    INSTALL_DIR="$__pdir"
fi
unset __src __slf __t __pdir __idir
# 保留 __slfdir: BIN 兜底候选要用脚本真实目录(不能用 source 下的 $0)

BIN=""
for __cand in \
    "$INSTALL_DIR/bin/openclashd" \
    "$EXT_PLUGIN_INSTALL_DIR/$PLUGIN_NAME/bin/openclashd" \
    "$__slfdir/../bin/openclashd"; do
    if [ -f "$__cand" ]; then BIN="$__cand"; break; fi
done
[ -n "$BIN" ] || BIN="$INSTALL_DIR/bin/openclashd"
CORE_BIN="$INSTALL_DIR/bin/mihomo"
[ -f "$CORE_BIN" ] || CORE_BIN="$EXT_PLUGIN_INSTALL_DIR/$PLUGIN_NAME/bin/mihomo"
unset __cand

[ -n "$EXT_PLUGIN_CONFIG_DIR" ] || EXT_PLUGIN_CONFIG_DIR="$INSTALL_DIR/../.openclash_config"
[ -n "$EXT_PLUGIN_LOG_DIR" ] || EXT_PLUGIN_LOG_DIR="$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME"
DATA_DIR="$EXT_PLUGIN_CONFIG_DIR/$PLUGIN_NAME"
PIDFILE="$DATA_DIR/openclashd.pid"
LOGFILE="$EXT_PLUGIN_LOG_DIR/$PLUGIN_NAME.log"
PORTS_CONF="$DATA_DIR/ports.conf"
API_PORT=19091
CORE_PORT=9090
[ -f "$PORTS_CONF" ] && . "$PORTS_CONF"

# [watchdog v1.0.20] 清理 1.0.18/1.0.19 遗留的脱离会话常驻 monitor。
# 升级停旧引擎不会杀它; 若旧版 monitor 仍活着, 会与引擎内建 ticker 双重边沿
# 检测、甚至用旧脚本独立触发回滚。按 /proc cmdline 末参数严格等于 monitor 匹配,
# 不误伤 tick / monitor-start / boot 这些短命子进程, 也不误伤引擎本人。
__kill_legacy_watchdog()
{
    local p c last
    for p in /proc/[0-9]*; do
        [ -r "$p/cmdline" ] || continue
        c="$(tr '\000' '\n' < "$p/cmdline" 2>/dev/null)"
        last="$(printf '%s\n' "$c" | tail -n 1 2>/dev/null)"
        [ "$last" = "monitor" ] || continue
        printf '%s\n' "$c" | grep -q 'oc_watchdog\.sh' || continue
        [ "${p##*/}" = "$$" ] && continue
        kill "${p##*/}" 2>/dev/null || true
    done
}

# [plugin-proxy] 固件 OpenResty 按插件名查此文件找本地端口
PP_PORT_FILE=/tmp/iktmp/plugin_web/$PLUGIN_NAME
__PROXY_MIN_BUILD=202611181800
__web_bind_addr()
{
    local __bd
    __bd=$(grep '^BUILD_DATE=' /etc/release 2>/dev/null | cut -d= -f2)
    case "$__bd" in ''|*[!0-9]*) lan_bind_addr; return ;; esac
    if [ "$__bd" -ge "$__PROXY_MIN_BUILD" ]; then echo 127.0.0.1; else lan_bind_addr; fi
}
__write_port_file()
{
    mkdir -p "$(dirname "$PP_PORT_FILE")" 2>/dev/null
    echo "$API_PORT" > "$PP_PORT_FILE" 2>/dev/null
}

__alive() {
    [ -f "$PIDFILE" ] && kill -0 "$(cat "$PIDFILE" 2>/dev/null)" 2>/dev/null
}

# [diag-to-stdout] 非 show 动作成功时 stdout 被框架丢弃, 失败才原样回传;
# 失败原因必须 echo 到 stdout(stderr 被吞)。
__bin_check() {
    if [ ! -f "$BIN" ] || [ ! -x "$BIN" ]; then
        echo "引擎二进制缺失或不可执行: $BIN (argv0=$0)" >&1
        return 1
    fi
    # [v1.0.21 面板与内核解耦] 面板/管理 API 由 Go 引擎静态提供, 不依赖 mihomo。
    # 内核二进制缺失/不可执行时只告警、不阻断引擎启动: main.go 的 core.Start()
    # 失败会记录 "mihomo start failed (management API still up)" 并继续写端口文件、
    # 起 HTTP 服务, 面板与 /api/core/restart 仍可用, 用户能进面板把内核拉起来。
    # 旧版在这里 return 1 → 引擎根本不起 → /plugin_proxy 502 → 面板进不去、也没
    # 入口重启内核, 正是 admin 反馈的死锁。
    if [ ! -f "$CORE_BIN" ] || [ ! -x "$CORE_BIN" ]; then
        printf '[openclash] WARN: Mihomo 内核缺失或不可执行: %s —— 仍启动管理引擎与面板, 可在面板/插件页启动内核\n' "$CORE_BIN" >> "$LOGFILE" 2>/dev/null
    fi
    return 0
}

mkdir -p "$DATA_DIR/logs" "$(dirname "$PP_PORT_FILE")" 2>/dev/null

start()
{
    __bin_check || return 1
    if __alive; then
        __write_port_file
        return 0
    fi
    local __web_bind
    __web_bind=$(__web_bind_addr)
    "$BIN" -data-dir "$DATA_DIR" -install-dir "$INSTALL_DIR" \
        -api "$__web_bind:$API_PORT" -core-port "$CORE_PORT" \
        -core-bin "$CORE_BIN" -port-file "$PP_PORT_FILE" \
        >>"$LOGFILE" 2>&1 </dev/null &
    echo $! > "$PIDFILE"
    __write_port_file
    local i=0
    while [ $i -lt 25 ]; do
        if __alive; then break; fi
        i=$((i+1)); sleep 0.2
    done
    if ! __alive; then
        echo "引擎启动失败: 进程未存活, 详见 $LOGFILE" >&1
        rm -f "$PP_PORT_FILE"
        return 1
    fi
    # [v1.0.28] 引擎启动即重建 WAN 入站防护链: 设备重启会清空 iptables,
    # transparent.sh remove 已不再删 guard, 但开机后链本身不存在, 必须显式建一次。
    if [ -f "$INSTALL_DIR/script/transparent.sh" ]; then
        OC_DATA_DIR="$DATA_DIR" OC_INSTALL_DIR="$INSTALL_DIR" \
          /bin/bash "$INSTALL_DIR/script/transparent.sh" wan-guard >/dev/null 2>&1 || true
    fi
    # [watchdog v1.0.20] 周期 tick 已交给 Go 引擎自身托管(go/ocwatchdog.go)。
    # 1.0.18/1.0.19 的 `setsid ... monitor &` 被 1.0.19 的 Web 回显在真机坐实
    # 没起来(tickTs=0 / cMONITOR=0 / 仅 BOOT): 可能是框架回收, 也可能是升级后
    # pidfile 残留/PID 复用让 kill -0 防重误判而跳过 spawn。这里不再自行拉起
    # 脱离进程, 只清掉旧 monitor 与会导致假活的 pidfile, 避免与引擎 ticker 双重 tick。
    __kill_legacy_watchdog
    rm -f "$DATA_DIR/oc_watchdog.pid"
    return 0
}

stop()
{
    rm -f "$PP_PORT_FILE"
    # [watchdog v1.0.20] 升级停旧引擎时一并清掉旧版脱离常驻 monitor,
    # 否则它带着旧脚本 inode 继续跑, 会与新引擎 ticker 双重边沿检测。
    __kill_legacy_watchdog
    rm -f "$DATA_DIR/oc_watchdog.pid"
    if [ -f "$INSTALL_DIR/script/transparent.sh" ]; then
        # 先撤设备自身 OUTPUT，再撤 LAN PREROUTING；否则引擎/内核停止后，
        # 固件刷源与 NetLoom 订阅仍被 REDIRECT 到已消失的 mihomo 端口。
        OC_DATA_DIR="$DATA_DIR" OC_INSTALL_DIR="$INSTALL_DIR" /bin/bash "$INSTALL_DIR/script/transparent.sh" self-remove >/dev/null 2>&1 || true
        OC_DATA_DIR="$DATA_DIR" OC_INSTALL_DIR="$INSTALL_DIR" /bin/bash "$INSTALL_DIR/script/transparent.sh" remove >/dev/null 2>&1 || true
    fi
    if [ -f "$PIDFILE" ]; then
        kill "$(cat "$PIDFILE" 2>/dev/null)" 2>/dev/null
    fi
    local i=0
    while [ $i -lt 25 ] && __alive; do
        i=$((i+1)); sleep 0.2
    done
    __alive && kill -9 "$(cat "$PIDFILE" 2>/dev/null)" 2>/dev/null
    rm -f "$PIDFILE"
    return 0
}

restart() { stop; start; }

# SIGHUP: 引擎收到后热重载 Mihomo 配置, 不重启进程
reload()
{
    if [ -f "$PIDFILE" ]; then
        kill -HUP "$(cat "$PIDFILE" 2>/dev/null)" 2>/dev/null
    fi
    return 0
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

# 页面「高级」里改端口: 写 ports.conf 后重启引擎使新端口生效
set_ports()
{
    [ -n "$apiPort" ] && API_PORT="$apiPort"
    [ -n "$corePort" ] && CORE_PORT="$corePort"
    printf 'API_PORT=%s\nCORE_PORT=%s\n' "$API_PORT" "$CORE_PORT" > "$PORTS_CONF"
    . "$PORTS_CONF"
    restart
    return 0
}

# 页面/定时任务调用: 触发引擎侧全部订阅更新
refresh_sub()
{
    wget -q -O /dev/null -T3 "http://127.0.0.1:$API_PORT/plugin_proxy/openclash/api/subscriptions/update-all" 2>/dev/null
    return 0
}

__json_escape() {
    printf '%s' "$1" | tr -d '\n\r' | sed 's/\\/_/g; s/"/_/g'
}

__show_data()
{
    local status=0 autostart=0 configReady=0 apiUp=0 coreRunning=0 subs=0
    # [BUG-2] 端口文件在 /tmp/iktmp(RAM 盘), 会被系统清理, 升级时 stop() 也会删它。
    # 引擎若仍存活, 每次 show(页面 15s 轮询 /Action/call) 重建一次, 避免固件
    # /plugin_proxy 因读不到端口回 502 纯文本, 前端据此弹不可读的 SyntaxError。
    if __alive; then __write_port_file; fi
    __alive && status=1
    [ -f "$DATA_DIR/autostart" ] && autostart=1
    [ -f "$DATA_DIR/config.yaml" ] && configReady=1
    [ -f "$DATA_DIR/subscriptions.json" ] && subs=$(grep -o '"id"' "$DATA_DIR/subscriptions.json" | wc -l)
    local version
    version=$("$BIN" -version 2>/dev/null | head -1)
    [ -z "$version" ] && version="unknown"
    local coreVersion="-"
    local health
    health=$(wget -q -O - -T2 "http://127.0.0.1:$API_PORT/plugin_proxy/openclash/api/health" 2>/dev/null)
    if [ -n "$health" ]; then
        apiUp=1
        printf '%s' "$health" | grep -q '"core_running":true' && coreRunning=1
        coreVersion=$(printf '%s' "$health" | sed -n 's/.*"core_version":"\([^"]*\)".*/\1/p')
    fi
    local v cv
    v=$(__json_escape "$version"); cv=$(__json_escape "$coreVersion")
    # [watchdog v3] 只读回显: 从受控 kv 文件经 awk 白名单重排成 JSON 对象。
    # 数字字段只输出数字, 枚举字段只输出 [A-Z,]; 不把任何原始文本塞进 show 响应,
    # 避免固件 jq 插值被裸双引号/反斜杠/换行污染整个 installed 列表。
    local wdObj="{}"
    if [ -f "$DATA_DIR/watchdog.status" ]; then
      wdObj="$(awk -F= '
        /^[A-Za-z][A-Za-z0-9]*=/ {
        k=$1; v=$2; gsub(/[^0-9A-Z,]/,"",v);
        if (k=="tickTs"||k=="nowTs"||k=="pid"||k=="armed"||k=="deadline"||k=="tun"||k=="baseline"||k=="cARM"||k=="cGUARD"||k=="cREVERT"||k=="cDISARM"||k=="cBOOT"||k=="cMONITOR"||k=="timeout"||k=="tick") {
          if (v=="") v="0"; gsub(/[^0-9]/,"",v); if (v=="") v="0";
          printf "%s\"%s\":%s", s, k, v; s=",";
        } else if (k=="last"||k=="timeline") {
          gsub(/[^A-Z,]/,"",v);
          printf "%s\"%s\":\"%s\"", s, k, v; s=",";
        }
      }
      BEGIN { printf "{" }
      END { printf "}" }
    ' "$DATA_DIR/watchdog.status" 2>/dev/null)"
    fi
    [ -z "$wdObj" ] && wdObj="{}"
    __json_result__="{\"status\":$status,\"autostart\":$autostart,\"configReady\":$configReady,\"apiPort\":$API_PORT,\"corePort\":$CORE_PORT,\"version\":\"$v\",\"coreVersion\":\"$cv\",\"apiUp\":$apiUp,\"coreRunning\":$coreRunning,\"subscriptions\":$subs,\"dashboard\":\"/plugin_proxy/openclash/ui/\",\"watchdog\":$wdObj}"
    return 0
}

show()
{
    Show __json_result__
}
