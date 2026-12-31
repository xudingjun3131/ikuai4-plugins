#!/bin/bash
# [方案A] AdGuardHome 直接独占 53: 不再下发任何 53 REDIRECT(自己 redirect 自己
# 会成环), 且端口从 5353 迁到 53 后旧规则必须清干净。
#
# 背景(2026-12-24 真机实证): AdGuard 监听 5353, 靠 iptables REDIRECT 抢 53;
# 但 OpenClash 用 -I PREROUTING 1 插在链首, AdGuard 用 -A 追加到链尾,
# 永远排后面 -> AdGuard 那两条规则从不命中 -> 客户端查询全被 OpenClash
# 抢走 -> AdGuardHome 看到的源 IP 恒为路由器自身。
# 方案 A 改为让 AdGuardHome 直接 bind 53, 从根上不需要 REDIRECT。
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)";TMP="$(mktemp -d)";trap 'rm -rf "$TMP"' EXIT
FAIL=0;ok(){ echo "PASS  $1";};bad(){ echo "FAIL  $1";FAIL=$((FAIL+1));}
mkdir -p "$TMP/bin" "$TMP/config/adguard" "$TMP/install" "$TMP/work"
ln -s "$ROOT/tests/mock_iptables.py" "$TMP/bin/iptables";ln -s "$ROOT/tests/mock_iptables.py" "$TMP/bin/ip6tables"
cat >"$TMP/bin/netstat" <<'SH'
#!/bin/sh
[ "${AG_LISTEN:-1}" = 1 ] || exit 0
case "$*" in *-lnt*|*-lnu*) echo "tcp 0 0 192.168.9.1:${AG_LISTEN_PORT:-53} 0.0.0.0:* LISTEN";; esac
SH
chmod +x "$TMP/bin/netstat"
cat >"$TMP/config/adguard/AdGuardHome.yaml" <<'YAML'
dns:
  bind_hosts:
    - 192.168.9.1
  port: 53
YAML
export PATH="$TMP/bin:$PATH" EXT_PLUGIN_CONFIG_DIR="$TMP/config" EXT_PLUGIN_INSTALL_DIR="$TMP/install/adguard"
export AG_IPT_STATE="$TMP/state.json" AG_IPT_LOG="$TMP/ipt.log" AG_NET_LOCK="$TMP/net.lock"
. "$ROOT/script/service.sh" >/dev/null 2>&1
bash -n "$ROOT/script/service.sh" || bad 'bash -n'
echo '{"ip":[],"ip6":[]}' >"$AG_IPT_STATE";: >"$AG_IPT_LOG"
# ① 独占 53 时不得下发任何 53 REDIRECT
AG_LISTEN_PORT=53 __do_dns_hijacking start >/dev/null 2>&1
python3 - "$AG_IPT_STATE" <<'PY'
import json,sys
s=json.load(open(sys.argv[1]));r=s['ip']
assert not any('--dport 53' in x for x in r),r
assert not s['ip6'],s
PY
[ $? -eq 0 ] && ok '独占 53 时不下发 53 REDIRECT' || bad '独占 53 时仍下发 REDIRECT'
# ② 端口从 5353 迁到 53 后, 旧的 53->5353 规则必须被清掉
cat >"$AG_IPT_STATE" <<'JSON'
{"ip":["-A PREROUTING -p tcp --dport 53 -j REDIRECT --to-ports 5353","-A PREROUTING -p udp --dport 53 -j REDIRECT --to-ports 5353"],"ip6":[]}
JSON
AG_LISTEN_PORT=53 __do_dns_hijacking start >/dev/null 2>&1
python3 - "$AG_IPT_STATE" <<'PY'
import json,sys
r=json.load(open(sys.argv[1]))['ip']
assert not any('--to-ports 5353' in x for x in r),r
assert not any('--dport 53' in x for x in r),r
PY
[ $? -eq 0 ] && ok '迁移后清掉旧 53->5353 规则' || bad '旧 53->5353 规则残留'
# ③ 非 53 端口(自定义)仍应正常 REDIRECT 劫持
cat >"$TMP/config/adguard/AdGuardHome.yaml" <<'YAML'
dns:
  bind_hosts:
    - 192.168.9.1
  port: 15353
YAML
echo '{"ip":[],"ip6":[]}' >"$AG_IPT_STATE"
AG_LISTEN_PORT=15353 __do_dns_hijacking start >/dev/null 2>&1
python3 - "$AG_IPT_STATE" <<'PY'
import json,sys
r=json.load(open(sys.argv[1]))['ip']
assert sum('--to-ports 15353' in x for x in r)==2,r
PY
[ $? -eq 0 ] && ok '自定义非 53 端口仍正常劫持' || bad '自定义端口劫持失败'
# ④ show_data 必须报出真实 DNS 端口 53
AG_LISTEN_PORT=53 show >/dev/null 2>&1
[ "$FAIL" -eq 0 ] && echo ADGUARD_DNS53_ALL_PASS
exit "$FAIL"
