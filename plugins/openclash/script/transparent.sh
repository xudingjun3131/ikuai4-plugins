#!/bin/bash
# OpenClash v1.0.11 · 透明流量接管（iptables REDIRECT/TPROXY + TUN 设备节点）
# 由 Go 引擎 /api/transparent 调用，动作: status | validate | apply | remove | ensure-tun
# 约定: stdout 只输出一行 JSON（引擎解析）；诊断日志写 $LOG（stderr 不用）。
#
# 背景（解出固件 vmlinux 5.10.194 实证）:
#  - 内核 built-in xt_TPROXY / xt_socket / nf_nat_redirect / tun，不进 .ko 清单
#  - 固件 usr/lib/iptables 64 个 .so 缺 libipt_REDIRECT.so / libxt_TPROXY.so /
#    libxt_socket.so（uClibc ABI），本插件随包带在 ext/ 目录
#  - 不写固件目录：把固件 64 个原有扩展 + 本插件 3 个合并进插件数据目录，
#    经 XTABLES_LIBDIR 指过去（iptables 1.8.3 libxtables 支持该环境变量），
#    因此 /usr/lib/iptables 只读也能用
#  - nftables 加不了：内核无 nf_tables 子系统，如实标注，不造假
set -u

OC_DATA_DIR="${OC_DATA_DIR:-${EXT_PLUGIN_CONFIG_DIR:-/tmp}/openclash}"
OC_INSTALL_DIR="${OC_INSTALL_DIR:-$(cd "$(dirname "$0")/.." 2>/dev/null && pwd)}"
CFG="$OC_DATA_DIR/config.yaml"
EXTDIR="$OC_INSTALL_DIR/ext"
LIBDIR="$OC_DATA_DIR/xtables_lib"
LOG="$OC_DATA_DIR/logs/transparent.log"
RULES="$OC_DATA_DIR/transparent.rules"
STATE="$OC_DATA_DIR/transparent.state"

IPT="${OC_IPT:-/usr/sbin/iptables}"
IP="${OC_IP:-/sbin/ip}"
IPTRESTORE="${OC_IPTRESTORE:-/usr/sbin/iptables-restore}"

MARK=1
TABLE=100
TCP_CHAIN=OPENCLASH_TCP
UDP_CHAIN=OPENCLASH_UDP
DNS_CHAIN=OPENCLASH_DNS
# [v1.0.26] filter 层 WAN 入站防护链
GUARD_CHAIN=OPENCLASH_WAN_GUARD
BYPASS="0.0.0.0/8 10.0.0.0/8 127.0.0.0/8 169.254.0.0/16 172.16.0.0/12 192.168.0.0/16 224.0.0.0/4 240.0.0.0/4"
# [v1.0.25] 只有 LAN(RFC1918 私网源)客户端才跳进透明链。公网源包(WAF 透明反代 /
# 公网→公网转发 / 扫描器经 NAT 进来)从 LAN 口入时 guard_lines 的 -i wan 与
# -d 自身 IP 都匹配不到, 旧规则会把它 REDIRECT 到 7892 当成开放代理请求 →
# 海量扫描型连接 / 上行放大 / CPU 内存飙高。此处按源地址收敛。
LAN_SRC="10.0.0.0/8 172.16.0.0/12 192.168.0.0/16"
EXT_NAMES="libipt_REDIRECT.so libxt_TPROXY.so libxt_socket.so"

