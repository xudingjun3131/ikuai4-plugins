#!/bin/bash
# OpenClash v1.0.34.19 监听绑定 lan1 IP 时透明规则必须显式 DNAT 回归测试。
#
# 背景(真机 192.168.9.1 复现): 1.0.34.18 把 mihomo 的 bind-address / dns.listen
# 固定到 lan1 真实内网 IP 后, nat 链里的 REDIRECT --to-ports 会把目的地址改写为
# 「入接口主地址」(桥成员口/WAN 口无地址时回退 127.0.0.1), 不会落到只绑 lan1 IP
# 的监听端口 -> LAN 的 DNS(53) 与 TCP 透明代理全断(百度打不开)。
# 本测试断言: bind-address 为具体内网 IP 时生成 DNAT --to-destination <bind>:<port>
# 且 TPROXY --on-ip <bind>; 通配/回环绑定保留 REDIRECT(兼容旧配置)。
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
EOF
    ;;
  "route show") echo 'default via 203.0.113.1 dev wan1 metric 10' ;;
esac
exit 0
SH
cat > "$TMP/bin/iptables" <<'SH'
#!/bin/sh
exit 0
SH
cat > "$TMP/bin/iptables-restore" <<'SH'
#!/bin/sh
for a in "$@"; do LAST="$a"; done
if [ -f "$LAST" ]; then cp "$LAST" "$OC_TEST_RULES_CAPTURE" 2>/dev/null; fi
exit 0
SH
cat > "$TMP/bin/iptables-save" <<'SH'
#!/bin/sh
echo '*nat'
echo ':PREROUTING ACCEPT [0:0]'
echo 'COMMIT'
SH
cat > "$TMP/bin/flock" <<'SH'
#!/bin/sh
exit 0
SH
chmod +x "$TMP/bin/"*

run_validate(){
  local bindline="$1"
  rm -f "$TMP/data/transparent.rules"
  cat > "$TMP/data/config.yaml" <<CFG
mixed-port: 7890
socks-port: 7891
redir-port: 7892
tproxy-port: 7893
allow-lan: true
${bindline}
dns:
  enable: true
  listen: 0.0.0.0:7874
CFG
  OC_DATA_DIR="$TMP/data" OC_INSTALL_DIR="$TMP/inst" \
  OC_IPT="$TMP/bin/iptables" OC_IP="$TMP/bin/ip" \
  OC_IPTSAVE="$TMP/bin/iptables-save" OC_IPTRESTORE="$TMP/bin/iptables-restore" \
  OC_TEST_RULES_CAPTURE="$TMP/rules.captured" \
  bash "$SCRIPT" validate > "$TMP/out.json" 2>&1
}

run_apply(){
  local bindline="$1"
  rm -f "$TMP/data/transparent.live.rules" "$TMP/rules.captured"
  cat > "$TMP/data/config.yaml" <<CFG
mixed-port: 7890
socks-port: 7891
redir-port: 7892
tproxy-port: 7893
allow-lan: true
${bindline}
dns:
  enable: true
  listen: 0.0.0.0:7874
CFG
  PATH="$TMP/bin:$PATH" OC_DATA_DIR="$TMP/data" OC_INSTALL_DIR="$TMP/inst" \
  OC_IPT="$TMP/bin/iptables" OC_IP="$TMP/bin/ip" \
  OC_IPTSAVE="$TMP/bin/iptables-save" OC_IPTRESTORE="$TMP/bin/iptables-restore" \
  OC_NET_LOCK="$TMP/net.lock" OC_TEST_RULES_CAPTURE="$TMP/rules.captured" \
  bash "$SCRIPT" apply > "$TMP/out.json" 2>&1
}

# ① 具体 lan1 IP: 必须 DNAT 到 lan1 IP, 不得再 REDIRECT
run_validate "bind-address: 192.168.9.1"
R="$TMP/data/transparent.rules"
grep -q '"ok":true' "$TMP/out.json" && ok 'validate 返回 ok:true(lan1 IP)' || bad "validate 失败: $(cat "$TMP/out.json")"
grep -q -- '-A OPENCLASH_TCP -p tcp -j DNAT --to-destination 192.168.9.1:7892$' "$R" \
  && ok 'TCP 链显式 DNAT 到 lan1 IP:7892' || bad 'TCP 链缺 DNAT --to-destination 192.168.9.1:7892'
grep -q -- '-A OPENCLASH_DNS -p udp --dport 53 -j DNAT --to-destination 192.168.9.1:7874$' "$R" \
  && ok 'DNS(UDP) 显式 DNAT 到 lan1 IP:7874' || bad 'DNS(UDP) 缺 DNAT --to-destination 192.168.9.1:7874'
grep -q -- '-A OPENCLASH_DNS -p tcp --dport 53 -j DNAT --to-destination 192.168.9.1:7874$' "$R" \
  && ok 'DNS(TCP) 显式 DNAT 到 lan1 IP:7874' || bad 'DNS(TCP) 缺 DNAT --to-destination 192.168.9.1:7874'
