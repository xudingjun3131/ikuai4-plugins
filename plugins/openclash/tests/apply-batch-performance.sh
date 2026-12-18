#!/bin/bash
# v1.0.34.5 apply 性能与多插件规则保留回归。
# 旧实现逐条 fork/exec iptables；此桩给每次调用固定 20ms 成本，并用调用数
# 作确定性门禁。实际下发必须是 save 一次 + restore --noflush 批量事务。
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)";SCRIPT="$ROOT/script/transparent.sh"
TMP="$(mktemp -d)";trap 'if [ "${KEEP_TMP:-0}" = 1 ];then echo "TMP=$TMP";else rm -rf "$TMP";fi' EXIT
FAIL=0;ok(){ echo "PASS  $1";};bad(){ echo "FAIL  $1";FAIL=$((FAIL+1));}
mkdir -p "$TMP/data/logs" "$TMP/inst/ext" "$TMP/bin" "$TMP/restores"
for f in libipt_REDIRECT.so libxt_TPROXY.so libxt_socket.so;do : >"$TMP/inst/ext/$f";done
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
 'addr show') echo '2: lan1: <BROADCAST,UP> mtu 1500';echo '    inet 192.168.9.1/24 brd 192.168.9.255 scope global lan1';;
 'route show') echo 'default via 203.0.113.1 dev wan1 metric 10';;
esac
exit 0
SH
cat >"$TMP/bin/iptables" <<'SH'
#!/bin/sh
echo "$*" >>"$IPT_CALLS"
[ "${IPT_STUB_DELAY:-0}" = 0 ] || sleep "$IPT_STUB_DELAY"
if [ "$*" = '-t nat -S PREROUTING' ];then
 echo '-P PREROUTING ACCEPT'
 echo '-A PREROUTING -p tcp -j RUNHOOKS_REDIRECT'
 echo '-A PREROUTING -p tcp -j OPENCLASH_TCP'
 echo '-A PREROUTING -p tcp -s 10.0.0.0/8 -j OPENCLASH_TCP'
 echo '-A PREROUTING -p udp -m udp --dport 53 -s 10.0.0.0/8 -j OPENCLASH_DNS'
fi
exit 0
SH
cat >"$TMP/bin/iptables-save" <<'SH'
#!/bin/sh
echo SAVE >>"$IPT_SAVE_CALLS"
[ "${IPT_STUB_DELAY:-0}" = 0 ] || sleep "$IPT_STUB_DELAY"
cat <<'EOF'
*nat
:PREROUTING ACCEPT [0:0]
:RUNHOOKS_REDIRECT - [0:0]
:OPENCLASH_TCP - [0:0]
:OPENCLASH_DNS - [0:0]
-A PREROUTING -p tcp -j RUNHOOKS_REDIRECT
-A PREROUTING -p tcp -j OPENCLASH_TCP
-A PREROUTING -p tcp -j OPENCLASH_TCP
-A PREROUTING -p tcp -s 10.0.0.0/8 -j OPENCLASH_TCP
-A PREROUTING -p udp -m udp --dport 53 -s 10.0.0.0/8 -j OPENCLASH_DNS
-A RUNHOOKS_REDIRECT -p tcp -j REDIRECT --to-ports 18062
-A OPENCLASH_TCP -p tcp -j REDIRECT --to-ports 7892
COMMIT
*mangle
:PREROUTING ACCEPT [0:0]
:OPENCLASH_UDP - [0:0]
-A PREROUTING -j OPENCLASH_UDP
COMMIT
*filter
:INPUT ACCEPT [0:0]
:OPENCLASH_WAN_GUARD - [0:0]
-A INPUT -j OPENCLASH_WAN_GUARD
-A OPENCLASH_WAN_GUARD -i wan1 -p tcp -m tcp --dport 7890 -j DROP
COMMIT
EOF
SH
cat >"$TMP/bin/iptables-restore" <<'SH'
#!/bin/sh
echo "$*" >>"$IPT_RESTORE_CALLS"
[ "${IPT_STUB_DELAY:-0}" = 0 ] || sleep "$IPT_STUB_DELAY"
for f in "$@";do :;done
n=0;[ ! -f "$RESTORE_COUNT" ] || n=$(cat "$RESTORE_COUNT");n=$((n+1));echo "$n" >"$RESTORE_COUNT"
cp "$f" "$RESTORE_DIR/$n.rules"
if [ "${REAL_IPTRESTORE_TEST:-0}" = 1 ];then
 case " $* " in
  *' --test '*) env -u XTABLES_LIBDIR /usr/sbin/iptables-restore "$@" || exit $?;;
 esac
