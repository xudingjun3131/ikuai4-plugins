#!/bin/bash
# AdGuardHome DNS 监听自检回归（独占 53 前置条件）。
#
# 背景：iKuai 固件用户态是精简 busybox，实测【没有可用的 netstat / ss】
#   （adguard 自己的 `ss -tln` 与 netfence 的 `netstat -lnt/-lnu` 两个独立探测
#    在真机上同时返回空）。而 `__ag_dns_listener_ready` 正是 start() 的前置
#   门禁 —— 一旦它只认 netstat，独占 53 形态下 AdGuardHome 根本起不来。
#
# 因此判定必须能只靠 /proc/net/{tcp,tcp6,udp,udp6}，且不能把
# TIME_WAIT / 已建立 UDP 会话误当成监听（否则会永远判定「未就绪」）。
#
# 用例覆盖：
#   1. TCP+UDP 都在 53 监听           -> 就绪
#   2. 只有 TCP 在 53 监听            -> 未就绪（AdGuardHome 两个协议都监听）
#   3. 只有 UDP 在 53 监听            -> 未就绪
#   4. TCP 只有 TIME_WAIT             -> 未就绪
#   5. 5353 在监听、53 不在           -> 探测 5353 就绪、探测 53 未就绪
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
FAIL=0
ok(){ echo "PASS  $1"; }
bad(){ echo "FAIL  $1"; FAIL=$((FAIL+1)); }

mkdir -p "$TMP/bin" "$TMP/minbin" "$TMP/config/adguard" "$TMP/install"
# 最小 PATH 沙箱：软链全部常用命令但【排除 netstat / ss】，
# 于是 command -v netstat 必然失败 —— 等价于精简固件上根本没有这两个工具。
for c in awk grep sed cat tr head tail wc basename dirname cut sort uniq sleep \
         mkdir rm ln cp mv chmod touch mktemp jq ls df du ps pidof pgrep kill \
         readlink md5sum date expr find xargs tee id env; do
  case "$c" in netstat|ss) continue;; esac
  p=$(command -v "$c" 2>/dev/null)
  [ -n "$p" ] && [ -x "$p" ] && ln -sf "$p" "$TMP/minbin/$c"
done
export PATH="$TMP/minbin"
if command -v netstat >/dev/null 2>&1; then
  bad 'netstat 应不可见(模拟无 netstat 固件)'
else
  ok 'netstat 不可见(模拟无 netstat 固件)'
fi

cat >"$TMP/config/adguard/AdGuardHome.yaml" <<'YAML'
dns:
  bind_hosts:
    - 0.0.0.0
  port: 53
YAML
export EXT_PLUGIN_CONFIG_DIR="$TMP/config"
export EXT_PLUGIN_INSTALL_DIR="$TMP/install/adguard"
export AG_IPT_STATE="$TMP/state.json"
export AG_IPT_LOG="$TMP/ipt.log"
export AG_NET_LOCK="$TMP/net.lock"
export AG_DNS_READY_RETRIES=1
. "$ROOT/script/service.sh" >/dev/null 2>&1
/bin/bash -n "$ROOT/script/service.sh" || bad 'bash -n service.sh'

cat >"$TMP/tcp_listen" <<'EOF'
  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000:0035 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 12345 1 0000000000000000 100 0 0 10 0
EOF
cat >"$TMP/tcp_timewait" <<'EOF'
  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100A8C0:0035 0100A8C1:1F90 06 00000000:00000000 00:00000000 00000000     0        0 12345 1 0000000000000000 100 0 0 10 0
EOF
cat >"$TMP/udp_idle" <<'EOF'
  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000:0035 00000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 12399 2 0000000000000000 100 0 0 10 0
EOF
cat >"$TMP/udp_other" <<'EOF'
  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000:14E9 00000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 12400 2 0000000000000000 100 0 0 10 0
EOF
cat >"$TMP/tcp_other" <<'EOF'
  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000:14E9 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 12401 1 0000000000000000 100 0 0 10 0
EOF
: >"$TMP/empty"

ready(){ # $1=port $2=tcp $3=udp
  AG_PROC_NET_TCP="$2" AG_PROC_NET_UDP="$3" \
    /bin/bash -c '. "$0"; if __ag_dns_listener_ready "$1"; then echo ready; else echo notready; fi' \
    "$ROOT/script/service.sh" "$1" 2>/dev/null
}

[ "$(ready 53 "$TMP/tcp_listen" "$TMP/udp_idle")" = "ready" ] && ok 'TCP+UDP 都在 53 -> 就绪' || bad 'TCP+UDP 都在 53 未判定就绪'
[ "$(ready 53 "$TMP/tcp_listen" "$TMP/udp_other")" = "notready" ] && ok '只有 TCP 在 53 -> 未就绪' || bad '仅 TCP 监听被误判为就绪'
[ "$(ready 53 "$TMP/tcp_timewait" "$TMP/udp_idle")" = "notready" ] && ok 'TCP 仅 TIME_WAIT -> 未就绪' || bad 'TIME_WAIT 被误判为就绪'
[ "$(ready 53 "$TMP/empty" "$TMP/udp_idle")" = "notready" ] && ok '只有 UDP 在 53 -> 未就绪' || bad '仅 UDP 监听被误判为就绪'
[ "$(ready 5353 "$TMP/tcp_other" "$TMP/udp_other")" = "ready" ] && ok '5353(0x14E9) 在监听 -> 就绪' || bad '5353 未被识别'
[ "$(ready 5353 "$TMP/empty" "$TMP/udp_other")" = "notready" ] && ok '5353 只有 UDP 在监听 -> 未就绪' || bad '仅 UDP 的 5353 被误判为就绪'

printf '结果: FAIL=%d\n' "$FAIL"
[ "$FAIL" -eq 0 ] || exit 1
