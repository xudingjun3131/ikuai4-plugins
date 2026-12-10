#!/bin/sh
# plugin_lan_bind.sh — 全插件统一「默认只绑 lan1」helper（由各插件 install.sh source）
#
# 策略（admin 2026-12-09 定）:
#   * 一刀切: 所有插件端口默认只从 LAN1 侧可达, 不留公网服务端白名单。
#     需要放开的端口由管理员自行做 NAT / 端口转发(转内网机走 FORWARD, 不受本链影响)。
#   * 接口名不硬编码: 运行时解析 lan1 逻辑口实际绑定的真实网卡。
#     真机控制台读数 lan1 -> eth1 / wan1 -> eth0; lan.sh 里 lan1 是 brctl 建的
#     bridge, eth1 是桥成员。解析出的接口全部列为可信入接口, RETURN 放行。
#   * 其余接口(WAN/其它 LAN/VLAN/VPN)对这些端口一律 DROP, 一刀切无例外。
#   * 仅 IPv4(iptables), IPv6 不处理(按派单, 不加 ip6tables)。
#   * 解析不到任何 LAN 接口 -> 一条规则都不下, 防止把设备自己锁死。
#
PLUGIN_BIND_LAN=${PLUGIN_BIND_LAN:-lan1}
GUARD_CHAIN=PLUGIN_LAN_GUARD
# sysfs 根，仅用于自检可覆盖；真机默认 /sys/class/net
PLUGIN_SYSFS_NET=${PLUGIN_SYSFS_NET:-/sys/class/net}

# 本地服务端口表（一刀切：全量，含原公网服务端端口，不再留白名单）
# [full-audit] 逐插件源码审计补齐的真实监听端口:
#   6060 adguard pprof / 7001 frps dashboard / 7893 clash,socks5 tproxy /
#   8080 nps web(adguard 探测候选) / 10022 clash,socks5 ssh / 16601 lucky web
#   [P0-fix] 7891 = openclash mihomo 默认 socks-port (go/core.go:66 defaultConfig),
#     transparent.sh:168 自注与 tests/wan-port-guard.sh:69 暴露清单均含之, 旧表漏。
#   注: 7894 全仓仅见于测试探针列表、无源码监听出处, 不补(避免乱封)。
#   反向断言见 port_sources.py: 逐插件默认 config 端口 ⊆ 本表, 由 selfcheck 强制。
ALL_PLUGIN_TCP_PORTS="18060 18061 18062 18070 18071 18072 18080 18081 18082 \
18110 18111 19091 9090 7890 7891 7892 7893 7874 19092 3000 2222 9999 6353 7088 \
8897 1688 1723 9876 8090 1053 7000 7001 880 4443 8024 29888 29889 60650 5912 \
6060 8080 10022 16601"
ALL_PLUGIN_UDP_PORTS="53 5353 6353 41641"

# 管理员可控（空格分隔）—— 产品化注入入口, 见文件末 lan_guard_config_load / show。
#   值来源(优先级从高到低):
#     ① 进程环境变量(框架 __install/页面 action 显式 export 时);
#     ② 数据卷全局配置 $PLUGIN_ENV_CONFIG_FILE (plugin_env.sh 导出的 config.sh),
#        管理员在该文件写 PLUGIN_LAN_GUARD_ALLOW_PORTS="..." 即全插件生效且重启保留;
#     ③ 都没有 = 空 = 纯一刀切。
#   ALLOW = 要从 WAN 放开的端口(自己做端口转发/公网服务端时), 优先级高于 DROP；
#   EXTRA = 插件自定义端口, 追加进一刀切 DROP。
PLUGIN_LAN_GUARD_ALLOW_PORTS=${PLUGIN_LAN_GUARD_ALLOW_PORTS:-}
PLUGIN_LAN_GUARD_EXTRA_PORTS=${PLUGIN_LAN_GUARD_EXTRA_PORTS:-}

