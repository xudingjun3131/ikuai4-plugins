#!/bin/bash
# 有状态终态回归：三次 apply 幂等、他方规则保留、失败不预撤、后续可收敛。
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)";SCRIPT="$ROOT/script/transparent.sh"
TMP="$(mktemp -d)";trap 'rm -rf "$TMP"' EXIT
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
cat >"$TMP/state.json" <<'JSON'
{"tables":{"nat":{"PREROUTING":["-A PREROUTING -p tcp -j RUNHOOKS_REDIRECT","-A PREROUTING -p tcp -j OPENCLASH_TCP","-A PREROUTING -p tcp -j OPENCLASH_TCP","-A PREROUTING -p tcp -s 10.0.0.0/8 -j OPENCLASH_TCP","-A PREROUTING -p udp -m udp --dport 53 -s 10.0.0.0/8 -j OPENCLASH_DNS","-A PREROUTING -p tcp -m tcp --dport 443 -d 203.0.113.8/32 -j DNAT --to-destination 192.168.9.8:443"],"RUNHOOKS_REDIRECT":["-A RUNHOOKS_REDIRECT -p tcp -j REDIRECT --to-ports 18062"],"OPENCLASH_TCP":["-A OPENCLASH_TCP -p tcp -j REDIRECT --to-ports 7892"],"OPENCLASH_DNS":[]},"mangle":{"PREROUTING":["-A PREROUTING -j OPENCLASH_UDP"],"OPENCLASH_UDP":[]},"filter":{"INPUT":["-A INPUT -j OPENCLASH_WAN_GUARD"],"OPENCLASH_WAN_GUARD":["-A OPENCLASH_WAN_GUARD -i wan1 -p tcp -m tcp --dport 7890 -j DROP"]}}}
JSON
ln -s "$ROOT/tests/iptables_stateful.py" "$TMP/bin/iptables"
ln -s "$ROOT/tests/iptables_stateful.py" "$TMP/bin/iptables-save"
ln -s "$ROOT/tests/iptables_stateful.py" "$TMP/bin/iptables-restore"
chmod +x "$TMP/bin/ip" "$ROOT/tests/iptables_stateful.py"
export MOCK_IPT_STATE="$TMP/state.json" OC_DATA_DIR="$TMP/data" OC_INSTALL_DIR="$TMP/inst"
export OC_IP="$TMP/bin/ip" OC_IPT="$TMP/bin/iptables" OC_IPTSAVE="$TMP/bin/iptables-save" OC_IPTRESTORE="$TMP/bin/iptables-restore" OC_NET_LOCK="$TMP/net.lock"
for i in 1 2 3;do
 OUT=$(bash "$SCRIPT" apply 2>/dev/null);rc=$?
 [ "$rc" -eq 0 ] && printf '%s' "$OUT"|grep -q '"ok":true' && ok "第 $i 次 apply 成功" || bad "第 $i 次 apply: rc=$rc $OUT"
done
python3 - "$TMP/state.json" <<'PY'
import json,sys
s=json.load(open(sys.argv[1]));t=s['tables'];nat=t['nat']['PREROUTING'];mangle=t['mangle']['PREROUTING']
errors=[]
for src in ('10.0.0.0/8','172.16.0.0/12','192.168.0.0/16'):
 expected='-A PREROUTING -p tcp -s '+src+' -j OPENCLASH_TCP'
 if nat.count(expected)!=1:errors.append('TCP '+src+' count='+str(nat.count(expected)))
 for proto in ('udp','tcp'):
  expected='-A PREROUTING -p '+proto+' -m '+proto+' --dport 53 -s '+src+' -j OPENCLASH_DNS'
  if nat.count(expected)!=1:errors.append('DNS '+proto+' '+src+' count='+str(nat.count(expected)))
 expected='-A PREROUTING -s '+src+' -j OPENCLASH_UDP'
 if mangle.count(expected)!=1:errors.append('UDP '+src+' count='+str(mangle.count(expected)))
if '-A PREROUTING -p tcp -j OPENCLASH_TCP' in nat:errors.append('旧裸 TCP 跳链残留')
if '-A PREROUTING -j OPENCLASH_UDP' in mangle:errors.append('旧裸 UDP 跳链残留')
if nat.count('-A PREROUTING -p tcp -j RUNHOOKS_REDIRECT')!=1:errors.append('NetLoom 跳链数量变化')
if '-A PREROUTING -p tcp -m tcp --dport 443 -d 203.0.113.8/32 -j DNAT --to-destination 192.168.9.8:443' not in nat:errors.append('固件 DNAT 丢失')
if t['nat']['RUNHOOKS_REDIRECT']!=['-A RUNHOOKS_REDIRECT -p tcp -j REDIRECT --to-ports 18062']:errors.append('NetLoom 链内容变化')
if 'OPENCLASH_WAN_GUARD' in t['filter']:errors.append('历史 WAN guard 未删')
if len(t['nat']['OPENCLASH_TCP'])<2:errors.append('TCP 链未重建')
if len(t['nat']['OPENCLASH_DNS'])!=2:errors.append('DNS 链不是双协议')
if len(t['mangle']['OPENCLASH_UDP'])<2:errors.append('UDP 链未重建')
print('STATEFUL_ASSERTIONS', 'PASS' if not errors else 'FAIL')
for e in errors:print('STATE_ERROR',e)
sys.exit(1 if errors else 0)
PY
[ $? -eq 0 ] && ok '三次后自有跳链幂等且他方规则不变' || bad '三次后终态不符合预期'
cp "$TMP/state.json" "$TMP/state.before-fail";cp "$TMP/data/transparent.state" "$TMP/active.before-fail"
set +e
OUT=$(MOCK_RESTORE_FAIL=1 bash "$SCRIPT" apply 2>/dev/null);rc=$?
set +e
[ "$rc" -ne 0 ] && printf '%s' "$OUT"|grep -q '批量规则下发失败' && ok '真实 restore 失败明确返回失败' || bad "restore 失败输出: rc=$rc $OUT"
cmp -s "$TMP/state.json" "$TMP/state.before-fail" && ok 'restore 失败未预撤/改写规则' || bad 'restore 失败仍改动规则'
cmp -s "$TMP/data/transparent.state" "$TMP/active.before-fail" && ok 'restore 失败未伪造新 active 状态' || bad 'restore 失败写入 active'
OUT=$(bash "$SCRIPT" apply 2>/dev/null);rc=$?
[ "$rc" -eq 0 ] && printf '%s' "$OUT"|grep -q '"ok":true' && ok '失败后下一次 apply 可收敛' || bad '失败后无法恢复'
printf '结果: FAIL=%d\n' "$FAIL";[ "$FAIL" -eq 0 ] || exit 1
