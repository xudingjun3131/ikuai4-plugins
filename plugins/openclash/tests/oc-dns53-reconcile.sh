#!/bin/bash
# [方案A] 53 归属的持续对账: AdGuard 独占 53 后, OpenClash 必须让位;
# 且该让位不能只在 apply 那一瞬间判定 —— AdGuard 可能后启动。
#
# 覆盖:
#  ① 状态漂移(上次接管 53, 现在 53 被监听) -> 需要重新 apply 让位
#  ② 状态一致(上次也让位了) -> 不重复 apply, 不空转
#  ③ 无人监听 53 且上次也接管 -> 不需要动作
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
bash -n "$SCRIPT" || bad 'bash -n transparent.sh'
run_rec(){ AG_LISTEN_PORT="$1" bash "$SCRIPT" dns53-reconcile "$2" 2>/dev/null; }
OUT=$(run_rec 53 "takeover")
printf '%s' "$OUT" | grep -q '"need_reapply":1' && ok '状态漂移时需重新 apply 让位' || bad "漂移未识别: $OUT"
OUT=$(run_rec 53 "standby")
printf '%s' "$OUT" | grep -q '"need_reapply":0' && ok '状态一致时不重复 apply' || bad "一致时仍要 apply: $OUT"
OUT=$(run_rec 0 "takeover")
printf '%s' "$OUT" | grep -q '"need_reapply":0' && ok '无人监听 53 时不动作' || bad "无人监听仍要 apply: $OUT"
OUT=$(run_rec 0 "standby")
printf '%s' "$OUT" | grep -q '"need_reapply":1' && ok '53 空出后需恢复接管' || bad "未识别需恢复: $OUT"
printf '结果: FAIL=%d\n' "$FAIL"; [ "$FAIL" -eq 0 ] || exit 1
