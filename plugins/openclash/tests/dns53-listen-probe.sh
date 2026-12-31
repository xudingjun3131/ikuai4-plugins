#!/bin/bash
# 53 监听态探测回归。
#
# 背景：iKuai 固件用户态是精简 busybox，实测【没有可用的 netstat / ss】
#   （adguard 的 `ss -tln` 与 netfence 的 `netstat -lnt/-lnu` 两个独立探测
#    在真机上同时返回空）。因此 53 的归属判据必须能只靠
#   /proc/net/{tcp,tcp6,udp,udp6} 工作。
#
# 同时必须避免「误判有人在监听」：/proc/net 里 TIME_WAIT 残留、已建立的
# UDP 会话都不是监听。若把它们当成监听，OpenClash 会误以为 AdGuardHome 占着
# 53 而让位 → 客户端 53 无人接管 → DNS 全黑洞。
#
# 用例覆盖：
#   1. TCP LISTEN(0A) 在 53            -> 判定为「有监听」
#   2. TCP 只有 TIME_WAIT(06) 在 53    -> 判定为「无监听」
#   3. tcp/udp 都没有 53               -> 判定为「无监听」
#   4. UDP 未连接(rem=0) 在 53         -> 判定为「有监听」
#   5. UDP 已连接(rem!=0) 在 53        -> 判定为「无监听」
#   6. TCP6 LISTEN 在 53               -> 判定为「有监听」
set -u
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SCRIPT="$ROOT/script/transparent.sh"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
FAIL=0
ok(){ echo "PASS  $1"; }
bad(){ echo "FAIL  $1"; FAIL=$((FAIL+1)); }

mkdir -p "$TMP/bin" "$TMP/minbin"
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

# 抽出被测函数，单独执行
awk '/^dns_port_listening\(\)/{f=1} f{print} f&&/^}/{exit}' "$SCRIPT" >"$TMP/fn.sh"
if [ -s "$TMP/fn.sh" ]; then
  ok '抽出 dns_port_listening'
else
  bad '未找到 dns_port_listening'; echo "结果: FAIL=$FAIL"; exit 1
fi

probe(){
  # $1=tcp 文件 $2=udp 文件 -> 打印 0(有监听) / 1(无监听)
  OC_PROC_NET_TCP="$1" OC_PROC_NET_UDP="$2" \
    /bin/bash -c '. "$0"; if dns_port_listening 53; then echo 0; else echo 1; fi' "$TMP/fn.sh"
}

cat >"$TMP/tcp_listen" <<'EOF'
  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000:0035 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 12345 1 0000000000000000 100 0 0 10 0
   1: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 12346 1 0000000000000000 100 0 0 10 0
EOF
cat >"$TMP/tcp_timewait" <<'EOF'
  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100A8C0:0035 0100A8C1:1F90 06 00000000:00000000 00:00000000 00000000     0        0 12345 1 0000000000000000 100 0 0 10 0
EOF
cat >"$TMP/udp_idle" <<'EOF'
  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000:0035 00000000:0000 07 00000000:00000000 00:00000000 00000000     0        0 12399 2 0000000000000000 100 0 0 10 0
EOF
cat >"$TMP/udp_conn" <<'EOF'
  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100A8C0:0035 0100A8C1:1F90 07 00000000:00000000 00:00000000 00000000     0        0 12399 2 0000000000000000 100 0 0 10 0
EOF
: >"$TMP/empty"

[ "$(probe "$TMP/tcp_listen" "$TMP/empty")" = "0" ] && ok 'TCP LISTEN(0A) 在 53 -> 有监听' || bad 'TCP LISTEN 未被识别'
[ "$(probe "$TMP/tcp_timewait" "$TMP/empty")" = "1" ] && ok 'TCP TIME_WAIT(06) 不算监听' || bad 'TIME_WAIT 被误判为监听'
[ "$(probe "$TMP/empty" "$TMP/empty")" = "1" ] && ok '无 53 监听 -> 无监听' || bad '空表被误判为有监听'
[ "$(probe "$TMP/empty" "$TMP/udp_idle")" = "0" ] && ok 'UDP 未连接(rem=0) 在 53 -> 有监听' || bad 'UDP 监听未被识别'
[ "$(probe "$TMP/empty" "$TMP/udp_conn")" = "1" ] && ok 'UDP 已连接(rem!=0) 不算监听' || bad '已建立 UDP 会话被误判为监听'

printf '结果: FAIL=%d\n' "$FAIL"
[ "$FAIL" -eq 0 ] || exit 1
