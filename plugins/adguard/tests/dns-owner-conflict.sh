#!/bin/bash
set -u
ROOT=$(cd "$(dirname "$0")/.." && pwd);TMP=$(mktemp -d);trap 'rm -rf "$TMP"' EXIT
FAIL=0;ok(){ echo "PASS $1";};bad(){ echo "FAIL $1";FAIL=$((FAIL+1));}
mkdir -p "$TMP/bin" "$TMP/config/adguard" "$TMP/install" "$TMP/work"
ln -s "$ROOT/tests/mock_iptables.py" "$TMP/bin/iptables";ln -s "$ROOT/tests/mock_iptables.py" "$TMP/bin/ip6tables"
cat >"$TMP/bin/netstat" <<'SH'
#!/bin/sh
[ "${AG_LISTEN:-1}" = 1 ] || exit 0
case "$*" in *-lnt*|*-lnu*) echo "tcp 0 0 192.168.9.1:${AG_STUB_PORT:-15353} 0.0.0.0:* LISTEN";; esac
SH
chmod +x "$TMP/bin/netstat"
cat >"$TMP/config/adguard/AdGuardHome.yaml" <<'YAML'
dns:
  bind_hosts:
    - 192.168.9.1
  port: 15353
YAML
export PATH="$TMP/bin:$PATH" EXT_PLUGIN_CONFIG_DIR="$TMP/config" EXT_PLUGIN_INSTALL_DIR="$TMP/install/adguard"
export AG_IPT_STATE="$TMP/state.json" AG_IPT_LOG="$TMP/ipt.log" AG_NET_LOCK="$TMP/net.lock"
. "$ROOT/script/service.sh" >/dev/null 2>&1
bash -n "$ROOT/script/service.sh" || bad 'bash -n'
echo '{"ip":[],"ip6":[]}' >"$AG_IPT_STATE";: >"$AG_IPT_LOG"
__do_dns_hijacking start && ok '自定义 DNS 端口 15353 下发' || bad '自定义端口启动失败'
python3 - "$AG_IPT_STATE" <<'PY'
import json,sys
s=json.load(open(sys.argv[1]));r=s['ip']
assert sum('--to-ports 15353' in x for x in r)==2,r
assert not s['ip6'],s
PY
[ $? -eq 0 ] && ok 'TCP/UDP 各一条且无 IPv6 黑洞' || bad '规则内容错误'
__do_dns_hijacking start || bad '重复 start 非幂等'
python3 - "$AG_IPT_STATE" <<'PY'
import json,sys
r=json.load(open(sys.argv[1]))['ip'];assert sum('--to-ports 15353' in x for x in r)==2,r
PY
[ $? -eq 0 ] && ok '重复 start 不叠规则' || bad '重复 start 叠规则'

echo '{"ip":["-A PREROUTING -j OTHER_DNS","-A OTHER_DNS -p udp --dport 53 -j REDIRECT --to-ports 10553"],"ip6":[]}' >"$AG_IPT_STATE"
if __do_dns_hijacking start >/dev/null 2>&1;then bad '自定义外部 DNS 链未拒绝';else ok '自定义外部 DNS 链拒绝';fi

AG_LISTEN=0 AG_DNS_READY_RETRIES=1 __do_dns_hijacking start >/dev/null 2>&1 && bad '监听缺失仍成功' || ok '监听缺失拒绝下发'
cat >"$AG_IPT_STATE" <<'JSON'
{"ip":["-A PREROUTING -p tcp --dport 53 -j REDIRECT --to-ports 15353","-A PREROUTING -p udp --dport 53 -j REDIRECT --to-ports 15353","-A PREROUTING -p udp --dport 53 -j REDIRECT --to-ports 5353","-A PREROUTING -j OTHER_DNS","-A OTHER_DNS -p udp --dport 53 -j REDIRECT --to-ports 10553"],"ip6":["-A PREROUTING -p udp --dport 53 -j REDIRECT --to-ports 5353"]}
JSON
__do_dns_hijacking stop && ok '停止撤销返回成功' || bad '停止撤销失败'
python3 - "$AG_IPT_STATE" <<'PY'
import json,sys
s=json.load(open(sys.argv[1]));r=s['ip']
assert not any('--to-ports 15353' in x or '--to-ports 5353' in x for x in r),r
assert '-A PREROUTING -j OTHER_DNS' in r,r
assert any('--to-ports 10553' in x for x in r),r
assert not s['ip6'],s
PY
[ $? -eq 0 ] && ok '停止只删自有规则并保留他方 DNS 链' || bad '停止撤销范围错误'
[ "$FAIL" -eq 0 ] && echo ADGUARD_DNS_ALL_PASS
exit "$FAIL"
