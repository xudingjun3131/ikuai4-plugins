#!/bin/bash
# OpenClash v1.0.26 WAN 入站端口防护回归测试 —— 构建机桩驱动，只读、不改真机。
# 缺陷: mihomo 默认 bind-address '*' + allow-lan true → 7890/7891/7892/7874
# 监听 0.0.0.0，WAN 口可直接连入当开放代理。1.0.25 的 PREROUTING 私网源限定
# 只拦「公网源被 REDIRECT」，没堵 WAN 直连。判据: filter 表必须建 WAN 防护链、
# 按 wan_devs × config.yaml 读出的端口逐条 DROP、挂到 INPUT 首位；remove 必须清理；
# status 必须可回读。端口不得硬编码。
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
mixed-port: 7890
socks-port: 7891
redir-port: 7892
tproxy-port: 7893
dns:
  enable: true
  listen: 0.0.0.0:7874
CFG
cat > "$TMP/bin/ip" <<'SH'
#!/bin/sh
case "$1 $2" in
  "addr show") cat <<'EOF'
2: lan1: <BROADCAST,UP> mtu 1500
    inet 192.168.9.1/24 brd 192.168.9.255 scope global lan1
3: wan1: <BROADCAST,UP> mtu 1500
    inet 203.0.113.7/24 brd 203.0.113.255 scope global wan1
4: wan2: <BROADCAST,UP> mtu 1500
    inet 198.51.100.9/30 brd 198.51.100.11 scope global wan2
EOF
    ;;
  "route show") printf 'default via 203.0.113.1 dev wan1 metric 10\n'; printf 'default via 198.51.100.10 dev wan2 metric 20\n' ;;
  *) : ;;
esac
exit 0
SH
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

# ---- 1) validate 规则集含 filter 段 + WAN 防护 ----
out=$(bash "$SCRIPT" validate 2>/dev/null)
printf '%s' "$out" | grep -q '"ok":true' && ok 'validate 返回 ok:true' || bad "validate 返回: $out"
R="$TMP/data/transparent.rules"
grep -q '^\*filter' "$R" && ok '规则集含 *filter 段' || bad '规则集缺 *filter 段'
grep -q -- '-A INPUT -j OPENCLASH_WAN_GUARD' "$R" && ok 'INPUT 挂 WAN 防护链' || bad 'INPUT 未挂 WAN 防护链'
for p in 7890 7891 7892 7893 7874; do
  grep -q -- "-A OPENCLASH_WAN_GUARD -i wan1 -p tcp --dport $p -j DROP" "$R" && ok "filter 含 wan1 tcp/$p DROP" || bad "filter 缺 wan1 tcp/$p DROP"
done
grep -q -- '-A OPENCLASH_WAN_GUARD -i wan2 -p tcp --dport 7890 -j DROP' "$R" && ok '多 WAN 口均下发' || bad '多 WAN 口缺 wan2'
grep -q -- '-A OPENCLASH_WAN_GUARD -i wan1 -p udp --dport 7874 -j DROP' "$R" && ok 'UDP DNS 端口也拦' || bad 'UDP DNS 端口未拦'
# 端口必须来自 config.yaml，不硬编码
sed -i 's/^mixed-port: 7890/mixed-port: 9880/' "$TMP/data/config.yaml"
bash "$SCRIPT" validate >/dev/null 2>&1
grep -q -- '-A OPENCLASH_WAN_GUARD -i wan1 -p tcp --dport 9880 -j DROP' "$R" && ok '端口跟随 config.yaml(不硬编码)' || bad '端口未跟随 config.yaml'
grep -q -- '--dport 7890 -j DROP' "$R" && bad '旧端口仍残留(用了硬编码)' || ok '旧端口已随配置移除'
sed -i 's/^mixed-port: 9880/mixed-port: 7890/' "$TMP/data/config.yaml"
bash "$SCRIPT" validate >/dev/null 2>&1

# ---- 2) apply 真实命令序列含 filter 下发 ----
: > "$IPT_CALLS"
out=$(bash "$SCRIPT" apply 2>/dev/null)
printf '%s' "$out" | grep -q '"ok":true' && ok 'apply 返回 ok:true' || bad "apply 返回: $out"
C="$IPT_CALLS"
grep -q -- '-t filter -N OPENCLASH_WAN_GUARD' "$C" && ok 'apply 建 filter 防护链' || bad 'apply 未建 filter 防护链'
grep -q -- '-t filter -I INPUT 1 -j OPENCLASH_WAN_GUARD' "$C" && ok 'apply 挂 INPUT 首位' || bad 'apply 未挂 INPUT 首位'
grep -q -- '-t filter -A OPENCLASH_WAN_GUARD -i wan1 -p tcp --dport 7890 -j DROP' "$C" && ok 'apply 真下发 WAN DROP' || bad 'apply 未下发 WAN DROP'

# ---- 3) status 可回读 wan_guard ----
out=$(bash "$SCRIPT" status 2>/dev/null)
printf '%s' "$out" | grep -q '"wan_guard"' && ok 'status 含 wan_guard 字段' || bad 'status 缺 wan_guard 字段'

# ---- 4) [v1.0.28 契约变更] remove 不再清 WAN guard ----
# 1.0.26 缺陷: remove 连 WAN 防护链一起删 → stop()/restart 后 WAN 口重新全开。
# 1.0.28 修复: guard 与透明规则生命周期解耦, remove 只撤 nat/mangle/策略路由,
# WAN guard 由独立 wan-guard 动作常驻并周期自愈, 不得随 remove 撤除。
: > "$IPT_CALLS"
out=$(bash "$SCRIPT" remove 2>/dev/null)
printf '%s' "$out" | grep -q '"ok":true' && ok 'remove 返回 ok:true' || bad "remove 返回: $out"
C="$IPT_CALLS"
grep -q -- '-t filter -D INPUT -j OPENCLASH_WAN_GUARD' "$C" && bad 'remove 误摘 WAN INPUT 跳链' || ok 'remove 不摘 WAN INPUT 跳链'
grep -q -- '-t filter -X OPENCLASH_WAN_GUARD' "$C" && bad 'remove 误删 WAN 防护链' || ok 'remove 不删 WAN 防护链'
grep -q -- '-t nat -F OPENCLASH_TCP' "$C" && ok 'remove 仍撤透明 TCP 链' || bad 'remove 未撤透明 TCP 链'

# ---- 5) 1.0.25 私网源限定未被破坏 ----
bash "$SCRIPT" validate >/dev/null 2>&1
jumps=$(grep -- '^-A PREROUTING ' "$R")
bare=$(printf '%s\n' "$jumps" | grep -v -- '-s ' || true)
[ -z "$bare" ] && ok '1.0.25 私网源限定保持' || bad '1.0.25 私网源限定被破坏'

printf '\n结果: FAIL=%d\n' "$FAIL"
[ "$FAIL" -eq 0 ] || exit 1
exit 0