grep -q -- '-A OPENCLASH_UDP -p udp -j TPROXY --on-port 7893 --on-ip 192.168.9.1 --tproxy-mark 1$' "$R" \
  && ok 'TPROXY --on-ip 收敛到 lan1 IP' || bad 'TPROXY --on-ip 未收敛到 192.168.9.1'
! grep -Eq -- '-A (OPENCLASH_TCP|OPENCLASH_DNS) .*-j REDIRECT --to-ports (7892|7874)' "$R" \
  && ok 'TCP/DNS 链无 REDIRECT 残留' || bad 'TCP/DNS 链仍含 REDIRECT'

# ② 通配绑 '*': 保留旧 REDIRECT / TPROXY --on-ip 0.0.0.0(兼容旧配置)
run_validate "bind-address: '*'"
R="$TMP/data/transparent.rules"
grep -q '"ok":true' "$TMP/out.json" && ok 'validate 返回 ok:true(通配)' || bad "validate 失败(通配): $(cat "$TMP/out.json")"
grep -q -- '-A OPENCLASH_TCP -p tcp -j REDIRECT --to-ports 7892$' "$R" \
  && ok "bind-address '*' 仍用 REDIRECT(TCP)" || bad "bind-address '*' TCP 规则异常"
grep -q -- '-A OPENCLASH_DNS -p udp --dport 53 -j REDIRECT --to-ports 7874$' "$R" \
  && ok "bind-address '*' 仍用 REDIRECT(DNS)" || bad "bind-address '*' DNS 规则异常"
grep -q -- '-A OPENCLASH_UDP -p udp -j TPROXY --on-port 7893 --on-ip 0.0.0.0 --tproxy-mark 1$' "$R" \
  && ok "bind-address '*' TPROXY --on-ip 保持 0.0.0.0" || bad "bind-address '*' TPROXY 规则异常"
! grep -q -- 'DNAT --to-destination' "$R" \
  && ok "bind-address '*' 不生成 DNAT" || bad "bind-address '*' 不应生成 DNAT"

# ③ 回退 loopback(127.0.0.1): 保留 REDIRECT(127.0.0.1 上确实有监听)
run_validate "bind-address: 127.0.0.1"
R="$TMP/data/transparent.rules"
grep -q -- '-A OPENCLASH_TCP -p tcp -j REDIRECT --to-ports 7892$' "$R" \
  && ok 'bind-address 127.0.0.1 保留 REDIRECT' || bad 'bind-address 127.0.0.1 应保留 REDIRECT'
! grep -q -- 'DNAT --to-destination' "$R" \
  && ok 'bind-address 127.0.0.1 不生成 DNAT' || bad 'bind-address 127.0.0.1 不应生成 DNAT'

# ④ 引号/注释形态也能正确收敛
run_validate 'bind-address: "192.168.9.1"   # lan1'
R="$TMP/data/transparent.rules"
grep -q -- '-A OPENCLASH_TCP -p tcp -j DNAT --to-destination 192.168.9.1:7892$' "$R" \
  && ok '带引号/行尾注释的 bind-address 正确解析' || bad '带引号/注释的 bind-address 解析失败'

# ⑤ 实际 apply 下发路径(gen_live_rules)同样必须是 DNAT
run_apply "bind-address: 192.168.9.1"
R="$TMP/data/transparent.live.rules"
grep -q '"ok":true' "$TMP/out.json" && ok 'apply 返回 ok:true(lan1 IP)' || bad "apply 失败: $(cat "$TMP/out.json")"
grep -q -- '-A OPENCLASH_TCP -p tcp -j DNAT --to-destination 192.168.9.1:7892$' "$R" \
  && ok 'apply: TCP 链显式 DNAT 到 lan1 IP:7892' || bad 'apply: TCP 链缺 DNAT --to-destination 192.168.9.1:7892'
grep -q -- '-A OPENCLASH_DNS -p udp -m udp --dport 53 -j DNAT --to-destination 192.168.9.1:7874$' "$R" \
  && ok 'apply: DNS(UDP) 显式 DNAT 到 lan1 IP:7874' || bad 'apply: DNS(UDP) 缺 DNAT --to-destination 192.168.9.1:7874'
grep -q -- '-A OPENCLASH_DNS -p tcp -m tcp --dport 53 -j DNAT --to-destination 192.168.9.1:7874$' "$R" \
  && ok 'apply: DNS(TCP) 显式 DNAT 到 lan1 IP:7874' || bad 'apply: DNS(TCP) 缺 DNAT --to-destination 192.168.9.1:7874'
grep -q -- '-A OPENCLASH_UDP -p udp -j TPROXY --on-port 7893 --on-ip 192.168.9.1 --tproxy-mark 1$' "$R" \
  && ok 'apply: TPROXY --on-ip 收敛到 lan1 IP' || bad 'apply: TPROXY --on-ip 未收敛到 192.168.9.1'
! grep -Eq -- '-A (OPENCLASH_TCP|OPENCLASH_DNS) .*-j REDIRECT --to-ports (7892|7874)' "$R" \
  && ok 'apply: TCP/DNS 链无 REDIRECT 残留' || bad 'apply: TCP/DNS 链仍含 REDIRECT'

echo
echo "结果: FAIL=$FAIL"
[ "$FAIL" = 0 ]
