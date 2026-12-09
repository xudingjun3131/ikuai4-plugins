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
ALL_PLUGIN_TCP_PORTS="18060 18061 18062 18070 18071 18072 18080 18081 18082 \
18110 18111 19091 9090 7890 7892 7893 7874 19092 3000 2222 9999 6353 7088 \
8897 1688 1723 9876 8090 1053 7000 7001 880 4443 8024 29888 29889 60650 5912 \
6060 8080 10022 16601"
ALL_PLUGIN_UDP_PORTS="53 5353 6353 41641"

# 管理员可控（空格分隔，运行时由插件配置/页面注入）：
#   ALLOW = 要从 WAN 放开的端口(自己做端口转发/公网服务时), 优先级高于 DROP；
#   EXTRA = 插件自定义端口, 追加进一刀切 DROP。
# 默认都为空 = 纯一刀切, 不留任何例外。
PLUGIN_LAN_GUARD_ALLOW_PORTS=${PLUGIN_LAN_GUARD_ALLOW_PORTS:-}
PLUGIN_LAN_GUARD_EXTRA_PORTS=${PLUGIN_LAN_GUARD_EXTRA_PORTS:-}

# 取指定 LAN 逻辑口的 IPv4；取不到安全失败回 127.0.0.1（绝不回 0.0.0.0）
lan_bind_addr()
{
    _iface=${1:-$PLUGIN_BIND_LAN}
    _ip=$(ip -o -4 addr show dev "$_iface" 2>/dev/null \
          | awk '{print $4}' | cut -d/ -f1 | grep -vE '^(169\.254|127|0|255)\.' | head -1)
    [ -n "$_ip" ] && { printf '%s\n' "$_ip"; return 0; }
    printf '%s\n' 127.0.0.1
    return 1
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
    # 管理员放开的端口优先 RETURN（必须在 DROP 之前）；默认空 = 纯一刀切
    for _p in $PLUGIN_LAN_GUARD_ALLOW_PORTS; do
        iptables -t filter -A "$GUARD_CHAIN" -p tcp --dport "$_p" -j RETURN
        iptables -t filter -A "$GUARD_CHAIN" -p udp --dport "$_p" -j RETURN
    done
    # 一刀切 DROP = 全量端口表 ∪ EXTRA（去重；ALLOW 中的端口也会被 DROP，
    # 但前面已 RETURN，所以不生效 DROP —— 优先级由规则顺序保证）
    _seen=" "
    _drop_tcp=""
    for _p in $ALL_PLUGIN_TCP_PORTS $PLUGIN_LAN_GUARD_EXTRA_PORTS; do
        case "$_seen" in *" $_p "*) continue ;; esac
        _seen="$_seen$_p "; _drop_tcp="$_drop_tcp $_p"
    done
    _seen=" "
    _drop_udp=""
    for _p in $ALL_PLUGIN_UDP_PORTS $PLUGIN_LAN_GUARD_EXTRA_PORTS; do
        case "$_seen" in *" $_p "*) continue ;; esac
        _seen="$_seen$_p "; _drop_udp="$_drop_udp $_p"
    done
    for _p in $_drop_tcp; do
        iptables -t filter -A "$GUARD_CHAIN" -p tcp --dport "$_p" -j DROP
    done
    for _p in $_drop_udp; do
        iptables -t filter -A "$GUARD_CHAIN" -p udp --dport "$_p" -j DROP
    done
    iptables -t filter -I INPUT -j "$GUARD_CHAIN"
}

lan_guard_all()
{
    lan_guard_add
}
