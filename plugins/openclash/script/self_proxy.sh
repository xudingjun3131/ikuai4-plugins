#!/bin/bash
# OpenClash v1.0.34.2 · 设备自身流量代理（fake-ip 目标选择性 REDIRECT）
# 由 transparent.sh 的 self-* 动作转发调用（Go 引擎 /api/transparent 动作白名单）。
# stdout 只输出一行 JSON；诊断写 $LOG，不写 stderr。
#
# [v1.0.33.0 根因修复] 1.0.32.0-32.2 用「全量 nat OUTPUT -j REDIRECT --to-ports
# redir-port」, 把设备自身所有 TCP 都劫进 mihomo。真机 mihomo 日志坐实: 设备自身
# 访问境外域名(走代理节点)能通, 但访问国内域名命中 DIRECT 时, mihomo 的 DIRECT
# 出站(真实 IP, 不带 SO_MARK)又被 OUTPUT REDIRECT 劫回自身 ->
# `reject loopback connection` -> 自检 EOF -> 自动撤除 -> 默认配置业务永不激活。
# 三轮堆 emark / cgroup / mark 私有原语去「排除 mihomo 自身」都没解决, 因为
# iKuai 的 EMARK 是应用 ID 标记, 与 mihomo 的 SO_MARK(skb->mark) 根本不是一个域。
#
# 本版改为「目标选择性」: 设备自身 DNS 走 mihomo 的 fake-ip 监听, 需走代理的域名
# 解析成 fake-ip 段(198.18.0.0/16), 只把这个目标段的 TCP REDIRECT 到 redir-port。
# 关键不变量: mihomo 的任何出站(直连真实 IP / 节点 IP)都不可能落在 fake-ip 段,
# 因此永远不会被劫回自己 -> 回环从根上消失, 无需任何进程/mark 级排除。
# 国内 DIRECT 目标解析出真实 IP, 不在 fake-ip 段 -> 不进链 -> 直连通。
# 这正是 admin 的目标: 设备自身能访问 google(境外, 走代理节点)。
#
# 四层护栏保留:
#   1) fail-closed: 下发前校验 redir-port / fake-ip-range / dns.listen 齐备,
#      规则集 iptables-restore --test 通过, 任一不满足一条规则都不落。
#   2) 排除层: 回环/私网/保留地址、mihomo 各监听端口含 DNS/控制面一律 RETURN。
#   3) 运行时自检 + 自动撤除: apply 返回 pending 后由 Go 侧从引擎进程发起
#      HTTPS 自检(默认境外目标), 失败立即 self-remove; watchdog 失联 3 tick 撤除。
#   4) 一键回退: self-remove 幂等, 只撤 OUTPUT 跳链/本链/state, 不碰 PREROUTING。
# v1.0.34.2 起默认不接管；只有用户明确授权写 self-proxy.enabled 才自动恢复。
# DDNS 公网 IP 探测/更新域在 fake-ip-filter 中始终直连，防止代理出口写入域名。
set -u

OC_DATA_DIR="${OC_DATA_DIR:-${EXT_PLUGIN_CONFIG_DIR:-/tmp}/openclash}"
OC_INSTALL_DIR="${OC_INSTALL_DIR:-$(cd "$(dirname "$0")/.." 2>/dev/null && pwd)}"
CFG="$OC_DATA_DIR/config.yaml"
EXTDIR="$OC_INSTALL_DIR/ext"
LIBDIR="$OC_DATA_DIR/xtables_lib"
LOG="$OC_DATA_DIR/logs/transparent-self.log"
RULES="$OC_DATA_DIR/self-proxy.rules"
PROBE_RULES="$OC_DATA_DIR/logs/.self-probe.rules"
STATE="$OC_DATA_DIR/transparent.self.state"
IPT="${OC_IPT:-/usr/sbin/iptables}"
IPTRESTORE="${OC_IPTRESTORE:-/usr/sbin/iptables-restore}"
IP="${OC_IP:-/sbin/ip}"
CGROOT="${OC_CGROUP_ROOT:-/sys/fs/cgroup}"
PROCROOT="${OC_PROC_ROOT:-/proc}"

