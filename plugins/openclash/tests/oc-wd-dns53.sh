#!/bin/bash
# [方案A] watchdog tick 必须真的在 53 归属漂移时重跑 apply, 并落盘归属状态。
#
# 背景: do_apply 的让位判定只在 apply 那一瞬间成立。若 OpenClash 先启动
# (53 还没人监听 -> 接管), 之后 AdGuardHome 才起来独占 53, OPENCLASH_DNS
# 仍留在 PREROUTING 链首抢 53 -> 客户端查询被绕一圈 -> AdGuardHome 看到的
# 源 IP 不是真实客户端。必须靠 watchdog 边沿对账补上。
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
WD="$ROOT/script/oc_watchdog.sh"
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
cat >"$TMP/bin/iptables" <<'SH'
#!/bin/sh
[ -n "${IPT_CALLS:-}" ] && echo "$*" >>"$IPT_CALLS"
if [ "$*" = '-t nat -S' ] || [ "$*" = '-t nat -S PREROUTING' ];then
 case "${IPT_SCENARIO:-none}" in
  own) echo '-A PREROUTING -p udp --dport 53 -s 192.168.0.0/16 -j OPENCLASH_DNS'; echo '-A OPENCLASH_DNS -p udp --dport 53 -j REDIRECT --to-ports 7874';;
 esac
fi
exit 0
SH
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
bash -n "$WD" || bad 'bash -n oc_watchdog.sh'
# 场景: 上次归属=takeover(接管中), 现在 53 被 AdGuard 监听 -> 应重新 apply
printf 'takeover' > "$TMP/data/dns53_owner.state"
: > "$IPT_CALLS"
AG_LISTEN_PORT=53 bash "$WD" tick >/dev/null 2>&1
grep -q -- '-N OPENCLASH_DNS' "$IPT_CALLS" && bad '漂移后仍创建 DNS 链(未让位)' || ok '漂移后 apply 已让位, 不再创建 DNS 链'
grep -q -- '-I PREROUTING 1 -p tcp -s 10.0.0.0/8 -j OPENCLASH_TCP' "$IPT_CALLS" && ok '让位时 LAN TCP 接管保留' || bad '让位时丢了 LAN TCP 接管'
[ "$(cat "$TMP/data/dns53_owner.state" 2>/dev/null)" = "standby" ] && ok '归属状态落盘为 standby' || bad '归属状态未落盘: '"$(cat "$TMP/data/dns53_owner.state" 2>/dev/null)"
grep -q 'DNS 53 归属漂移' "$TMP/data/logs/engine.log" 2>/dev/null && ok '漂移事件写入 engine.log' || bad '漂移事件未记录'
# 幂等: 再跑一次(状态已一致) -> 不应再触发 apply
: > "$IPT_CALLS"
AG_LISTEN_PORT=53 bash "$WD" tick >/dev/null 2>&1
grep -q -- '-I PREROUTING 1 -p tcp -s 10.0.0.0/8 -j OPENCLASH_TCP' "$IPT_CALLS" && bad '状态一致时仍重跑 apply' || ok '状态一致时不重复 apply'
printf '结果: FAIL=%d\n' "$FAIL"; [ "$FAIL" -eq 0 ] || exit 1
