#!/bin/bash
# [方案A] AdGuardHome 直接监听 53 时, OpenClash 必须让位, 不再抢 PREROUTING 的 53。
#
# 背景(2026-12-24 真机实证): 客户端 53 查询先命中 OpenClash 插在链首的
# OPENCLASH_DNS -> REDIRECT 到 mihomo 7874 -> mihomo 再以 nameserver
# 10.10.10.1:5353 转发给 AdGuardHome -> AdGuardHome 记录到的源 IP 恒为
# 10.10.10.1(路由器自身), 真实客户端身份丢失。
#
# 方案 A: AdGuardHome 直接 bind 53。则 53 的归属不能再靠 iptables 规则判断
# (AdGuard 不再下发任何 53 REDIRECT, 规则集里根本看不到它), 必须改为看
# 「谁在监听 53」。
#
# 本测试覆盖:
#  ① adguard 监听 53 时 -> 不创建 OPENCLASH_DNS 链, 不抢 53
#  ② adguard 不监听 53 时 -> 正常接管 53(不误让位)
#  ③ 让位时保留 LAN TCP 接管(不能整体瘫掉)
#  ④ 检测依据是监听态而非 iptables 规则态
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SCRIPT="$ROOT/script/transparent.sh"
TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT
FAIL=0; ok(){ echo "PASS  $1"; }; bad(){ echo "FAIL  $1"; FAIL=$((FAIL+1)); }
mkdir -p "$TMP/data/logs" "$TMP/inst/ext" "$TMP/bin"
for f in libipt_REDIRECT.so libxt_TPROXY.so libxt_socket.so; do : >"$TMP/inst/ext/$f"; done
cat >"$TMP/data/config.yaml" <<'CFG'
redir-port: 7892
tproxy-port: 7893
dns:
  enable: true
  listen: 0.0.0.0:7874
CFG
cat >"$TMP/bin/ip" <<'SH'
#!/bin/sh
case "$1 $2" in
 'addr show') echo '2: lan1: <BROADCAST,UP> mtu 1500'; echo '    inet 192.168.9.1/24 brd 192.168.9.255 scope global lan1';;
 'route show') echo 'default via 203.0.113.1 dev wan1 metric 10';;
esac
exit 0
SH
# iptables 桩: 场景由 IPT_SCENARIO 控制。注意「adguard 直连 53」场景下
# PREROUTING 里【没有任何 53 REDIRECT】—— 这正是本测试要覆盖的盲区。
cat >"$TMP/bin/iptables" <<'SH'
#!/bin/sh
[ -n "${IPT_CALLS:-}" ] && echo "$*" >>"$IPT_CALLS"
if [ "$*" = '-t nat -S' ] || [ "$*" = '-t nat -S PREROUTING' ];then
 case "${IPT_SCENARIO:-none}" in
  adguard) echo '-A PREROUTING -p udp -m udp --dport 53 -j REDIRECT --to-ports 5353';;
  netfence) echo '-A PREROUTING -j NETFENCE_DNS'; echo '-A NETFENCE_DNS -p udp --dport 53 -j REDIRECT --to-ports 1053';;
  own) echo '-A PREROUTING -p udp --dport 53 -s 192.168.0.0/16 -j OPENCLASH_DNS'; echo '-A OPENCLASH_DNS -p udp --dport 53 -j REDIRECT --to-ports 7874';;
 esac
fi
exit 0
SH
# netstat 桩: 模拟「谁在监听 53」。这是方案A 的判据来源。
cat >"$TMP/bin/netstat" <<'SH'
#!/bin/sh
case "$*" in
 *-lnt*|*-lnu*) echo "udp 0 0 0.0.0.0:${AG_LISTEN_PORT:-0} 0.0.0.0:*"; echo 'udp 0 0 192.168.9.1:7874 0.0.0.0:*';;
esac
exit 0
SH
cp "$ROOT/tests/transparent_save_stub.sh" "$TMP/bin/iptables-save"
cp "$ROOT/tests/transparent_restore_stub.sh" "$TMP/bin/iptables-restore"
chmod +x "$TMP/bin/ip" "$TMP/bin/iptables" "$TMP/bin/netstat" "$TMP/bin/iptables-save" "$TMP/bin/iptables-restore"
export OC_DATA_DIR="$TMP/data" OC_INSTALL_DIR="$TMP/inst" OC_IP="$TMP/bin/ip" OC_IPT="$TMP/bin/iptables" OC_IPTSAVE="$TMP/bin/iptables-save" OC_IPTRESTORE="$TMP/bin/iptables-restore" IPT_CALLS="$TMP/calls"
export PATH="$TMP/bin:$PATH"
bash -n "$SCRIPT" || bad 'bash -n transparent.sh'
run(){ : >"$IPT_CALLS"; rm -f "$OC_DATA_DIR/dns_owner_conflict"; OUT="$(bash "$SCRIPT" apply 2>/dev/null)"; }
# ① AdGuardHome 直接监听 53 -> 必须让位
AG_LISTEN_PORT=53 IPT_SCENARIO=none run
! grep -q -- '-N OPENCLASH_DNS' "$IPT_CALLS" && ok 'AdGuard 监听 53 时 OpenClash 不抢 53' || bad 'AdGuard 监听 53 时仍创建 DNS 链'
printf '%s' "$OUT" | grep -q '"dns_owner_conflict":1' && ok '让位状态标记为冲突' || bad "让位状态未标记: $OUT"
grep -q -- '-I PREROUTING 1 -p tcp -s 10.0.0.0/8 -j OPENCLASH_TCP' "$IPT_CALLS" && ok '让位时保留 LAN TCP 接管' || bad '让位时丢失 LAN TCP 接管'
# ② 无人监听 53 -> 正常接管
AG_LISTEN_PORT=0 IPT_SCENARIO=none run
grep -q -- '-N OPENCLASH_DNS' "$IPT_CALLS" && ok '无人监听 53 时正常接管' || bad '无人监听 53 时未接管'
printf '%s' "$OUT" | grep -q '"dns_owner_conflict":0' && ok '无人监听 53 时不误报冲突' || bad "误报冲突: $OUT"
# ③ 有人监听 5353(不是 53) -> 仍应正常接管 53
AG_LISTEN_PORT=5353 IPT_SCENARIO=none run
grep -q -- '-N OPENCLASH_DNS' "$IPT_CALLS" && ok '监听 5353 不影响接管 53' || bad '监听 5353 误让位'
# ④ 旧路径: 其他插件用 53 REDIRECT 规则占用(非监听态) -> 仍应让位
AG_LISTEN_PORT=0 IPT_SCENARIO=adguard run
! grep -q -- '-N OPENCLASH_DNS' "$IPT_CALLS" && ok '他方 53 REDIRECT 规则仍让位' || bad '他方 53 REDIRECT 规则未让位'
printf '结果: FAIL=%d\n' "$FAIL"; [ "$FAIL" -eq 0 ] || exit 1
