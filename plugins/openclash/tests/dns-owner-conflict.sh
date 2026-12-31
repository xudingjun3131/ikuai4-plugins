#!/bin/bash
# DNS 单 owner 组合回归：AdGuard/NetFence 已接管时只跳过 OpenClash DNS，TCP 继续。
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)";SCRIPT="$ROOT/script/transparent.sh";TMP="$(mktemp -d)";trap 'rm -rf "$TMP"' EXIT
FAIL=0;ok(){ echo "PASS  $1";};bad(){ echo "FAIL  $1";FAIL=$((FAIL+1));}
mkdir -p "$TMP/data/logs" "$TMP/inst/ext" "$TMP/bin"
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
[ -n "${IPT_CALLS:-}" ] && echo "$*" >>"$IPT_CALLS"
if [ "$*" = '-t nat -S' ] || [ "$*" = '-t nat -S PREROUTING' ];then
 case "${IPT_SCENARIO:-none}" in
  adguard) echo '-A PREROUTING -p udp -m udp --dport 53 -j REDIRECT --to-ports 5353';;
  netfence) echo '-A PREROUTING -j NETFENCE_DNS';echo '-A NETFENCE_DNS -p udp --dport 53 -j REDIRECT --to-ports 1053';;
  custom) echo '-A PREROUTING -j OTHER_DNS';echo '-A OTHER_DNS -p tcp --dport 53 -j REDIRECT --to-ports 10553';;
  own) echo '-A PREROUTING -p udp --dport 53 -s 192.168.0.0/16 -j OPENCLASH_DNS';echo '-A OPENCLASH_DNS -p udp --dport 53 -j REDIRECT --to-ports 7874';;
 esac
fi
exit 0
SH
cp "$ROOT/tests/transparent_save_stub.sh" "$TMP/bin/iptables-save"
cp "$ROOT/tests/transparent_restore_stub.sh" "$TMP/bin/iptables-restore"
chmod +x "$TMP/bin/ip" "$TMP/bin/iptables" "$TMP/bin/iptables-save" "$TMP/bin/iptables-restore"
export OC_DATA_DIR="$TMP/data" OC_INSTALL_DIR="$TMP/inst" OC_IP="$TMP/bin/ip" OC_IPT="$TMP/bin/iptables" OC_IPTSAVE="$TMP/bin/iptables-save" OC_IPTRESTORE="$TMP/bin/iptables-restore" IPT_CALLS="$TMP/calls"
bash -n "$SCRIPT" || bad 'bash -n transparent.sh'
for scene in adguard netfence custom own none;do
 : >"$IPT_CALLS";rm -f "$OC_DATA_DIR/dns_owner_conflict"
 OUT=$(IPT_SCENARIO=$scene bash "$SCRIPT" apply 2>/dev/null)
 case $scene in
  adguard|netfence|custom)
   printf '%s' "$OUT"|grep -q '"dns_owner_conflict":1' && ok "$scene 标记 DNS 冲突" || bad "$scene 输出: $OUT"
   ! grep -q -- '-N OPENCLASH_DNS' "$IPT_CALLS" && ok "$scene 未抢 53" || bad "$scene 仍创建 DNS 链"
   grep -q -- '-I PREROUTING 1 -p tcp -s 10.0.0.0/8 -j OPENCLASH_TCP' "$IPT_CALLS" && ok "$scene 保留 LAN TCP" || bad "$scene 丢失 LAN TCP"
   [ -f "$OC_DATA_DIR/dns_owner_conflict" ] && ok "$scene 冲突状态落盘" || bad "$scene 未落冲突状态"
  ;;
  own|none)
   printf '%s' "$OUT"|grep -q '"dns_owner_conflict":0' && ok "$scene 不误报冲突" || bad "$scene 输出: $OUT"
   grep -q -- '-N OPENCLASH_DNS' "$IPT_CALLS" && ok "$scene 正常启用 DNS" || bad "$scene 未启用 DNS"
  ;;
 esac
done
# enable=false 但保留 listen 时不得把 LAN 53 引到未启用 DNS。
cp "$TMP/data/config.yaml" "$TMP/data/config.enabled";sed -i 's/enable: true/enable: false/' "$TMP/data/config.yaml"
: >"$IPT_CALLS";OUT=$(IPT_SCENARIO=none bash "$SCRIPT" apply 2>/dev/null)
! grep -q -- '-N OPENCLASH_DNS' "$IPT_CALLS" && ok 'dns.enable=false 不下发 DNS' || bad 'enable=false 仍创建 DNS 链'
grep -q -- '-I PREROUTING 1 -p tcp -s 10.0.0.0/8 -j OPENCLASH_TCP' "$IPT_CALLS" && ok 'enable=false 仍保留 LAN TCP' || bad 'enable=false 丢失 LAN TCP'
cp "$TMP/data/config.enabled" "$TMP/data/config.yaml"
printf '结果: FAIL=%d\n' "$FAIL";[ "$FAIL" -eq 0 ] || exit 1
