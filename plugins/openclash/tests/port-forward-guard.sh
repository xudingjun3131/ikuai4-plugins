#!/bin/bash
# OpenClash v1.0.22 端口转发(DNAT)保护回归测试 —— 构建机桩驱动，只读、不改真机。
# 判据: 生成的规则集与 apply 下发的命令序列里，端口转发保护 RETURN 必须排在
# 兜底 REDIRECT / TPROXY 之前；BYPASS 与 LAN→公网接管规则保持原样。
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SCRIPT="$ROOT/script/transparent.sh"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
FAIL=0
ok(){ printf 'PASS  %s\n' "$1"; }
bad(){ printf 'FAIL  %s\n' "$1"; FAIL=$((FAIL+1)); }

mkdir -p "$TMP/data/logs" "$TMP/inst/ext" "$TMP/bin"
for f in libipt_REDIRECT.so libxt_TPROXY.so libxt_socket.so; do : > "$TMP/inst/ext/$f"; done

cat > "$TMP/data/config.yaml" <<'CFG'
redir-port: 7892
tproxy-port: 7893
dns:
  enable: true
  listen: 0.0.0.0:7874
CFG

# ip 桩: addr show / route show 给固定拓扑(路由器自身 3 个 IPv4 + 两条默认路由)
cat > "$TMP/bin/ip" <<'SH'
#!/bin/sh
case "$1 $2" in
  "addr show")
    cat <<'EOF'
1: lo: <LOOPBACK,UP> mtu 65536
    inet 127.0.0.1/8 scope host lo
2: lan1: <BROADCAST,UP> mtu 1500
    inet 192.168.9.1/24 brd 192.168.9.255 scope global lan1
3: wan1: <BROADCAST,UP> mtu 1500
    inet 203.0.113.7/24 brd 203.0.113.255 scope global wan1
4: wan2: <BROADCAST,UP> mtu 1500
    inet 198.51.100.9/30 scope global wan2
EOF
    ;;
  "route show")
    printf 'default via 203.0.113.1 dev wan1 metric 10\n'
    printf 'default via 198.51.100.10 dev wan2 metric 20\n'
    ;;
  *) : ;;
esac
exit 0
SH
# iptables / iptables-restore 桩: 只记录调用，不下发任何规则
cat > "$TMP/bin/iptables" <<'SH'
#!/bin/sh
[ -n "${IPT_CALLS:-}" ] && printf '%s\n' "$*" >> "$IPT_CALLS"
exit 0
SH
cp "$ROOT/tests/transparent_save_stub.sh" "$TMP/bin/iptables-save"
cp "$ROOT/tests/transparent_restore_stub.sh" "$TMP/bin/iptables-restore"
chmod +x "$TMP/bin/ip" "$TMP/bin/iptables" "$TMP/bin/iptables-save" "$TMP/bin/iptables-restore"

export OC_DATA_DIR="$TMP/data" OC_INSTALL_DIR="$TMP/inst"
export OC_IP="$TMP/bin/ip" OC_IPT="$TMP/bin/iptables" OC_IPTSAVE="$TMP/bin/iptables-save" OC_IPTRESTORE="$TMP/bin/iptables-restore"
export IPT_CALLS="$TMP/iptables.calls"
: > "$IPT_CALLS"

bash -n "$SCRIPT" && ok 'bash -n transparent.sh' || bad 'bash -n transparent.sh'

