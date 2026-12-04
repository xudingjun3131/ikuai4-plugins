#!/bin/bash
# netfence C1 回归自测(v1.2.1 新增):
#   A. __acl_rules_off: 停止/卸载时撤销 L3 ACL 自有链(NETFENCE_FWD)与 nft 表,
#      最多摘 8 次重复跳链, 不碰其他链; 无 iptables/nft 时安全跳过。
#   B. __dns_conflict_check: 识别 PREROUTING 里非本插件的 53 劫持链与
#      AdGuardHome(5353)/Clash 系(1053) 端口监听; 无冲突时输出为空。
# 纯构建机运行: iptables/nft/netstat 全部用桩, 不碰内核、不需 root。
set -u
ROOT="$(mktemp -d)"
FAIL=0
ok(){ echo "  PASS  $1"; }
bad(){ echo "  FAIL  $1"; FAIL=1; }
cleanup(){ rm -rf "$ROOT"; }
trap cleanup EXIT

SRC="$(cd "$(dirname "$0")/.." && pwd)"
export EXT_PLUGIN_CONFIG_DIR="$ROOT/config"
export EXT_PLUGIN_LOG_DIR="$ROOT/log"
mkdir -p "$ROOT/bin" "$ROOT/config/netfence" "$ROOT/log"

# --- 桩 iptables: -C 检查 FORWARD 跳链时按标志文件决定存在与否 ---
# -S PREROUTING 时吐出一条其他插件的 53 劫持链(模拟 adguard)。
cat >"$ROOT/bin/iptables" <<'EOF'
#!/bin/bash
echo "$*" >> "$IPT_LOG"
for a in "$@"; do
    if [ "$a" = "-C" ]; then
        [ -f "$JUMP_PRESENT" ] && exit 0 || exit 1
    fi
    if [ "$a" = "-S" ]; then
        echo "-A PREROUTING -p udp -m udp --dport 53 -j ADGUARD_DNS"
        echo "-A PREROUTING -j NETFENCE_DNS"
        exit 0
    fi
done
# -D 删跳链后摘掉标志(模拟真实删除)
for a in "$@"; do
    if [ "$a" = "-D" ]; then rm -f "$JUMP_PRESENT"; fi
done
exit 0
EOF
# --- 桩 nft: 记录调用, 恒成功 ---
cat >"$ROOT/bin/nft" <<'EOF'
#!/bin/bash
echo "$*" >> "$NFT_LOG"
exit 0
EOF
# --- 桩 netstat: 模拟 AdGuardHome 5353 监听 ---
cat >"$ROOT/bin/netstat" <<'EOF'
#!/bin/bash
echo "udp  0  0 0.0.0.0:5353  0.0.0.0:*"
exit 0
EOF
chmod +x "$ROOT/bin/iptables" "$ROOT/bin/nft" "$ROOT/bin/netstat"
export IPT_LOG="$ROOT/ipt.log" NFT_LOG="$ROOT/nft.log" JUMP_PRESENT="$ROOT/jump.present"
export PATH="$ROOT/bin:$PATH"

SVC="$ROOT/svc.sh"
cp "$SRC/script/service.sh" "$SVC"

echo "=== netfence C1 回归: ACL 清理与 DNS 共存检测 ==="

# A1: FORWARD 有跳链时, off 应 -D 摘跳链 + -F/-X 清删自有链 + nft 删表
: > "$IPT_LOG"; : > "$NFT_LOG"; touch "$JUMP_PRESENT"
OUT=$(bash -c '. "$1" >/dev/null 2>&1; __acl_rules_off; echo RC=$?' _ "$SVC" 2>&1)
echo "$OUT" | grep -q 'RC=0' && ok "A1 __acl_rules_off 返回 0" || bad "A1 off 失败: $OUT"
grep -q -- "-D FORWARD -j NETFENCE_FWD" "$IPT_LOG" && ok "A2 摘除 FORWARD 跳链" || bad "A2 未摘跳链"
grep -q -- "-F NETFENCE_FWD" "$IPT_LOG" && ok "A3 清空自有链" || bad "A3 未清链"
grep -q -- "-X NETFENCE_FWD" "$IPT_LOG" && ok "A4 删除自有链" || bad "A4 未删链"
grep -q -- "delete table inet netfence" "$NFT_LOG" && ok "A5 nft 自有表已删" || bad "A5 nft 表未删"
grep -q -- "PREROUTING" "$IPT_LOG" && bad "A6 误碰 PREROUTING(DNS 链归 __dns_rules_off 管)" || ok "A6 不碰 PREROUTING"

# A7: 无跳链时 -C 返回 1, 不应执行 -D
: > "$IPT_LOG"; : > "$NFT_LOG"; rm -f "$JUMP_PRESENT"
bash -c '. "$1" >/dev/null 2>&1; __acl_rules_off' _ "$SVC" >/dev/null 2>&1
grep -q -- "-D FORWARD" "$IPT_LOG" && bad "A7 无跳链时误删" || ok "A7 无跳链时不执行 -D"

# B1: 有其他 53 劫持链 + 5353 监听时应报冲突, 且不含本插件链名
OUT=$(bash -c '. "$1" >/dev/null 2>&1; __dns_conflict_check' _ "$SVC" 2>&1)
echo "  冲突输出: $OUT"
echo "$OUT" | grep -q 'ADGUARD_DNS' && ok "B1 识别其他 53 劫持链" || bad "B1 未识别劫持链"
echo "$OUT" | grep -q '5353' && ok "B2 识别 AdGuardHome 5353 监听" || bad "B2 未识别 5353"
echo "$OUT" | grep -q '劫持链: .*NETFENCE_DNS' && bad "B3 误报本插件链" || ok "B3 不误报本插件链"

# B4: 无冲突场景(桩 netstat 无 5353/1053, PREROUTING 只有本插件链)应输出空
cat >"$ROOT/bin/netstat" <<'EOF'
#!/bin/bash
echo "udp  0  0 0.0.0.0:18110  0.0.0.0:*"
exit 0
EOF
chmod +x "$ROOT/bin/netstat"
cat >"$ROOT/bin/iptables" <<'EOF'
#!/bin/bash
for a in "$@"; do
    if [ "$a" = "-S" ]; then
        echo "-A PREROUTING -j NETFENCE_DNS"
        exit 0
    fi
done
exit 0
EOF
chmod +x "$ROOT/bin/iptables"
OUT=$(bash -c '. "$1" >/dev/null 2>&1; __dns_conflict_check' _ "$SVC" 2>&1)
[ -z "$OUT" ] && ok "B4 无冲突时输出为空" || bad "B4 误报: $OUT"

echo "=== 结果: $([ $FAIL -eq 0 ] && echo ALL_PASS || echo HAS_FAILURE) ==="
exit $FAIL
