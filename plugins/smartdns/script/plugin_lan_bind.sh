#!/bin/sh
# plugin_lan_bind.sh — 全插件统一「默认只绑 lan1」helper（供各插件 service.sh source）
#
# 「默认只绑定 lan1 口」= 两类动作：
#   (1) 能指定监听地址的服务 -> lan_bind_addr() 取 lan1 的 IPv4 直接 bind；
#   (2) 透明 REDIRECT 目标 / 第三方无 bind 选项的二进制 -> 监听必须保持 0.0.0.0
#       （绑单 IP 会让 REDIRECT 后的目的地址对不上，功能直接坏），改由
#       lan_guard_add() 在 INPUT 链「非 lan1 入站一律 DROP」达到同等效果。
# lo 显式放行，避免打断本机 127.0.0.1 回环 API。
# 取不到 lan1 地址一律安全失败回退 127.0.0.1，绝不回退 0.0.0.0。
PLUGIN_BIND_LAN=${PLUGIN_BIND_LAN:-lan1}
GUARD_CHAIN=PLUGIN_LAN_GUARD

lan_bind_addr()
{
    _iface=$1
    [ -n "$_iface" ] || _iface=$PLUGIN_BIND_LAN
    _ip=$(ip -o -4 addr show dev "$_iface" 2>/dev/null \
          | awk '{print $4}' | cut -d/ -f1 | grep -vE '^(169\.254|127|0|255)\.' | head -1)
    [ -n "$_ip" ] && { printf '%s\n' "$_ip"; return 0; }
    printf '%s\n' 127.0.0.1
    return 1
}

# 回读「现在绑在哪个 lan 口」：接口名 + 实际地址，供 show 动作输出到页面
lan_bind_show()
{
    _a=$(lan_bind_addr)
    printf '{"bindIface":"%s","bindAddr":"%s"}\n' "$PLUGIN_BIND_LAN" "$_a"
}

# 通用防护：非 lan1 入站（含 WAN 与其它 LAN/VLAN）对这些端口一律 DROP；幂等、可撤销
lan_guard_add()
{
    # [safety] lan1 接口不存在时绝不挂规则: "! -i lan1" 会恒为真 -> 所有入站
    # 被 DROP, 设备直接失联。真机接口名可能是 br0/eth1 等, 必须以实际为准。
    ip link show dev "$PLUGIN_BIND_LAN" >/dev/null 2>&1 || return 1
    iptables -t filter -N "$GUARD_CHAIN" 2>/dev/null
    iptables -t filter -C INPUT -j "$GUARD_CHAIN" 2>/dev/null || \
        iptables -t filter -I INPUT -j "$GUARD_CHAIN"
    iptables -t filter -C "$GUARD_CHAIN" -i lo -j RETURN 2>/dev/null || \
        iptables -t filter -I "$GUARD_CHAIN" 1 -i lo -j RETURN
    for _p in "$@"; do
        case "$_p" in
            *:*) _proto=${_p%%:*}; _port=${_p##*:} ;;
            *)   _proto=tcp;       _port=$_p ;;
        esac
        iptables -t filter -C "$GUARD_CHAIN" ! -i "$PLUGIN_BIND_LAN" \
            -p "$_proto" --dport "$_port" -j DROP 2>/dev/null || \
        iptables -t filter -A "$GUARD_CHAIN" ! -i "$PLUGIN_BIND_LAN" \
            -p "$_proto" --dport "$_port" -j DROP
    done
}

lan_guard_del()
{
    iptables -t filter -D INPUT -j "$GUARD_CHAIN" 2>/dev/null
    iptables -t filter -F "$GUARD_CHAIN" 2>/dev/null
    iptables -t filter -X "$GUARD_CHAIN" 2>/dev/null
    true
}

# 本地服务端口：默认全部只从 lan1 可达
ALL_PLUGIN_TCP_PORTS="18060 18061 18062 18070 18071 18072 18080 18081 18082 \
18110 18111 19091 9090 7890 7892 7874 19092 3000 2222 9999 6353 7088 \
8897 1688 1723 9876 8090 1053"
ALL_PLUGIN_UDP_PORTS="53 5353 6353"
# [wan-service-whitelist] 这类插件的用途就是公网接入/组网，一刀切 DROP 会打断功能：
# frps 7000(FRP服务端) / nps 880,4443,8024(NPS服务端) / vnts 29888,29889(VNT服务端)
# tailscale 41641(WireGuard UDP) / gecoos 60650 / vremote 5912(rtty) / vnt,zerotier,openp2p(随机端口)
# 默认不纳入 guard；是否也收紧由群主定，不擅自替产线做决定。
WAN_SERVICE_PORTS="7000 880 4443 8024 29888 29889 60650 5912"
lan_guard_all()
{
    lan_guard_add $ALL_PLUGIN_TCP_PORTS
    for _p in $ALL_PLUGIN_UDP_PORTS; do lan_guard_add udp:$_p; done
}