# [v1.0.22] 端口转发(DNAT)保护。
# -I PREROUTING 1 -p tcp -j OPENCLASH_TCP + 链末兜底 REDIRECT 会在 iKuai 的
# DNAT 规则之前把入站 TCP 接到本地 redir-port: 外网客户端连的是路由器 WAN
# 地址, 被劫到 mihomo 后 TLS 握手拿到错误应答 → 报 SSL 错误、端口映射失效。
# 入站报文在 nat PREROUTING 时目的地址仍是路由器自身 IP, 且从默认路由口进入;
# 透明代理只该接管 LAN 发起的流量。用两条 RETURN 放行它们回 PREROUTING,
# 让 iKuai 的 DNAT 继续处理(含 LAN→WAN IP 的 hairpin), 不动任何 DNAT 规则。
own_ipv4s(){
  "$IP" addr show 2>/dev/null | awk '$1=="inet" { split($2,a,"/"); print a[1] }' | sort -u
}
wan_devs(){
  "$IP" route show 2>/dev/null | grep '^default ' | sed -n 's/.* dev \([^ ]*\).*/\1/p' | sort -u
}
# [v1.0.26] 从 config.yaml 读 mihomo 实际监听端口, 不硬编码; 0/空表示未启用
wan_guard_ports(){
  local p
  for p in $(cfg_num mixed-port) $(cfg_num socks-port) $(cfg_num redir-port) $(cfg_num tproxy-port) $(cfg_dns_port); do
    [ -n "$p" ] && [ "$p" != "0" ] && printf '%s\n' "$p"
  done | sort -un
}
# 生成一条链里的保护 RETURN: ① 目的是自身任一 IPv4 ② 从 WAN(默认路由)口进入
guard_lines(){
  local chain="$1" x d
  for x in $(own_ipv4s); do printf -- '-A %s -d %s/32 -j RETURN\n' "$chain" "$x"; done
  for d in $(wan_devs); do printf -- '-A %s -i %s -j RETURN\n' "$chain" "$d"; done
}
# 下发同一组保护 RETURN 到真实链(gen_rules 只生成文本供 --test)
apply_guards(){
  local chain="$1" table="$2" x d
  for x in $(own_ipv4s); do ipt -t "$table" -A "$chain" -d "$x/32" -j RETURN; done
  for d in $(wan_devs); do ipt -t "$table" -A "$chain" -i "$d" -j RETURN; done
}

mkdir -p "$OC_DATA_DIR/logs" 2>/dev/null
log(){ printf '%s %s\n' "$(date '+%F %T')" "$*" >>"$LOG" 2>/dev/null; }

jout(){ printf '%s\n' "$1"; }
fail_json(){ jout "{\"ok\":false,\"action\":\"${ACTION:-unknown}\",\"error\":\"$1\"}"; log "FAIL: $1"; }