# 显式从数据卷 config.sh 补读(仅当环境变量未给、且文件存在)。
# 不覆盖已 export 的值: ${VAR:-} 判空才 source, 且只取这两个变量。
lan_guard_config_load()
{
    [ -n "$PLUGIN_LAN_GUARD_ALLOW_PORTS" ] && [ -n "$PLUGIN_LAN_GUARD_EXTRA_PORTS" ] && return 0
    [ -n "$PLUGIN_ENV_CONFIG_FILE" ] && [ -f "$PLUGIN_ENV_CONFIG_FILE" ] || return 0
    # 不 source 整个文件(避免挂载/路径覆盖等副作用), 也不 eval(避免注入):
    # 只按行抓这两个键, 值先剔除引号再仅保留数字与空格, 纯数据赋值。
    _f="$PLUGIN_ENV_CONFIG_FILE"
    _raw_al=$(grep -E '^[[:space:]]*(export[[:space:]]+)?PLUGIN_LAN_GUARD_ALLOW_PORTS=' "$_f" 2>/dev/null | head -1)
    _raw_ex=$(grep -E '^[[:space:]]*(export[[:space:]]+)?PLUGIN_LAN_GUARD_EXTRA_PORTS=' "$_f" 2>/dev/null | head -1)
    _cfg_al=$(printf '%s' "${_raw_al#*=}" | tr -d '"'"'"'' | tr -cd '0-9 ' | tr -s ' ' | sed 's/^ //;s/ $//')
    _cfg_ex=$(printf '%s' "${_raw_ex#*=}" | tr -d '"'"'"'' | tr -cd '0-9 ' | tr -s ' ' | sed 's/^ //;s/ $//')
    [ -z "$PLUGIN_LAN_GUARD_ALLOW_PORTS" ] && PLUGIN_LAN_GUARD_ALLOW_PORTS="$_cfg_al"
    [ -z "$PLUGIN_LAN_GUARD_EXTRA_PORTS" ] && PLUGIN_LAN_GUARD_EXTRA_PORTS="$_cfg_ex"
    export PLUGIN_LAN_GUARD_ALLOW_PORTS PLUGIN_LAN_GUARD_EXTRA_PORTS
}

# 回读: 当前生效的 ALLOW/EXTRA + 每个 ALLOW 端口的 iptables RETURN 是否真的在位。
# 管理员/测试据此确认「配置项 -> 规则」链路, 输出 JSON。
lan_guard_show()
{
    _ret=""
    for _p in $PLUGIN_LAN_GUARD_ALLOW_PORTS; do
        if iptables -t filter -C "$GUARD_CHAIN" -p tcp --dport "$_p" -j RETURN 2>/dev/null; then
            _ret="$_ret${_ret:+,}$_p"
        fi
    done
    printf '{"bindLan":"%s","allowPorts":"%s","extraPorts":"%s","allowReturnActive":"%s"}\n' \
        "$PLUGIN_BIND_LAN" "$PLUGIN_LAN_GUARD_ALLOW_PORTS" \
        "$PLUGIN_LAN_GUARD_EXTRA_PORTS" "$_ret"
}

# 取指定 LAN 逻辑口的真实 IPv4（LAN 网段地址, 如 192.168.9.1, 不是 127.0.0.1）。
# 兜底逻辑(admin 2026-12-09 定): 先尝试绑定 lan1 真实网卡 IP; 仅当该 IP 不存在/
# 获取不到时, 才回退 127.0.0.1 兜底。绝不回退 0.0.0.0 通配(会绑到 WAN/公网)。
lan_bind_addr()
{
    _iface=${1:-$PLUGIN_BIND_LAN}
    # ① 先查 lan1 逻辑口的真实 IPv4
    _ip=$(ip -o -4 addr show dev "$_iface" 2>/dev/null \
          | awk '{print $4}' | cut -d/ -f1 | grep -vE '^(169\.254|127|0|255)\.' | head -1)
    [ -n "$_ip" ] && { printf '%s\n' "$_ip"; return 0; }
    # ② [multi-iface] 逻辑口取不到(接口名失配) -> 遍历其 bridge 成员物理网卡, 取内网 IPv4。
    # 内联遍历(不调 lan_bind_ifaces, 避免其 ④ 反查回调本函数造成递归)。
    # 只接受内网地址(192.168/10/172.16-31), 排除 WAN/公网。
    for _if in $(ls "$PLUGIN_SYSFS_NET/$_iface/brif" 2>/dev/null); do
        _ip=$(ip -o -4 addr show dev "$_if" 2>/dev/null | awk '{print $4}' | cut -d/ -f1 \
              | grep -E '^(192\.168\.|10\.|172\.(1[6-9]|2[0-9]|3[01])\.)' | head -1)
        [ -n "$_ip" ] && { printf '%s\n' "$_ip"; return 0; }
    done
    # ③ 回退 127.0.0.1 兜底(绝不 0.0.0.0 通配绑 WAN)。调用方检测到此值应提示「回退 loopback」。
    printf '%s\n' 127.0.0.1
    return 0
}

# [lan-cidr-return] 取 lan1 的 IPv4/掩码(如 192.168.9.1/24), 供源地址网段匹配。
# iptables -s <ip>/<mask> 按掩码归一化为网段(主机位忽略), 故直接匹配整个 LAN 网段。
# 不依赖接口名: 解决「-i lan1 与实际入站接口名失配 → LAN 入站插件端口被误 DROP」。
lan_bind_cidr()
{
    _iface=${1:-$PLUGIN_BIND_LAN}
    ip -o -4 addr show dev "$_iface" 2>/dev/null | awk '{print $4}' | grep -vE '^(169\.254|127|0|255)\.' | head -1
}

