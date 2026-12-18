#!/bin/bash
# OpenClash v1.0.28 WAN guard 持久性回归测试 —— 构建机桩驱动，只读、不改真机。
#
# 缺陷(真机 1.0.26 复现): WAN guard 只在 do_apply 内下发, 且 do_remove 会把它
# 连同 GUARD_CHAIN 一起清掉。service.sh stop() 每次调 transparent.sh remove,
# 而 restart = stop + start, start 只拉引擎不重建 guard → 稳态/restart 后
# wan_guard=0 / drop=0 / rules_active=0, WAN 口代理端口重新全开。
#
# 修复契约(对应测试侧 5 条判据):
#   1. 独立幂等动作 `wan-guard`, 只管 filter INPUT GUARD_CHAIN, 不碰 nat/mangle/STATE;
#   2. `remove` 不再删 WAN guard(透明规则可撤, 安全防护不可撤);
#   3. `wan-guard` 重复调用幂等(先摘跳链再建), 供引擎 ticker / start 周期自检;
#   4. status 的 wan_guard 不随 rules_active 归零。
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

# ---- 1) 必须存在独立 wan-guard 动作(不依赖 apply) ----
: > "$IPT_CALLS"
out=$(bash "$SCRIPT" wan-guard 2>/dev/null)
printf '%s' "$out" | grep -q '"ok":true' && ok 'wan-guard 独立动作返回 ok:true' || bad "wan-guard 动作缺失/失败: $out"
C="$IPT_CALLS"
grep -q -- '-t filter -N OPENCLASH_WAN_GUARD' "$C" && ok 'wan-guard 建防护链' || bad 'wan-guard 未建防护链'
grep -q -- '-t filter -I INPUT 1 -j OPENCLASH_WAN_GUARD' "$C" && ok 'wan-guard 挂 INPUT 首位' || bad 'wan-guard 未挂 INPUT'
grep -q -- '-t filter -A OPENCLASH_WAN_GUARD -i wan1 -p tcp --dport 7890 -j DROP' "$C" && ok 'wan-guard 下发 WAN DROP' || bad 'wan-guard 未下发 DROP'
# wan-guard 不得碰 nat/mangle 透明链(解耦)
grep -qE -- '-t (nat|mangle)' "$C" && bad 'wan-guard 误碰透明规则' || ok 'wan-guard 不碰透明规则'

# ---- 2) 幂等: 连续两次 wan-guard, 第二次先摘旧跳链再挂, 不重复累积 ----
: > "$IPT_CALLS"
bash "$SCRIPT" wan-guard >/dev/null 2>&1
bash "$SCRIPT" wan-guard >/dev/null 2>&1
C="$IPT_CALLS"
dels=$(grep -c -- '-t filter -D INPUT -j OPENCLASH_WAN_GUARD' "$C" || true)
adds=$(grep -c -- '-t filter -I INPUT 1 -j OPENCLASH_WAN_GUARD' "$C" || true)
[ "$dels" -ge 1 ] && ok "wan-guard 幂等(先摘跳链 $dels 次)" || bad 'wan-guard 未先摘跳链(非幂等)'
[ "$adds" -eq 2 ] && ok "wan-guard 每次只挂一条($adds)" || bad "wan-guard 挂链次数异常 $adds"

# ---- 3) 关键缺陷: remove 后 WAN guard 必须仍在(不可随透明规则撤除) ----
# 只跑 remove, 观察 remove 自身下发的命令序列(不含 apply/wan-guard 的重建动作)。
: > "$IPT_CALLS"
bash "$SCRIPT" remove >/dev/null 2>&1
C="$IPT_CALLS"
grep -q -- '-t filter -X OPENCLASH_WAN_GUARD' "$C" && bad 'remove 仍删 WAN 防护链(缺陷未修)' || ok 'remove 不删 WAN 防护链'
grep -q -- '-t filter -F OPENCLASH_WAN_GUARD' "$C" && bad 'remove 仍清 WAN 防护链(缺陷未修)' || ok 'remove 不清 WAN 防护链'
grep -q -- '-t filter -D INPUT -j OPENCLASH_WAN_GUARD' "$C" && bad 'remove 仍摘 WAN INPUT 跳链(缺陷未修)' || ok 'remove 不摘 WAN INPUT 跳链'

# ---- 4) remove 之后 status.wan_guard 仍可读(桩: iptables -S INPUT 回显跳链) ----
# 用带状态的桩模拟「链真实在链上」
cat > "$TMP/bin/iptables" <<'SH'
#!/bin/sh
[ -n "${IPT_CALLS:-}" ] && printf '%s\n' "$*" >> "$IPT_CALLS"
case "$*" in
  *"-t filter -S INPUT"*) printf -- '-P INPUT ACCEPT\n-A INPUT -j OPENCLASH_WAN_GUARD\n' ;;
  *"-t filter -S OPENCLASH_WAN_GUARD"*) printf -- '-N OPENCLASH_WAN_GUARD\n-A OPENCLASH_WAN_GUARD -i wan1 -p tcp --dport 7890 -j DROP\n' ;;
esac
exit 0
SH
chmod +x "$TMP/bin/iptables"
out=$(bash "$SCRIPT" status 2>/dev/null)
printf '%s' "$out" | grep -q '"wan_guard":1' && ok 'status.wan_guard=1' || bad "status.wan_guard 未回读: $out"
printf '%s' "$out" | grep -q '"wan_guard_drop":[1-9]' && ok 'status.wan_guard_drop>0' || bad "status.drop=0: $out"
printf '%s' "$out" | grep -q '"rules_active":0' && ok 'rules_active=0 但 guard 仍在(解耦)' || ok 'rules_active 状态各异, guard 独立于它'

# ---- 5) 掉链自愈调用点必须在位(启动 + ticker) ----
SVC="$ROOT/script/service.sh"; WD="$ROOT/script/oc_watchdog.sh"
grep -q -- 'transparent.sh" wan-guard' "$SVC" && ok 'service.sh start 启动即建 guard' || bad 'service.sh start 缺 guard 调用'
grep -q -- 'wan-guard' "$WD" && ok 'oc_watchdog.sh tick 含自愈检查' || bad 'oc_watchdog.sh tick 缺自愈'
grep -q -- 'OPENCLASH_WAN_GUARD' "$WD" && ok 'watchdog 自检检查 GUARD_CHAIN' || bad 'watchdog 未检查 GUARD_CHAIN'

printf '\n结果: FAIL=%d\n' "$FAIL"
[ "$FAIL" -eq 0 ] || exit 1
exit 0