# [v1.0.34.18] mihomo 现在只监听 lan1 真实内网 IP(bind-address / dns.listen 不再是
# 0.0.0.0)。nat OUTPUT 里 REDIRECT 会把目的改成 127.0.0.1, 只绑 lan1 IP 的 mihomo
# 收不到 → 设备自身流量/DNS 全部失效。这里改 DNAT 到 lan1 IP:<port>:
# 本机发往自身 lan1 IP 的包走 loopback 本地投递, 正好落到 mihomo 的监听地址。
__selfdir="$(cd "$(dirname "$0")" 2>/dev/null && pwd)"
[ -f "$__selfdir/plugin_lan_bind.sh" ] && . "$__selfdir/plugin_lan_bind.sh"
self_bind_ip(){
  local a=""
  if type lan_bind_addr >/dev/null 2>&1; then
    a=$(lan_bind_addr 2>/dev/null | head -1)
  fi
  case "$a" in ''|'*') a=127.0.0.1 ;; esac
  printf '%s' "$a"
}

CHAIN=OPENCLASH_SELF
MARK=2333                 # mihomo routing-mark（SO_MARK），与 defaultConfig 注入一致
CGROUP="openclash-self"   # cgroup 子目录名
CLASSID=2333              # cgroup v1 net_cls.classid（与 MARK 同值，语义统一）
FAKEIP_DEFAULT="198.18.0.0/16"   # mihomo fake-ip-range 默认段
BYPASS="0.0.0.0/8 10.0.0.0/8 127.0.0.0/8 169.254.0.0/16 172.16.0.0/12 192.168.0.0/16 224.0.0.0/4 240.0.0.0/4"
EXT_NAMES="libipt_REDIRECT.so libxt_TPROXY.so libxt_socket.so"

# ---- nftables 原生后端分派（与 transparent.sh 同口径）----
NFT_BIN="${OC_NFT:-/usr/sbin/nft}"
if [ "${OC_FW_BACKEND:-auto}" = "nftables" ] || { [ "${OC_FW_BACKEND:-auto}" != "iptables" ] && [ -x "$NFT_BIN" ] && grep -q "^nf_tables " /proc/modules; }; then
  exec /bin/bash "$(cd "$(dirname "$0")" && pwd)/self_proxy_nft.sh" "$@"
fi

ACTION="${1:-status}"
mkdir -p "$OC_DATA_DIR/logs" 2>/dev/null
log(){ printf '%s %s\n' "$(date '+%F %T')" "$*" >>"$LOG" 2>/dev/null; }
jout(){ printf '%s\n' "$1"; }
fail_json(){ jout "{\"ok\":false,\"action\":\"self-${ACTION}\",\"error\":\"$1\"}"; log "FAIL[$ACTION]: $1"; }
ipt(){ "$IPT" "$@" >>"$LOG" 2>&1; }