# 解析 lan1 逻辑口实际绑定的真实网卡集合（每行一个，未去重）
#   ① 逻辑口本身（爱快 lan1 多为 brctl 建的 bridge 名，也可能是物理网卡名）
#   ② bridge 成员物理网卡 /sys/class/net/<lan>/brif/* （真机 eth1）
#   ③ 爱快映射函数（环境里存在时才用，补 VLAN 子口）
#   ④ 兜底：持有 lan1 IPv4 的接口（ip -o -4 addr show 反查，接口名改了也能认出）
lan_bind_ifaces()
{
    ip link show dev "$PLUGIN_BIND_LAN" >/dev/null 2>&1 \
        && printf '%s\n' "$PLUGIN_BIND_LAN"
    for _d in "$PLUGIN_SYSFS_NET/$PLUGIN_BIND_LAN/brif"/*; do
        [ -e "$_d" ] && basename "$_d"
    done
    if type interface_get_ifname >/dev/null 2>&1; then
        interface_get_ifname lan,vlan 2>/dev/null
    fi
    _ip=$(lan_bind_addr)
    if [ -n "$_ip" ] && [ "$_ip" != "127.0.0.1" ]; then
        ip -o -4 addr show 2>/dev/null \
            | awk -v ip="$_ip" '$4 ~ "^"ip"/" {print $2}'
    fi
}

# 回读「现在绑在哪个 lan 口」：逻辑口 + 真实网卡集合 + 实际地址，供 show 输出到页面
lan_bind_show()
{
    _a=$(lan_bind_addr)
    _ifs=$(lan_bind_ifaces 2>/dev/null | sort -u | tr '\n' ',' | sed 's/,$//')
    printf '{"bindIface":"%s","bindAddr":"%s","lanIfaces":"%s"}\n' \
        "$PLUGIN_BIND_LAN" "$_a" "$_ifs"
}

# 撤销（幂等）：摘跳链、清链、删链
lan_guard_del()
{
    for _n in 1 2 3 4 5 6 7 8; do
        iptables -t filter -D INPUT -j "$GUARD_CHAIN" 2>/dev/null || break
    done
    iptables -t filter -F "$GUARD_CHAIN" 2>/dev/null
    iptables -t filter -X "$GUARD_CHAIN" 2>/dev/null
    true
}

# 幂等重建：先解析真实网卡；解析不到则一条规则都不下。
# 顺序固定：RETURN(lo + 解析出的 LAN 接口) 在前，DROP(全端口) 在后，最后挂 INPUT。
# 链先建好再挂，避免半成品窗口；每次重建先摘旧跳链/清旧链，防规则累积。
lan_guard_add()
{
    _raw=$(lan_bind_ifaces 2>/dev/null | sort -u | tr '\n' ' ')
    _ifaces=""
    for _i in $_raw; do _ifaces="$_ifaces $_i"; done
    _ifaces=${_ifaces# }
    [ -n "$_ifaces" ] || return 1

    lan_guard_del
    iptables -t filter -N "$GUARD_CHAIN" || return 1
    for _if in lo $_ifaces; do
        iptables -t filter -A "$GUARD_CHAIN" -i "$_if" -j RETURN
    done
    # [lan-cidr-return] 源地址网段 RETURN(不依赖接口名): 从 lan1 IPv4/掩码推导 LAN 网段,
    # 来自该网段的入站一律 RETURN。解决「-i lan1 与实际入站接口名失配 → LAN 入站插件端口
    # 与 AGH 3000/5353 被误 DROP」(测试①②实测: 无 -i 的 443/80/22 通, 插件端口 LAN 也 DROP)。
    # 与上面的接口名 RETURN 双保险: 接口名失配时由网段兜底, 保证插件端口 LAN 仍可达。
    _cidr=$(lan_bind_cidr)
    [ -n "$_cidr" ] && iptables -t filter -A "$GUARD_CHAIN" -s "$_cidr" -j RETURN
    # [wireguard/vpn-fix] VPN/隧道接口入站 RETURN(WireGuard wg*/OpenVPN tun*/tap*/zt* 等
    # 内网延伸, 不是 WAN)。admin 2026-12-10 报「wireguard 对端走 lan1 口 DNS 无法解析,
    # 内网其它 IP 正常」。根因: 插件端口 DROP 不带接口, WireGuard 对端(wg0 入站 + 隧道
    # 网段源)既不命中 lan1 接口 RETURN 也不命中 lan1 网段 source RETURN → 被 53 等端口
    # DROP。按接口放行隧道: wg/tun/tap/zt 入站一律 RETURN(含 DNS 53 与插件端口),
    # WAN 侧(非这些接口)DROP 保持不变。
    for _v in wg+ tun+ tap+ zt+; do
        iptables -t filter -A "$GUARD_CHAIN" -i "$_v" -j RETURN
    done
    # [lan2-dns-fix] 私网源地址 RETURN(RFC1918): admin 2026-12-10「只放 wg 接口不对,
    # lan2 等其它段访问 lan1 的 DNS 也坏了」。lan2/lan3 等其它内网段、WireGuard 隧道
    # 网段的源 IP 都是私网(10/8,172.16/12,192.168/16), 与 lan1 网段同属内网, 访问 lan1
    # 的服务(含 DNS 53)不该被一刀切 DROP。私网源一律 RETURN → 内网各段 DNS 全通;
    # 只有公网源才落到后面的 DROP(WAN 去绑定目标不变)。
    for _s in 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16; do
        iptables -t filter -A "$GUARD_CHAIN" -s "$_s" -j RETURN
    done
    # 管理员放开的端口优先 RETURN（必须在 DROP 之前）；默认空 = 纯一刀切
    for _p in $PLUGIN_LAN_GUARD_ALLOW_PORTS; do
        iptables -t filter -A "$GUARD_CHAIN" -p tcp --dport "$_p" -j RETURN
        iptables -t filter -A "$GUARD_CHAIN" -p udp --dport "$_p" -j RETURN
    done
    # [mgmt-no-lockout] 设备管理面/系统服务永不 DROP(排在所有 DROP 之前)。
    # 本 guard 只管「插件端口只 LAN 可达」, 不得罩住 iKuai 自身 Web 管理(443/80)与 SSH(22)——
    # 否则从 WAN/上游网段访问管理面被静默丢包, 设备自我锁死(2026-12-09 P0)。
    # 这些端口非插件端口, 本不该进本链作用域; 显式 RETURN 作为永不锁死的硬保险。
    for _p in 443 80 22; do
        iptables -t filter -A "$GUARD_CHAIN" -p tcp --dport "$_p" -j RETURN
    done
    # 一刀切 DROP = 全量端口表(TCP∪UDP) ∪ EXTRA，去重。
    # 每个端口同时下 tcp + udp 两条规则 —— 所有插件的 TCP/UDP 端口都不从
    # WAN/其它非 LAN 口可达；不区分协议，避免只封 TCP 漏 UDP。
    # ALLOW 中的端口前面已 RETURN，优先级由规则顺序保证。
    _seen=" "
    _drop=""
    for _p in $ALL_PLUGIN_TCP_PORTS $ALL_PLUGIN_UDP_PORTS $PLUGIN_LAN_GUARD_EXTRA_PORTS; do
        case "$_seen" in *" $_p "*) continue ;; esac
        _seen="$_seen$_p "; _drop="$_drop $_p"
    done
    for _p in $_drop; do
        iptables -t filter -A "$GUARD_CHAIN" -p tcp --dport "$_p" -j DROP
        iptables -t filter -A "$GUARD_CHAIN" -p udp --dport "$_p" -j DROP
    done
    # [mgmt-no-lockout] 已删除全端口 catch-all(-m conntrack --ctstate NEW -j DROP)。
    # 该兜底对「非 LAN 接口入站的所有 TCP/UDP 新建连接不区分端口一律 DROP」, 把设备自身
    # Web 管理 443/80、SSH 22、DNS 等系统服务也罩住 → 从 WAN/上游网段访问被静默丢包,
    # 设备自我锁死(P0)。且其依赖 conntrack(固件缺 libxt_conntrack.so)并不可靠。
    # 本 guard 作用域收敛为「仅插件端口表」: 插件端口只 LAN 可达; 设备管理面/系统服务
    # 到链尾自然 RETURN 回 INPUT 继续, 不受本链影响。插件动态/未来端口改由
    # port_sources.py 反向断言补进端口表覆盖, 而非全端口 DROP(避免误伤系统服务)。
    iptables -t filter -I INPUT -j "$GUARD_CHAIN"
}

lan_guard_all()
{
    # 先加载管理员在数据卷 config.sh 里配置的 ALLOW/EXTRA(若有), 再重建规则。
    # install.sh 已 source plugin_env.sh(其 export PLUGIN_ENV_CONFIG_FILE), 故此处能定位到该文件。
    lan_guard_config_load
    lan_guard_add
}