# ---- 1) validate 生成的规则集 ----
out=$(bash "$SCRIPT" validate 2>/dev/null)
printf '%s' "$out" | grep -q '"ok":true' && ok 'validate 返回 ok:true' || bad "validate 返回: $out"
R="$TMP/data/transparent.rules"
[ -f "$R" ] || bad '未生成规则集'
tcp_guard=$(grep -c -- '-A OPENCLASH_TCP -d 203.0.113.7/32 -j RETURN' "$R" 2>/dev/null || true)
udp_guard=$(grep -c -- '-A OPENCLASH_UDP -d 203.0.113.7/32 -j RETURN' "$R" 2>/dev/null || true)
wan_guard=$(grep -c -- '-A OPENCLASH_TCP -i wan1 -j RETURN' "$R" 2>/dev/null || true)
[ "$tcp_guard" -ge 1 ] && ok 'nat TCP 链含自身 WAN IP RETURN' || bad 'nat TCP 链缺自身 WAN IP RETURN'
[ "$udp_guard" -ge 1 ] && ok 'mangle UDP 链含自身 WAN IP RETURN' || bad 'mangle UDP 链缺自身 WAN IP RETURN'
[ "$wan_guard" -ge 1 ] && ok 'nat TCP 链含 WAN 口 RETURN' || bad 'nat TCP 链缺 WAN 口 RETURN'
# 保护规则必须早于兜底 REDIRECT / TPROXY
g=$(grep -n -- '-A OPENCLASH_TCP -d 203.0.113.7/32 -j RETURN' "$R" | head -1 | cut -d: -f1)
r=$(grep -n -- '-A OPENCLASH_TCP -p tcp -j REDIRECT' "$R" | head -1 | cut -d: -f1)
[ -n "$g" ] && [ -n "$r" ] && [ "$g" -lt "$r" ] && ok "TCP RETURN(第 $g 行) 早于 REDIRECT(第 $r 行)" || bad 'TCP RETURN 未排在 REDIRECT 之前'
gu=$(grep -n -- '-A OPENCLASH_UDP -d 203.0.113.7/32 -j RETURN' "$R" | head -1 | cut -d: -f1)
ru=$(grep -n -- '-A OPENCLASH_UDP -p udp -j TPROXY' "$R" | head -1 | cut -d: -f1)
[ -n "$gu" ] && [ -n "$ru" ] && [ "$gu" -lt "$ru" ] && ok "UDP RETURN(第 $gu 行) 早于 TPROXY(第 $ru 行)" || bad 'UDP RETURN 未排在 TPROXY 之前'
grep -q -- '-A OPENCLASH_TCP -d 192.168.0.0/16 -j RETURN' "$R" && ok 'BYPASS 私网 RETURN 保留' || bad 'BYPASS 私网 RETURN 丢失'

# ---- 2) apply 真实命令序列 ----
: > "$IPT_CALLS"
out=$(bash "$SCRIPT" apply 2>/dev/null)
printf '%s' "$out" | grep -q '"ok":true' && ok 'apply 返回 ok:true' || bad "apply 返回: $out"
C="$IPT_CALLS"
grep -q -- '-t nat -A OPENCLASH_TCP -d 203.0.113.7/32 -j RETURN' "$C" && ok 'apply 真下发自身 IP RETURN' || bad 'apply 未下发自身 IP RETURN'
grep -q -- '-t nat -A OPENCLASH_TCP -i wan1 -j RETURN' "$C" && ok 'apply 真下发 WAN 口 RETURN' || bad 'apply 未下发 WAN 口 RETURN'
grep -q -- '-t mangle -A OPENCLASH_UDP -d 203.0.113.7/32 -j RETURN' "$C" && ok 'apply 真下发 UDP 链 RETURN' || bad 'apply 未下发 UDP 链 RETURN'
ga=$(grep -n -- '-t nat -A OPENCLASH_TCP -d 203.0.113.7/32 -j RETURN' "$C" | head -1 | cut -d: -f1)
ra=$(grep -n -- '-t nat -A OPENCLASH_TCP -p tcp -j REDIRECT' "$C" | head -1 | cut -d: -f1)
[ -n "$ga" ] && [ -n "$ra" ] && [ "$ga" -lt "$ra" ] && ok "apply 命令序 RETURN(第 $ga 条) 早于 REDIRECT(第 $ra 条)" || bad 'apply 命令序 RETURN 未在 REDIRECT 之前'
# LAN→公网流量仍会走到 REDIRECT(没有被保护规则全量放行)
grep -q -- '-t nat -I PREROUTING 1 -p tcp -s 10.0.0.0/8 -j OPENCLASH_TCP' "$C" && ok 'PREROUTING 跳链仍下发(v1.0.25 私网源限定)' || bad 'PREROUTING 跳链未下发'

# ---- 3) status 只读回读字段 ----
out=$(bash "$SCRIPT" status 2>/dev/null)
printf '%s' "$out" | grep -q '"port_forward_guard":' && ok 'status 含 port_forward_guard 字段' || bad 'status 缺 port_forward_guard 字段'
printf '%s' "$out" | grep -q '"port_forward_guard_udp":' && ok 'status 含 port_forward_guard_udp 字段' || bad 'status 缺 port_forward_guard_udp 字段'

printf '\n结果: FAIL=%d\n' "$FAIL"
[ "$FAIL" -eq 0 ] || exit 1
exit 0