# ---- 端口 / TUN 开关：从 config.yaml 顶层标量读取（只取数字/布尔，不引入任意字符串）----
cfg_num(){
  [ -f "$CFG" ] || { printf '0'; return; }
  awk -v k="$1" '
    $0 ~ "^[[:space:]]*"k"[[:space:]]*:" { v=$0; sub(/^[^:]*:[[:space:]]*/,"",v); gsub(/[^0-9]/,"",v); print (v==""?0:v); exit }
  ' "$CFG" | head -1
}
cfg_flag(){
  [ -f "$CFG" ] || { printf '0'; return; }
  if awk -v k="$1" '$0 ~ "^[[:space:]]*"k"[[:space:]]*:" { v=$0; if (v ~ /true|yes|1/) print 1; else print 0; exit }' "$CFG" | grep -q 1; then printf '1'; else printf '0'; fi
}
# 只取 tun: 顶层块内的键，避免和 dns.enable / 其他块同名键混淆
# v1.0.17: 抄 OpenWrt OpenClash 的 enable_redirect_dns —— LAN 53 端口重定向到内核
# DNS 监听。没有 dns.listen 时不下发, 避免把 DNS 全部打黑洞。
cfg_dns_port(){
  [ -f "$CFG" ] || { printf '0'; return; }
  awk -F: '/^dns[[:space:]]*:/ {d=1; next} d && /^[^[:space:]#]/ {d=0} \
    d && /listen/ {gsub(/[^0-9]/,"",$NF); print ($NF==""?0:$NF); exit}' "$CFG" | head -1
}
cfg_tun_flag(){
  [ -f "$CFG" ] || { printf '0'; return; }
  local v
  v=$(awk -v k="$1" '
    /^tun[[:space:]]*:/ {intun=1; next}
    intun && /^[^[:space:]#]/ {intun=0}
    intun && $0 ~ "^[[:space:]]*"k"[[:space:]]*:" { if ($0 ~ /true|yes/) print 1; else print 0; exit }
  ' "$CFG" | head -1)
  [ -n "$v" ] && printf '%s' "$v" || printf '0'
}

# ---- 合并 xtables 扩展目录 ----
ensure_libdir(){
  mkdir -p "$LIBDIR" 2>/dev/null || return 1
  local f b
  for f in /usr/lib/iptables/*.so; do
    [ -f "$f" ] || continue
    b=$(basename "$f")
    [ -f "$LIBDIR/$b" ] || cp "$f" "$LIBDIR/$b" 2>/dev/null
  done
  # 本插件 3 个扩展始终以包内版本为准（升级后自动刷新）
  for b in $EXT_NAMES; do
    [ -f "$EXTDIR/$b" ] && cp -f "$EXTDIR/$b" "$LIBDIR/$b" 2>/dev/null
  done
  export XTABLES_LIBDIR="$LIBDIR"
  return 0
}
ext_count(){
  local n=0 b
  for b in $EXT_NAMES; do [ -f "$LIBDIR/$b" ] && n=$((n+1)); done
  printf '%s' "$n"
}

# ---- 生成待校验规则集（iptables-restore --test 用，不落规则）----
gen_rules(){
  local redir="$1" tproxy="$2" dns="$3" d s p
  {
    printf '*nat\n:PREROUTING ACCEPT [0:0]\n:%s - [0:0]\n:%s - [0:0]\n' "$TCP_CHAIN" "$DNS_CHAIN"
    # [v1.0.25] 按私网源分三条跳链; 公网源不跳链, 走正常转发路径
    for s in $LAN_SRC; do printf -- '-A PREROUTING -p tcp -s %s -j %s\n' "$s" "$TCP_CHAIN"; done
    for s in $LAN_SRC; do
      printf -- '-A PREROUTING -p udp --dport 53 -s %s -j %s\n' "$s" "$DNS_CHAIN"
      printf -- '-A PREROUTING -p tcp --dport 53 -s %s -j %s\n' "$s" "$DNS_CHAIN"
    done
    if [ "$dns" != "0" ]; then printf -- '-A %s -p udp --dport 53 -j REDIRECT --to-ports %s\n' "$DNS_CHAIN" "$dns"; fi
    if [ "$dns" != "0" ]; then printf -- '-A %s -p tcp --dport 53 -j REDIRECT --to-ports %s\n' "$DNS_CHAIN" "$dns"; fi
    guard_lines "$TCP_CHAIN"
    for d in $BYPASS; do printf -- '-A %s -d %s -j RETURN\n' "$TCP_CHAIN" "$d"; done
    if [ "$redir" != "0" ]; then printf -- '-A %s -p tcp -j REDIRECT --to-ports %s\n' "$TCP_CHAIN" "$redir"; fi
    printf 'COMMIT\n*mangle\n:PREROUTING ACCEPT [0:0]\n:%s - [0:0]\n' "$UDP_CHAIN"
    for s in $LAN_SRC; do printf -- '-A PREROUTING -s %s -j %s\n' "$s" "$UDP_CHAIN"; done
    printf -- '-A %s -m socket --transparent -j RETURN\n' "$UDP_CHAIN"
    # [v1.0.23] 回程/本机归属 UDP 排除: 本固件 libdir 无 libxt_conntrack.so,
    # 无法用 --ctdir REPLY(iptables-restore --test 实测 Couldn't load match),
    # 取反 --ctdir 在 legacy 亦报 cannot be inverted; 照抄会让 --test 失败 ->
    # do_apply 撤旧后拒发, 透明规则全断。改用设备自带 libxt_socket.so 的
    # --nowildcard, 在 TPROXY 兜底前把「本机已建立/通配 LISTEN socket 的 UDP 包」
    # RETURN, 避免被二次 TPROXY; 接口级回程排除由下方 guard 的
    # -i <wan_dev> RETURN 承担(1.0.22 已在链上, 可复验)。
    printf -- '-A %s -m socket --nowildcard -j RETURN\n' "$UDP_CHAIN"
    guard_lines "$UDP_CHAIN"
    for d in $BYPASS; do printf -- '-A %s -d %s -j RETURN\n' "$UDP_CHAIN" "$d"; done
    if [ "$tproxy" != "0" ]; then printf -- '-A %s -p udp -j TPROXY --on-port %s --on-ip 0.0.0.0 --tproxy-mark %s\n' "$UDP_CHAIN" "$tproxy" "$MARK"; fi
    printf 'COMMIT\n'
    # [v1.0.26] filter 层: 拦从 WAN 口进入的到 mihomo 各监听端口的连接。
    # 1.0.25 的 PREROUTING 私网源限定只拦「公网源被 REDIRECT」; mihomo 默认
    # bind-address '*' + allow-lan true → 7890/7891/7892/7874 监听 0.0.0.0,
    # WAN 口仍能直接连入当开放代理。按 wan_devs × 实际端口逐条 DROP。
    printf '*filter\n:INPUT ACCEPT [0:0]\n:%s - [0:0]\n' "$GUARD_CHAIN"
    printf -- '-A INPUT -j %s\n' "$GUARD_CHAIN"
    for d in $(wan_devs); do
      for p in $(wan_guard_ports); do
        printf -- '-A %s -i %s -p tcp --dport %s -j DROP\n' "$GUARD_CHAIN" "$d" "$p"
        printf -- '-A %s -i %s -p udp --dport %s -j DROP\n' "$GUARD_CHAIN" "$d" "$p"
      done
    done
    printf 'COMMIT\n'
  } > "$RULES" 2>/dev/null
}

ipt(){ "$IPT" "$@" >>"$LOG" 2>&1; }

# ---- 撤除（幂等：跳链、链、策略路由全清）----
# [v1.0.28] WAN 入站防护独立幂等动作: 只管 filter INPUT 的 GUARD_CHAIN,
# 不碰 nat/mangle 透明链、不读写 STATE。与透明规则生命周期解耦 ——
# 缺陷(1.0.26 真机复现): guard 挂在 do_apply 内, 而 service.sh stop() 每次调
# transparent.sh remove, do_remove 会把 GUARD_CHAIN 一并清掉; restart = stop+start,
# start 只拉引擎不重建 guard → 稳态/restart 后 wan_guard=0, WAN 口代理端口全开。
# 修复: WAN guard 常驻, 只有显式停用本防护时才撤; 引擎 ticker / service.sh start
# 周期调本动作做幂等自检(先摘旧跳链/清旧链再重建), 掉链后 <=1 个 tick 自愈。
do_wan_guard(){
  ensure_libdir
  local d p
  # 幂等: 先摘所有旧 INPUT 跳链, 清/删旧链, 再重建。避免重复挂载累积。
  for i in 1 2 3 4 5 6 7 8; do ipt -t filter -D INPUT -j "$GUARD_CHAIN" || break; done
  ipt -t filter -F "$GUARD_CHAIN" 2>/dev/null
  ipt -t filter -X "$GUARD_CHAIN" 2>/dev/null
  ipt -t filter -N "$GUARD_CHAIN"
  for d in $(wan_devs); do
    for p in $(wan_guard_ports); do
      ipt -t filter -A "$GUARD_CHAIN" -i "$d" -p tcp --dport "$p" -j DROP
      ipt -t filter -A "$GUARD_CHAIN" -i "$d" -p udp --dport "$p" -j DROP
    done
  done
  ipt -t filter -I INPUT 1 -j "$GUARD_CHAIN" || { fail_json "WAN 防护链下发失败"; return 1; }
  log "wan-guard rebuilt"
  # apply 内部复用时会接 do_status 再输出一行, 故支持静默模式避免双 JSON。
  if [ "${OC_WG_SILENT:-0}" != "1" ]; then
    jout "{\"ok\":true,\"action\":\"wan-guard\",\"note\":\"WAN 入站防护链已幂等重建\"}"
  fi
  return 0
}

do_remove(){
  ensure_libdir
  local i s
  # 旧形态(无 -s): 升级前 1.0.24 及更早版本下发的规则, 必须一并清掉,
  # 否则残留在 PREROUTING 首部会把公网源继续送进透明链。
  for i in 1 2 3 4 5 6 7 8; do ipt -t nat    -D PREROUTING -p tcp -j "$TCP_CHAIN" || break; done
  for i in 1 2 3 4 5 6 7 8; do ipt -t mangle -D PREROUTING        -j "$UDP_CHAIN" || break; done
  for i in 1 2 3 4 5 6 7 8; do ipt -t nat -D PREROUTING -p udp --dport 53 -j "$DNS_CHAIN" || break; done
  for i in 1 2 3 4 5 6 7 8; do ipt -t nat -D PREROUTING -p tcp --dport 53 -j "$DNS_CHAIN" || break; done
  # [v1.0.25] 新形态(带 -s 私网源)
  for s in $LAN_SRC; do
    for i in 1 2 3 4 5 6 7 8; do ipt -t nat    -D PREROUTING -p tcp -s "$s" -j "$TCP_CHAIN" || break; done
    for i in 1 2 3 4 5 6 7 8; do ipt -t mangle -D PREROUTING -s "$s" -j "$UDP_CHAIN" || break; done
    for i in 1 2 3 4 5 6 7 8; do ipt -t nat -D PREROUTING -p udp --dport 53 -s "$s" -j "$DNS_CHAIN" || break; done
    for i in 1 2 3 4 5 6 7 8; do ipt -t nat -D PREROUTING -p tcp --dport 53 -s "$s" -j "$DNS_CHAIN" || break; done
  done
  ipt -t nat    -F "$DNS_CHAIN"; ipt -t nat    -X "$DNS_CHAIN"
  ipt -t nat    -F "$TCP_CHAIN"; ipt -t nat    -X "$TCP_CHAIN"
  ipt -t mangle -F "$UDP_CHAIN"; ipt -t mangle -X "$UDP_CHAIN"
  # [v1.0.28] WAN 防护链不再随透明规则撤除: guard 防的是 mihomo 监听端口本身,
  # 与「透明引流是否 active」无关。stop()/restart()→remove 不得摘掉它, 否则
  # WAN 口代理端口重新全开(1.0.26 真机缺陷)。由 do_wan_guard 独立常驻 + 自愈。
  "$IP" rule  del fwmark "$MARK" table "$TABLE" >>"$LOG" 2>&1
  "$IP" route del local 0.0.0.0/0 dev lo table "$TABLE" >>"$LOG" 2>&1
  rm -f "$STATE"
  log "removed"
  return 0
}

# ---- 应用 ----
do_apply(){
  ensure_libdir || { fail_json "无法建立 xtables 扩展目录"; return 1; }
  local redir tproxy dns d s p
  redir=$(cfg_num redir-port); tproxy=$(cfg_num tproxy-port); dns=$(cfg_dns_port)
  [ -n "$redir" ]   || redir=0
  [ -n "$tproxy" ]  || tproxy=0
  [ -n "$dns" ]     || dns=0
  if [ "$redir" = "0" ] && [ "$tproxy" = "0" ]; then
    fail_json "config.yaml 未配置 redir-port 或 tproxy-port，请先在配置页开启透明端口"; return 1
  fi
  if [ "$(ext_count)" -lt 3 ]; then
    fail_json "三个 iptables 用户态扩展未齐备，无法下发透明规则"; return 1
  fi
  gen_rules "$redir" "$tproxy" "$dns"
  "$IPTRESTORE" --test "$RULES" >>"$LOG" 2>&1 || { fail_json "规则集校验未通过，详见 transparent.log"; return 1; }
  do_remove
  if [ "$dns" != "0" ]; then
    ipt -t nat -N "$DNS_CHAIN"
    ipt -t nat -A "$DNS_CHAIN" -p udp --dport 53 -j REDIRECT --to-ports "$dns" || { fail_json "DNS UDP 重定向失败"; return 1; }
    ipt -t nat -A "$DNS_CHAIN" -p tcp --dport 53 -j REDIRECT --to-ports "$dns" || { fail_json "DNS TCP 重定向失败"; return 1; }
    # [v1.0.25] DNS 跳链同样只拦 LAN 私网源
    for s in $LAN_SRC; do
      ipt -t nat -I PREROUTING 1 -p udp --dport 53 -s "$s" -j "$DNS_CHAIN" || { fail_json "DNS UDP 跳链失败"; return 1; }
      ipt -t nat -I PREROUTING 1 -p tcp --dport 53 -s "$s" -j "$DNS_CHAIN" || { fail_json "DNS TCP 跳链失败"; return 1; }
    done
  fi
  if [ "$redir" != "0" ]; then
    ipt -t nat -N "$TCP_CHAIN"
    apply_guards "$TCP_CHAIN" nat
    for d in $BYPASS; do ipt -t nat -A "$TCP_CHAIN" -d "$d" -j RETURN; done
    ipt -t nat -A "$TCP_CHAIN" -p tcp -j REDIRECT --to-ports "$redir" || { fail_json "REDIRECT 规则下发失败"; return 1; }
    # [v1.0.25] 只把私网源 TCP 送进透明链
    for s in $LAN_SRC; do
      ipt -t nat -I PREROUTING 1 -p tcp -s "$s" -j "$TCP_CHAIN" || { fail_json "nat 跳链下发失败"; return 1; }
    done
  fi
  if [ "$tproxy" != "0" ]; then
    "$IP" rule  add fwmark "$MARK" table "$TABLE" >>"$LOG" 2>&1
    "$IP" route add local 0.0.0.0/0 dev lo table "$TABLE" >>"$LOG" 2>&1
    ipt -t mangle -N "$UDP_CHAIN"
    ipt -t mangle -A "$UDP_CHAIN" -m socket --transparent -j RETURN || { fail_json "socket 匹配规则下发失败"; return 1; }
    # [v1.0.23] 与 gen_rules 同步: 前置 reply/本机归属排除(设备原生, 不依赖 conntrack)
    ipt -t mangle -A "$UDP_CHAIN" -m socket --nowildcard -j RETURN
    apply_guards "$UDP_CHAIN" mangle
    for d in $BYPASS; do ipt -t mangle -A "$UDP_CHAIN" -d "$d" -j RETURN; done
    ipt -t mangle -A "$UDP_CHAIN" -p udp -j TPROXY --on-port "$tproxy" --on-ip 0.0.0.0 --tproxy-mark "$MARK" || { fail_json "TPROXY 规则下发失败"; return 1; }
    # [v1.0.25] mangle UDP 跳链同样只拦私网源
    for s in $LAN_SRC; do
      ipt -t mangle -I PREROUTING 1 -s "$s" -j "$UDP_CHAIN" || { fail_json "mangle 跳链下发失败"; return 1; }
    done
  fi
  # [v1.0.28] WAN 防护走独立幂等动作(与 do_apply 解耦), 保证 apply 也重建一次。
  OC_WG_SILENT=1 do_wan_guard || return 1
  printf 'redir=%s tproxy=%s dns=%s\n' "$redir" "$tproxy" "$dns" > "$STATE"
  log "applied redir=$redir tproxy=$tproxy"
  return 0
}

# ---- TUN 设备节点 ----
do_ensure_tun(){
  if [ -e /dev/net/tun ]; then jout "{\"ok\":true,\"action\":\"ensure-tun\",\"tun_device\":1,\"note\":\"节点已存在\"}"; return 0; fi
  mkdir -p /dev/net 2>/dev/null
  mknod /dev/net/tun c 10 200 2>>"$LOG" || { fail_json "创建 /dev/net/tun 失败（需 root，且 /dev 可写）"; return 1; }
  chmod 0666 /dev/net/tun 2>>"$LOG"
  jout "{\"ok\":true,\"action\":\"ensure-tun\",\"tun_device\":1,\"note\":\"节点已创建 c 10 200\"}"
  log "created /dev/net/tun"
  return 0
}

do_status(){
  ensure_libdir
  local redir tproxy tundev tunen autoroute active=0 iprule=0 iproute=0 ec libready=0 wg=0 wgn=0
  redir=$(cfg_num redir-port); tproxy=$(cfg_num tproxy-port)
  [ -n "$redir" ]  || redir=0
  [ -n "$tproxy" ] || tproxy=0
  [ -e /dev/net/tun ] && tundev=1 || tundev=0
  tunen=$(cfg_tun_flag enable); autoroute=$(cfg_tun_flag auto-route)
  [ -f "$STATE" ] && active=1
  "$IP" rule show 2>/dev/null | grep -q "fwmark" && iprule=1
  "$IP" route show table "$TABLE" 2>/dev/null | grep -q "local default" && iproute=1
  ec=$(ext_count)
  [ -d "$LIBDIR" ] && libready=1
  # [v1.0.22] 端口转发保护 RETURN 是否真在链上(可只读回读, 无需 shell 登设备)
  local guard_tcp=0 guard_udp=0 reply_exclude=0 x
  for x in $(own_ipv4s); do
    "$IPT" -t nat -S "$TCP_CHAIN" 2>/dev/null | grep -q -- "-d $x/32 -j RETURN" && guard_tcp=$((guard_tcp+1))
    "$IPT" -t mangle -S "$UDP_CHAIN" 2>/dev/null | grep -q -- "-d $x/32 -j RETURN" && guard_udp=$((guard_udp+1))
  done
  # [v1.0.23] reply 方向排除是否在链上(只读回读, 无需设备侧 console)
  "$IPT" -t mangle -S "$UDP_CHAIN" 2>/dev/null | grep -q -- "-m socket --nowildcard -j RETURN" && reply_exclude=1
  # [v1.0.26] WAN 防护链是否在位(只读回读)
  "$IPT" -t filter -S INPUT 2>/dev/null | grep -q -- "-j $GUARD_CHAIN" && wg=1
  wgn=$("$IPT" -t filter -S "$GUARD_CHAIN" 2>/dev/null | grep -c -- '-j DROP')
  jout "{\"ok\":true,\"action\":\"status\",\"iptables\":\"legacy\",\"ext_deployed\":$ec,\"libdir_ready\":$libready,\"tun_device\":$tundev,\"tun_enable\":$tunen,\"tun_auto_route\":$autoroute,\"redir_port\":$redir,\"tproxy_port\":$tproxy,\"rules_active\":$active,\"ip_rule\":$iprule,\"ip_route\":$iproute,\"port_forward_guard\":$guard_tcp,\"port_forward_guard_udp\":$guard_udp,\"reply_exclude_udp\":$reply_exclude,\"nftables\":\"unsupported\",\"nftables_note\":\"内核无 nf_tables 子系统，补 nft 工具也无效\",\"wan_guard\":$wg,\"wan_guard_drop\":$wgn}"
}

ACTION="${1:-status}"
case "$ACTION" in
  status)      do_status ;;
  validate)    ensure_libdir || { fail_json "无法建立 xtables 扩展目录"; exit 1; }; \
               redir=$(cfg_num redir-port); tproxy=$(cfg_num tproxy-port); \
               [ -n "$redir" ] || redir=0; [ -n "$tproxy" ] || tproxy=0; \
               if [ "$redir" = "0" ] && [ "$tproxy" = "0" ]; then fail_json "config.yaml 未配置 redir-port 或 tproxy-port"; exit 1; fi; \
               gen_rules "$redir" "$tproxy" "$(cfg_dns_port)"; \
               if "$IPTRESTORE" --test "$RULES" >>"$LOG" 2>&1; then jout "{\"ok\":true,\"action\":\"validate\",\"ext_deployed\":$(ext_count),\"redir_port\":$redir,\"tproxy_port\":$tproxy,\"note\":\"规则集解析通过，未落任何规则\"}"; else fail_json "规则集校验未通过，详见 transparent.log"; fi ;;
  apply)       do_apply && do_status ;;
  remove)      do_remove && do_status ;;
  wan-guard)   do_wan_guard ;;
  ensure-tun)  do_ensure_tun ;;
  *)           fail_json "未知动作: $ACTION" ;;
esac