cfg_num(){
  [ -f "$CFG" ] || { printf '0'; return; }
  awk -v k="$1" '$0 ~ "^[[:space:]]*"k"[[:space:]]*:" {v=$0;sub(/^[^:]*:[[:space:]]*/,"",v);gsub(/[^0-9]/,"",v);print (v==""?0:v);exit}' "$CFG" | head -1
}
self_ports(){
  local p q
  for p in mixed-port socks-port redir-port tproxy-port; do
    q=$(cfg_num "$p"); [ -n "$q" ] && [ "$q" != "0" ] && printf '%s\n' "$q"
  done
  q=$(awk -F: '/^dns[[:space:]]*:/ {d=1;next} d&&/^[^[:space:]#]/{d=0} d&&/listen/{gsub(/[^0-9]/,"",$NF);print ($NF==""?0:$NF);exit}' "$CFG" 2>/dev/null | head -1)
  [ -n "$q" ] && [ "$q" != "0" ] && printf '%s\n' "$q"
  printf '9090\n'
}
# fake-ip 段: 从 config.yaml 的 fake-ip-range 读(如 198.18.0.1/16 -> 198.18.0.0/16),
# 读不到用默认。这是本版唯一被 REDIRECT 的目标集。
cfg_fakeip(){
  local v=""
  [ -f "$CFG" ] || { printf '%s' "$FAKEIP_DEFAULT"; return; }
  v=$(awk '/^[[:space:]]*fake-ip-range[[:space:]]*:/ {sub(/^[^:]*:[[:space:]]*/,"");gsub(/[[:space:]"'"'"']/,"");print;exit}' "$CFG" 2>/dev/null | head -1)
  [ -n "$v" ] || { printf '%s' "$FAKEIP_DEFAULT"; return; }
  # 按掩码把主机位归零(支持任意 /0-32, 不只是 /16)
  local ip="${v%%/*}" mask="${v##*/}"
  case "$mask" in ''|*[!0-9]*) mask=16 ;; esac
  [ "$mask" -ge 0 ] && [ "$mask" -le 32 ] || mask=16
  awk -v ip="$ip" -v m="$mask" 'BEGIN{
    n=split(ip,a,"."); if(n!=4){exit 1}
    v=a[1]*16777216+a[2]*65536+a[3]*256+a[4];
    div=2^(32-m); k=int(v/div)*div;
    printf "%d.%d.%d.%d/%d\n", int(k/16777216)%256, int(k/65536)%256, int(k/256)%256, int(k)%256, m
  }' 2>/dev/null || printf '%s' "$FAKEIP_DEFAULT"
}
cfg_dns_port(){
  local q
  q=$(awk -F: '/^dns[[:space:]]*:/ {d=1;next} d&&/^[^[:space:]#]/{d=0} d&&/listen/{gsub(/[^0-9]/,"",$NF);print ($NF==""?0:$NF);exit}' "$CFG" 2>/dev/null | head -1)
  [ -n "$q" ] && [ "$q" != "0" ] && printf '%s' "$q" || printf '0'
}
ensure_libdir(){
  mkdir -p "$LIBDIR" 2>/dev/null || return 1
  local f b
  for f in /usr/lib/iptables/*.so; do
    [ -f "$f" ] || continue
    b=$(basename "$f"); [ -f "$LIBDIR/$b" ] || cp "$f" "$LIBDIR/$b" 2>/dev/null
  done
  for b in $EXT_NAMES; do [ -f "$EXTDIR/$b" ] && cp -f "$EXTDIR/$b" "$LIBDIR/$b" 2>/dev/null; done
  export XTABLES_LIBDIR="$LIBDIR"
  return 0
}

# ---- 上游 DNS 排除集：mihomo 自己解析 DIRECT 域名时向这些 IP 发查询,
# 必须放行, 否则 DNS 查询被 REDIRECT 回 7874 形成 DNS 回环。----
cfg_upstream_dns(){
  [ -f "$CFG" ] || return
  awk '
    /^[[:space:]]*(default-nameserver|proxy-server-nameserver|nameserver)[[:space:]]*:/ {inb=1; next}
    inb && /^[[:space:]]*-[[:space:]]*[0-9]/ {
      v=$0; sub(/^[[:space:]]*-[[:space:]]*/,"",v);
      gsub(/[[:space:]#"'"'"'].*/,"",v);
      if (v ~ /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$/) print v; next
    }
    inb && /^[^[:space:]#]/ {inb=0}
  ' "$CFG" 2>/dev/null | sort -u
}

# ---- 生成待校验规则集（iptables-restore --test 用，不落规则）----
# 目标选择性: 只有目标是 fake-ip 段的 TCP 才 REDIRECT 到 redir-port。
# 绝不声明 :OUTPUT，否则 restore 会清空固件原有 OUTPUT 规则。
gen_self_rules(){
  local redir="$1" dns="$2" fakeip="$3" bind d u
  bind=$(self_bind_ip)
  {
    printf '*nat\n:%s - [0:0]\n' "$CHAIN"
    printf -- '-A OUTPUT -p tcp -j %s\n' "$CHAIN"
    printf -- '-A OUTPUT -p udp --dport 53 -j %s\n' "$CHAIN"
    # 1) mihomo 自身上游 DNS 查询放行(防 DNS 回环), 必须排在最前
    for u in $(cfg_upstream_dns); do
      printf -- '-A %s -p udp --dport 53 -d %s -j RETURN\n' "$CHAIN" "$u"
      printf -- '-A %s -p tcp --dport 53 -d %s -j RETURN\n' "$CHAIN" "$u"
    done
    # 2) 设备自身 DNS -> mihomo fake-ip 监听(DNAT 到 lan1 IP:port, 需代理域名返回 198.18.x.x)
    if [ "$dns" != "0" ]; then
      printf -- '-A %s -p udp --dport 53 -j DNAT --to-destination %s:%s\n' "$CHAIN" "$bind" "$dns"
      printf -- '-A %s -p tcp --dport 53 -j DNAT --to-destination %s:%s\n' "$CHAIN" "$bind" "$dns"
    fi
    printf -- '-A %s -o lo -j RETURN\n' "$CHAIN"
    for d in $BYPASS; do printf -- '-A %s -d %s -j RETURN\n' "$CHAIN" "$d"; done
    for p in $(self_ports | sort -un); do printf -- '-A %s -p tcp --dport %s -j RETURN\n' "$CHAIN" "$p"; done
    # 3) 唯一劫持: 目标为 fake-ip 段(需走代理)的 TCP -> DNAT 到 lan1 IP:redir-port
    printf -- '-A %s -p tcp -d %s -j DNAT --to-destination %s:%s\n' "$CHAIN" "$fakeip" "$bind" "$redir"
    printf 'COMMIT\n'
  } > "$RULES" 2>/dev/null
}

# ---- 撤除（幂等，只动 OUTPUT 跳链与本链/state，不碰 PREROUTING/透明链）----
do_self_remove_quiet(){
  local i
  for i in 1 2 3 4 5 6 7 8; do ipt -t nat -D OUTPUT -p tcp -j "$CHAIN" || break; done
  for i in 1 2 3 4 5 6 7 8; do ipt -t nat -D OUTPUT -p udp --dport 53 -j "$CHAIN" || break; done
  ipt -t nat -F "$CHAIN" 2>/dev/null
  ipt -t nat -X "$CHAIN" 2>/dev/null
  rm -f "$STATE"
  return 0
}
do_self_remove(){
  ensure_libdir
  do_self_remove_quiet
  log "removed"
  jout "{\"ok\":true,\"action\":\"self-remove\",\"active\":false,\"note\":\"设备自身 OUTPUT 规则已撤除并恢复直连；PREROUTING 透明链未改动\"}"
}

# ---- 能力探测：只读回读，不下发任何规则 ----
do_self_probe(){
  ensure_libdir || { fail_json "无法建立 xtables 扩展目录"; return 0; }
  local redir dns fakeip n up
  redir=$(cfg_num redir-port); [ -n "$redir" ] || redir=0
  dns=$(cfg_dns_port)
  fakeip=$(cfg_fakeip)
  n=$(cfg_upstream_dns | wc -l | tr -d ' ')
  jout "{\"ok\":true,\"action\":\"self-probe\",\"mode\":\"fakeip-selective\",\"redir_port\":$redir,\"dns_port\":$dns,\"fakeip_range\":\"$fakeip\",\"upstream_dns_excluded\":$n,\"self_mark\":$MARK,\"note\":\"仅探测未下发；只对 fake-ip 段 TCP 做 REDIRECT，mihomo 出站(真实/节点 IP)不在该段故不会回环\"}"
}

# ---- 下发 ----
do_self_apply(){
  ensure_libdir || { fail_json "无法建立 xtables 扩展目录"; return 0; }
  local redir dns fakeip u p d attached=0 bind
  redir=$(cfg_num redir-port); [ -n "$redir" ] || redir=0
  dns=$(cfg_dns_port)
  fakeip=$(cfg_fakeip)
  bind=$(self_bind_ip)
  # fail-closed: 三个要素齐备才下发
  if [ "$redir" = "0" ]; then fail_json "config.yaml 未配置 redir-port，无法接管设备自身流量"; return 0; fi
  if [ "$dns" = "0" ]; then fail_json "config.yaml 未配置 dns.listen，设备自身 DNS 无法走 fake-ip，已拒绝下发"; return 0; fi
  if [ -z "$fakeip" ]; then fail_json "无法解析 fake-ip-range，已拒绝下发"; return 0; fi
  gen_self_rules "$redir" "$dns" "$fakeip"
  "$IPTRESTORE" --test "$RULES" >>"$LOG" 2>&1 || { fail_json "规则集校验未通过，详见 transparent-self.log"; return 0; }
  do_self_remove_quiet
  ipt -t nat -N "$CHAIN" || { fail_json "创建 $CHAIN 链失败"; return 0; }
  for u in $(cfg_upstream_dns); do
    ipt -t nat -A "$CHAIN" -p udp --dport 53 -d "$u" -j RETURN
    ipt -t nat -A "$CHAIN" -p tcp --dport 53 -d "$u" -j RETURN
  done
  ipt -t nat -A "$CHAIN" -p udp --dport 53 -j DNAT --to-destination "$bind:$dns"
  ipt -t nat -A "$CHAIN" -p tcp --dport 53 -j DNAT --to-destination "$bind:$dns"
  ipt -t nat -A "$CHAIN" -o lo -j RETURN
  for d in $BYPASS; do ipt -t nat -A "$CHAIN" -d "$d" -j RETURN; done
  for p in $(self_ports | sort -un); do ipt -t nat -A "$CHAIN" -p tcp --dport "$p" -j RETURN; done
  ipt -t nat -A "$CHAIN" -p tcp -d "$fakeip" -j DNAT --to-destination "$bind:$redir" || { fail_json "fake-ip 段 DNAT 下发失败"; do_self_remove_quiet; return 0; }
  ipt -t nat -I OUTPUT 1 -p tcp -j "$CHAIN" || { fail_json "OUTPUT TCP 跳链下发失败"; do_self_remove_quiet; return 0; }
  ipt -t nat -I OUTPUT 1 -p udp --dport 53 -j "$CHAIN" || { fail_json "OUTPUT DNS(UDP) 跳链下发失败"; do_self_remove_quiet; return 0; }
  printf 'mode=fakeip-selective redir=%s dns=%s fakeip=%s bind=%s pending=1\n' "$redir" "$dns" "$fakeip" "$bind" > "$STATE"
  log "applied(pending) mode=fakeip-selective redir=$redir dns=$dns fakeip=$fakeip bind=$bind"
  jout "{\"ok\":true,\"action\":\"self-apply\",\"pending\":true,\"mode\":\"fakeip-selective\",\"redir_port\":$redir,\"dns_port\":$dns,\"fakeip_range\":\"$fakeip\",\"bind_addr\":\"$bind\",\"self_mark\":$MARK,\"note\":\"只对 fake-ip 段 TCP 做 DNAT；设备自身 DNS 走 fake-ip 监听；mihomo 出站不在该段故无回环。等待引擎侧设备自身 HTTPS 自检，失败自动撤除\"}"
}

self_commit(){
  [ -f "$STATE" ] || { fail_json "无待确认的 self-proxy state"; return 0; }
  sed -i 's/ pending=1//' "$STATE" 2>/dev/null || true
  log "committed"
  jout "{\"ok\":true,\"action\":\"self-commit\",\"active\":true}"
}

do_self_status(){
  ensure_libdir
  local active=0 pending=0 mode=none jumps=0 rules=0
  if [ -f "$STATE" ]; then
    active=1
    grep -q 'pending=1' "$STATE" && pending=1
    mode=$(awk -F'[= ]' '/^mode=/{print $2;exit}' "$STATE" 2>/dev/null)
    [ -n "$mode" ] || mode=none
  fi
  jumps=$("$IPT" -t nat -S OUTPUT 2>/dev/null | grep -c -- "-j $CHAIN")
  # state 在数据盘会跨重启保留，但 iptables 会丢；缺跳链时绝不能假报 active。
  [ "$jumps" -lt 2 ] && active=0
  rules=$("$IPT" -t nat -S "$CHAIN" 2>/dev/null | grep -c -- '^-A')
  jout "{\"ok\":true,\"action\":\"self-status\",\"active\":$active,\"pending\":$pending,\"mode\":\"$mode\",\"output_jumps\":$jumps,\"chain_rules\":$rules}"
}

case "$ACTION" in
  probe)        do_self_probe ;;
  apply)        do_self_apply ;;
  remove)       do_self_remove ;;
  commit)       self_commit ;;
  status)       do_self_status ;;
  *)            fail_json "未知 self 动作: $ACTION" ;;
esac