fi
exit 0
SH
chmod +x "$TMP/bin/ip" "$TMP/bin/iptables" "$TMP/bin/iptables-save" "$TMP/bin/iptables-restore"
export OC_DATA_DIR="$TMP/data" OC_INSTALL_DIR="$TMP/inst" OC_IP="$TMP/bin/ip" OC_IPT="$TMP/bin/iptables"
export OC_IPTSAVE="$TMP/bin/iptables-save" OC_IPTRESTORE="$TMP/bin/iptables-restore" OC_NET_LOCK="$TMP/net.lock"
export IPT_CALLS="$TMP/iptables.calls" IPT_SAVE_CALLS="$TMP/save.calls" IPT_RESTORE_CALLS="$TMP/restore.calls"
export RESTORE_COUNT="$TMP/restore.count" RESTORE_DIR="$TMP/restores" IPT_STUB_DELAY=0.02
: >"$IPT_CALLS";: >"$IPT_SAVE_CALLS";: >"$IPT_RESTORE_CALLS"
start=$SECONDS
OUT=$(bash "$SCRIPT" apply 2>/dev/null)
elapsed=$((SECONDS-start))
printf '%s' "$OUT"|grep -q '"ok":true' && ok 'apply 返回 ok:true' || bad "apply 输出: $OUT"
[ -f "$TMP/data/transparent.state" ] && ok 'state 已落盘' || bad 'state 未落盘'
printf '%s' "$OUT"|grep -q '"rules_active":1' && ok 'status rules_active=1' || bad 'status 未激活'
IPT_N=$(wc -l <"$IPT_CALLS");SAVE_N=$(wc -l <"$IPT_SAVE_CALLS");RESTORE_N=$(wc -l <"$IPT_RESTORE_CALLS")
echo "METRIC iptables=$IPT_N save=$SAVE_N restore=$RESTORE_N elapsed=${elapsed}s delay_per_call=0.02s"
[ "$IPT_N" -le 12 ] && ok "iptables 调用数 $IPT_N <= 12" || bad "仍逐条下发: iptables=$IPT_N"
[ "$SAVE_N" -eq 1 ] && ok '现有规则仅快照一次' || bad "iptables-save 次数=$SAVE_N"
[ "$RESTORE_N" -eq 2 ] && ok '一次 --test + 一次实际 restore' || bad "restore 次数=$RESTORE_N"
[ "$(grep -c -- '--noflush' "$IPT_RESTORE_CALLS" || true)" -eq 2 ] && ok '两次 restore 均 --noflush，不全表覆盖' || bad 'restore 缺 --noflush'
LIVE="$TMP/data/transparent.live.rules"
[ -f "$LIVE" ] || bad '缺批量事务文件'
[ "$(grep -c -- '^-D PREROUTING -p tcp -j OPENCLASH_TCP$' "$LIVE" 2>/dev/null || true)" -eq 2 ] && ok '重复旧 TCP 跳链逐条删除' || bad '重复旧 TCP 跳链未完整删除'
grep -q -- '^-D PREROUTING -p tcp -s 10.0.0.0/8 -j OPENCLASH_TCP$' "$LIVE" && ok '带私网源旧跳链删除' || bad '带源旧跳链未删'
grep -q -- '^-D PREROUTING -j OPENCLASH_UDP$' "$LIVE" && ok 'mangle 旧 UDP 跳链删除' || bad 'mangle 旧 UDP 跳链未删'
grep -q -- '^-I PREROUTING 1 -p tcp -s 10.0.0.0/8 -j OPENCLASH_TCP$' "$LIVE" && ok '新 TCP 跳链在事务内' || bad '新 TCP 跳链缺失'
grep -q -- '^-A OPENCLASH_DNS -p tcp -m tcp --dport 53 -j REDIRECT --to-ports 7874$' "$LIVE" && ok 'DNS 规则在事务内' || bad 'DNS 规则缺失'
! grep -q -- 'RUNHOOKS_REDIRECT' <(grep -E '^-[DFX]' "$LIVE") && ok '不删除/清空 NetLoom 链' || bad '事务误伤 NetLoom'
! grep -q -- '^-A INPUT -j OPENCLASH_WAN_GUARD' "$LIVE" && ! grep -q -- '^-A OPENCLASH_WAN_GUARD .*DROP' "$LIVE" && ok '不重建 admin 已撤除的 WAN DROP' || bad 'WAN DROP 被重建'
grep -q -- '^-D INPUT -j OPENCLASH_WAN_GUARD$' "$LIVE" && ok '历史 WAN guard 批量清理' || bad '历史 WAN guard 未清理'
printf '结果: FAIL=%d\n' "$FAIL";[ "$FAIL" -eq 0 ] || exit 1
