#!/bin/bash
# OpenClash v1.0.25 私网源限定回归测试 —— 构建机桩驱动，只读、不改真机。
# 缺陷: 旧 gen_rules/do_apply 的 PREROUTING 跳链无源地址限定，公网源包(WAF 透明
# 反代/公网→公网转发/扫描器)被 REDIRECT 到 7892 当成开放代理请求 → 海量扫描型
# 连接、上行放大、CPU/内存飙高。判据: 所有跳链规则/命令必须带 -s <私网段>，
# 且不得残留无 -s 的旧形态；remove 必须能同时删旧/新两种形态；install.sh 升级后
# 必须自动用新脚本重建透明规则。
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SCRIPT="$ROOT/script/transparent.sh"
INSTALL="$ROOT/install.sh"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
FAIL=0
ok(){ printf 'PASS  %s\n' "$1"; }
bad(){ printf 'FAIL  %s\n' "$1"; FAIL=$((FAIL+1)); }

mkdir -p "$TMP/data/logs" "$TMP/inst/ext" "$TMP/bin"
for f in libipt_REDIRECT.so libxt_TPROXY.so libxt_socket.so; do : > "$TMP/inst/ext/$f"; done
cat > "$TMP/data/config.yaml" <<'CFG'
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
EOF
    ;;
  "route show") printf 'default via 203.0.113.1 dev wan1 metric 10\n' ;;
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
bash -n "$INSTALL" && ok 'bash -n install.sh' || bad 'bash -n install.sh'

# ---- 1) validate 生成的规则集：跳链必须全部带私网源 ----
out=$(bash "$SCRIPT" validate 2>/dev/null)
printf '%s' "$out" | grep -q '"ok":true' && ok 'validate 返回 ok:true' || bad "validate 返回: $out"
R="$TMP/data/transparent.rules"
[ -f "$R" ] || bad '未生成规则集'
# 取出所有 PREROUTING 跳链行(排除链内 -A OPENCLASH_XXX 行)
jumps=$(grep -- '^-A PREROUTING ' "$R" 2>/dev/null || true)
[ -n "$jumps" ] && ok '存在 PREROUTING 跳链规则' || bad '无 PREROUTING 跳链规则'
bare=$(printf '%s\n' "$jumps" | grep -v -- '-s ' || true)
if [ -n "$bare" ]; then bad "仍有无 -s 的跳链规则: $(printf '%s' "$bare" | head -1)"; else ok '所有跳链规则均带 -s 源限定'; fi
for s in 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16; do
  printf '%s\n' "$jumps" | grep -q -- "-s $s" && ok "规则集含 -s $s" || bad "规则集缺 -s $s"
done
# 公网源不应出现
printf '%s\n' "$jumps" | grep -q -- '-s 0.0.0.0/0' && bad '出现全量源 0.0.0.0/0' || ok '未出现全量源'

# ---- 2) apply 真实命令序列：跳链必须全部带私网源 ----
: > "$IPT_CALLS"
out=$(bash "$SCRIPT" apply 2>/dev/null)
printf '%s' "$out" | grep -q '"ok":true' && ok 'apply 返回 ok:true' || bad "apply 返回: $out"
C="$IPT_CALLS"
cmds=$(grep -- '-I PREROUTING 1 ' "$C" 2>/dev/null || true)
[ -n "$cmds" ] && ok 'apply 下发了 PREROUTING 跳链' || bad 'apply 未下发跳链'
barec=$(printf '%s\n' "$cmds" | grep -v -- '-s ' || true)
if [ -n "$barec" ]; then bad "apply 仍有无 -s 的跳链命令: $(printf '%s' "$barec" | head -1)"; else ok 'apply 所有跳链命令均带 -s'; fi
for s in 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16; do
  printf '%s\n' "$cmds" | grep -q -- "-s $s" && ok "apply 含 -s $s" || bad "apply 缺 -s $s"
done

# ---- 3) remove 必须能删旧形态(无 -s)与新形态(带 -s) ----
: > "$IPT_CALLS"
out=$(bash "$SCRIPT" remove 2>/dev/null)
printf '%s' "$out" | grep -q '"ok":true' && ok 'remove 返回 ok:true' || bad "remove 返回: $out"
C="$IPT_CALLS"
grep -q -- '-t nat -D PREROUTING -p tcp -j OPENCLASH_TCP' "$C" && ok 'remove 删旧形态(无 -s) nat TCP 跳链' || bad 'remove 未删旧形态 nat TCP 跳链'
grep -q -- '-t mangle -D PREROUTING -j OPENCLASH_UDP' "$C" && ok 'remove 删旧形态 mangle 跳链' || bad 'remove 未删旧形态 mangle 跳链'
grep -q -- '-t nat -D PREROUTING -p tcp -s 10.0.0.0/8 -j OPENCLASH_TCP' "$C" && ok 'remove 删新形态(带 -s) nat TCP 跳链' || bad 'remove 未删新形态 nat TCP 跳链'
grep -q -- '-t mangle -D PREROUTING -s 10.0.0.0/8 -j OPENCLASH_UDP' "$C" && ok 'remove 删新形态 mangle 跳链' || bad 'remove 未删新形态 mangle 跳链'

# ---- 4) install.sh 升级后自动重建 ----
grep -q 'oc_was_active' "$INSTALL" && ok 'install.sh 记录升级前透明态' || bad 'install.sh 未记录升级前透明态'
grep -q 'transparent.sh.*apply' "$INSTALL" && ok 'install.sh 升级后自动 apply 重建' || bad 'install.sh 未自动 apply 重建'

printf '\n结果: FAIL=%d\n' "$FAIL"
[ "$FAIL" -eq 0 ] || exit 1
exit 0
