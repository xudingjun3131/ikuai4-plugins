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
#  - v1.0.35 起内核已内置 nf_tables + nft_* 模块与 /usr/sbin/nft v1.0.6：
#    优先走 nftables 原生后端 transparent_nft.sh，iptables-legacy 作为回退；
#    可用 OC_FW_BACKEND=iptables|nftables|auto 覆盖（默认 auto）。
set -u

OC_DATA_DIR="${OC_DATA_DIR:-${EXT_PLUGIN_CONFIG_DIR:-/tmp}/openclash}"
OC_INSTALL_DIR="${OC_INSTALL_DIR:-$(cd "$(dirname "$0")/.." 2>/dev/null && pwd)}"
CFG="$OC_DATA_DIR/config.yaml"
EXTDIR="$OC_INSTALL_DIR/ext"
LIBDIR="$OC_DATA_DIR/xtables_lib"
LOG="$OC_DATA_DIR/logs/transparent.log"
RULES="$OC_DATA_DIR/transparent.rules"
LIVE_RULES="$OC_DATA_DIR/transparent.live.rules"
LIVE_SAVE="$OC_DATA_DIR/transparent.live.save"
STATE="$OC_DATA_DIR/transparent.state"
DNS_CONFLICT_STATE="$OC_DATA_DIR/dns_owner_conflict"

IPT="${OC_IPT:-/usr/sbin/iptables}"
IP="${OC_IP:-/sbin/ip}"
IPTSAVE="${OC_IPTSAVE:-/usr/sbin/iptables-save}"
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

# 53 只允许一个 owner。NetLoom 不劫持 DNS；这里识别 AdGuard 直连
# REDIRECT、NetFence 与 ShellCrash 的 DNS 链。自己的 OPENCLASH_DNS 不算冲突。
dns_foreign_rules(){
  "$IPT" -t nat -S 2>/dev/null | awk -v self="$DNS_CHAIN" '
    { split($0,f," "); chain=f[2] }
    f[1]=="-A" && chain=="PREROUTING" { pre[++n]=$0 }
    f[1]=="-A" && chain!="PREROUTING" && chain!=self && /--dport 53/ && /-j REDIRECT/ { bad[chain]=1 }
    END {
      for(i=1;i<=n;i++) {
        line=pre[i]; if(line ~ /-j RETURN/) continue
        if(line ~ /--dport 53/ && line ~ /-j REDIRECT/) { print line; continue }
        split(line,f," ")
        for(j=1;j<=length(f);j++) if(f[j]=="-j" && bad[f[j+1]]) { print line; break }
      }
    }'
}

# [v1.0.34.9 方案A] 判断某端口当前是否被本机进程监听(TCP 或 UDP)。
# 用途: AdGuardHome 改为直接 bind 53(独占 53)后, 它的 53 接管【不再体现为
# iptables 规则】(自己 redirect 自己会成环, 所以不���任何 53 REDIRECT)。
# 此时仅靠 dns_foreign_rules() 扫描规则集是看不见 AdGuard 的 —— 必须看
# 「谁在监听 53」才能把 53 的归属判对。
# 只读: 不下发/撤销任何规则。
# [v1.0.34.10] 判断某端口当前是否被本机进程监听(TCP 或 UDP)。
#
# 真机实测: iKuai 固件用户态是精简 busybox，【没有可用的 netstat / ss】
#   (adguard 的 `ss -tln` 与 netfence 的 `netstat -lnt/-lnu` 两个独立探测
#    在真机上同时返回空)。所以 53 归属的权威判据必须是内核导出的
#   /proc/net/{tcp,tcp6,udp,udp6} —— 它不依赖任何外部命令。
#
# 误判风险: /proc/net 里 TIME_WAIT 残留、已建立的 UDP 会话都带 53 端口，
#   但它们【不是监听】。若当成监听，OpenClash 会误以为 AdGuardHome 占着 53
#   而让位 -> 客户端 53 无人接管 -> DNS 全黑洞。故:
#   - TCP 只认 st=0A(LISTEN)
#   - UDP 无 LISTEN 态，以「对端地址为 0」的未连接项为准
#   - 本插件自己(mihomo)的 DNS 监听端口不算「别人占着」
#
# 只读: 不下发/撤销任何规则。命中来源记在 DNS_LISTEN_METHOD 里便于自证。
DNS_LISTEN_METHOD=""
dns_port_listening(){
	local p="$1" own="" hex f
	case "$p" in ''|*[!0-9]*) return 1;; esac
	[ "$p" -ge 1 ] && [ "$p" -le 65535 ] || return 1
	DNS_LISTEN_METHOD=""
	# 自己(mihomo)监听的端口不算被他人占用 —— 否则本插件会误判「53 被占」
	# 而让位，但那个占用者就是它自己，等于既不接管也不服务 -> DNS 黑洞。
	own=$(cfg_dns_port 2>/dev/null)
	[ -n "$own" ] && [ "$own" = "$p" ] && return 1
	hex=$(printf '%04X' "$p")
	for f in "${OC_PROC_NET_TCP:-/proc/net/tcp}" "${OC_PROC_NET_TCP6:-/proc/net/tcp6}"; do
		[ -r "$f" ] || continue
		if awk -v hx="$hex" '
			NR>1 { split($2,la,":"); split($3,ra,":")
			       if (toupper(la[2])==hx && ra[1]~/^0+$/ && $4=="0A") { found=1; exit } }
			END { exit found?0:1 }' "$f" 2>/dev/null; then
			DNS_LISTEN_METHOD="proc-net-tcp"; return 0
		fi
	done
	for f in "${OC_PROC_NET_UDP:-/proc/net/udp}" "${OC_PROC_NET_UDP6:-/proc/net/udp6}"; do
		[ -r "$f" ] || continue
		if awk -v hx="$hex" '
			NR>1 { split($2,la,":"); split($3,ra,":")
			       if (toupper(la[2])==hx && ra[1]~/^0+$/) { found=1; exit } }
			END { exit found?0:1 }' "$f" 2>/dev/null; then
			DNS_LISTEN_METHOD="proc-net-udp"; return 0
		fi
	done
	# 兜底: 少数固件带 netstat(有则用, 没有也不影响上面的主路径)
	if command -v netstat >/dev/null 2>&1; then
		netstat -lnt 2>/dev/null | awk '{print $4}' | grep -Eq "[:.]$p$" && { DNS_LISTEN_METHOD="netstat-tcp"; return 0; }
		netstat -lnu 2>/dev/null | awk '{print $4}' | grep -Eq "[:.]$p$" && { DNS_LISTEN_METHOD="netstat-udp"; return 0; }
	fi
	return 1
}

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
    d && /enable[[:space:]]*:/ { if ($0 ~ /true|yes|1/) e=1; else e=0 } \
    d && /listen/ && e {gsub(/[^0-9]/,"",$NF); print ($NF==""?0:$NF); exit}' "$CFG" | head -1
}
# [v1.0.34.19] 读 config.yaml 顶层 bind-address(mihomo 监听地址)。
cfg_bind_ip(){
  [ -f "$CFG" ] || return 0
  awk -v k="bind-address" '
    $0 ~ "^[[:space:]]*"k"[[:space:]]*:" {
      v=$0; sub(/^[^:]*:[[:space:]]*/,"",v); sub(/[[:space:]]*#.*/,"",v);
      gsub(/^[[:space:]"'\''\r]+|[[:space:]"'\''\r]+$/,"",v); print v; exit
    }' "$CFG" | head -1
}
# [v1.0.34.19] 只在 mihomo 绑定了具体非回环 IPv4(1.0.34.18 起 bind-address=lan1
# 真实内网 IP)时返回该 IP; 通配(*/0.0.0.0/::/空)或回退 loopback 返回空, 沿用
# REDIRECT(自动改写目的为入接口主地址/127.0.0.1, 这些地址上有监听)。
#
# 根因(1.0.34.18 真机 192.168.9.1 复现): mihomo 只监听 lan1 IP 后, nat PREROUTING
# 的 REDIRECT 仍按「入接口主地址」改写目的(桥成员口/wan 口无匹配地址时回退
# 127.0.0.1), 都不会落到 lan1 IP:<port> → LAN 的 DNS(53) 与 TCP 透明代理全断,
# 百度都打不开。必须显式 DNAT --to-destination <bind>:<port>; TPROXY 同理用
# --on-ip <bind> 让 socket 查找命中只绑 lan1 IP 的监听。
cfg_dnat_bind(){
  local ip
  ip=$(cfg_bind_ip)
  case "$ip" in
    ''|'*'|'0.0.0.0'|'::'|'[::]'|'127.0.0.1'|'localhost') return 0 ;;
  esac
  printf '%s' "$ip"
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


# [coexist] 单一 NAT 归属：NetLoom 抓包开启时其设备由 OpenClash 转到 NetLoom 透明端口
netloom_data_dir(){ printf '%s' "$(dirname "$OC_DATA_DIR")/runhooks"; }
netloom_active(){
  local d; d=$(netloom_data_dir)
  [ -f "$d/capture_on" ] && [ -f "$d/devices.json" ] || return 1
}
netloom_port(){
  local d p; d=$(netloom_data_dir)
  p=$(grep '^TRANSPARENT_PORT=' "$d/ports.conf" 2>/dev/null | head -1 | cut -d= -f2)
  case "$p" in ''|*[!0-9]*) p=18062;; esac
  printf '%s' "$p"
}
netloom_bypass_macs(){
  netloom_active || return 0
  jq -r '.[] | (.ip // ""), (.mac // "")' "$(netloom_data_dir)/devices.json" 2>/dev/null | \
    grep -E '^([0-9]{1,3}\.){3}[0-9]{1,3}$|^[0-9a-fA-F:]{17}$' | sort -u || true
}
netloom_selector(){
  case "$1" in
    *:*) printf 'ether saddr %s' "$1" ;;
    *)   printf 'ip saddr %s' "$1" ;;
  esac
}

# ---- 生成待校验规则集（iptables-restore --test 用，不落规则）----
gen_rules(){
  local redir="$1" tproxy="$2" dns="$3" d s p
  local bind; bind=$(cfg_dnat_bind)
  {
    printf '*nat\n:PREROUTING ACCEPT [0:0]\n:%s - [0:0]\n:%s - [0:0]\n' "$TCP_CHAIN" "$DNS_CHAIN"
    # [v1.0.25] 按私网源分三条跳链; 公网源不跳链, 走正常转发路径
    for s in $LAN_SRC; do printf -- '-A PREROUTING -p tcp -s %s -j %s\n' "$s" "$TCP_CHAIN"; done
    for s in $LAN_SRC; do
      printf -- '-A PREROUTING -p udp --dport 53 -s %s -j %s\n' "$s" "$DNS_CHAIN"
      printf -- '-A PREROUTING -p tcp --dport 53 -s %s -j %s\n' "$s" "$DNS_CHAIN"
    done
    if [ "$dns" != "0" ]; then
      if [ -n "$bind" ]; then
        printf -- '-A %s -p udp --dport 53 -j DNAT --to-destination %s:%s\n' "$DNS_CHAIN" "$bind" "$dns"
        printf -- '-A %s -p tcp --dport 53 -j DNAT --to-destination %s:%s\n' "$DNS_CHAIN" "$bind" "$dns"
      else
        printf -- '-A %s -p udp --dport 53 -j REDIRECT --to-ports %s\n' "$DNS_CHAIN" "$dns"
        printf -- '-A %s -p tcp --dport 53 -j REDIRECT --to-ports %s\n' "$DNS_CHAIN" "$dns"
      fi
    fi
    for nl_mac in $(netloom_bypass_macs); do
      local sel
        case "$nl_mac" in
          *:*) sel="-m mac --mac-source $nl_mac" ;;
          *)   sel="-s $nl_mac" ;;
        esac
        printf -- '-A %s %s -p tcp -m multiport --dports 80,443 -j REDIRECT --to-ports %s\n' "$TCP_CHAIN" "$sel" "$(netloom_port)"
    done
    guard_lines "$TCP_CHAIN"
    for d in $BYPASS; do printf -- '-A %s -d %s -j RETURN\n' "$TCP_CHAIN" "$d"; done
    if [ "$redir" != "0" ]; then
      if [ -n "$bind" ]; then
        printf -- '-A %s -p tcp -j DNAT --to-destination %s:%s\n' "$TCP_CHAIN" "$bind" "$redir"
      else
        printf -- '-A %s -p tcp -j REDIRECT --to-ports %s\n' "$TCP_CHAIN" "$redir"
      fi
    fi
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
    for nl_mac in $(netloom_bypass_macs); do
      local sel
        case "$nl_mac" in
          *:*) sel="-m mac --mac-source $nl_mac" ;;
          *)   sel="-s $nl_mac" ;;
        esac
        printf -- '-A %s %s -j RETURN\n' "$UDP_CHAIN" "$sel"
    done
    guard_lines "$UDP_CHAIN"
    for d in $BYPASS; do printf -- '-A %s -d %s -j RETURN\n' "$UDP_CHAIN" "$d"; done
    if [ "$tproxy" != "0" ]; then
      local onip="0.0.0.0"; [ -n "$bind" ] && onip="$bind"
      printf -- '-A %s -p udp -j TPROXY --on-port %s --on-ip %s --tproxy-mark %s\n' "$UDP_CHAIN" "$tproxy" "$onip" "$MARK"
    fi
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

# apply 的慢点不是某条规则，而是每条规则都重新 fork/exec iptables 并重复
# 解析扩展、抢内核锁。真机一次 apply 可达百余次调用，20s 内还要再跑 status。
# 实际下发改为 iptables-save 一次快照 + iptables-restore --noflush 一次事务：
# 只删/清 OpenClash 自己的链和跳链，NetLoom、AdGuard、NetFence 及固件规则原样保留。
saved_chain_exists(){
  local table="$1" chain="$2"
  awk -v t="*$table" -v c=":$chain" '
    $0==t { on=1; next } /^\*/ { on=0 }
    on && $1==c { found=1; exit }
    END { exit(found ? 0 : 1) }
  ' "$LIVE_SAVE"
}

saved_delete_jumps(){
  local table="$1" parent="$2" target_re="$3"
  awk -v t="*$table" -v p="$parent" -v re="$target_re" '
    $0==t { on=1; next } /^\*/ { on=0 }
    on && $1=="-A" && $2==p {
      for (i=3; i<NF; i++) if ($i=="-j" && $(i+1) ~ re) {
        $1="-D"; print; next
      }
    }
  ' "$LIVE_SAVE"
}

gen_live_rules(){
  local redir="$1" tproxy="$2" dns="$3"
  local tcp_live=0 udp_live=0 dns_live=0
  local bind; bind=$(cfg_dnat_bind)
  saved_chain_exists nat "$TCP_CHAIN" && tcp_live=1
  saved_chain_exists mangle "$UDP_CHAIN" && udp_live=1
  saved_chain_exists nat "$DNS_CHAIN" && dns_live=1
  [ "$redir" != "0" ] && tcp_live=1
  [ "$tproxy" != "0" ] && udp_live=1
  [ "$dns" != "0" ] && dns_live=1
  {
    printf '*nat\n'
    saved_delete_jumps nat PREROUTING '^('"$TCP_CHAIN"'|'"$DNS_CHAIN"')$'
    if [ "$tcp_live" = 1 ]; then
      printf -- ':%s - [0:0]\n-F %s\n' "$TCP_CHAIN" "$TCP_CHAIN"
      if [ "$redir" != "0" ]; then
        for nl_mac in $(netloom_bypass_macs); do
          local sel
        case "$nl_mac" in
          *:*) sel="-m mac --mac-source $nl_mac" ;;
          *)   sel="-s $nl_mac" ;;
        esac
        printf -- '-A %s %s -p tcp -m multiport --dports 80,443 -j REDIRECT --to-ports %s\n' "$TCP_CHAIN" "$sel" "$(netloom_port)"
        done
        guard_lines "$TCP_CHAIN"
        for d in $BYPASS; do printf -- '-A %s -d %s -j RETURN\n' "$TCP_CHAIN" "$d"; done
        if [ -n "$bind" ]; then
          printf -- '-A %s -p tcp -j DNAT --to-destination %s:%s\n' "$TCP_CHAIN" "$bind" "$redir"
        else
          printf -- '-A %s -p tcp -j REDIRECT --to-ports %s\n' "$TCP_CHAIN" "$redir"
        fi
        for s in $LAN_SRC; do printf -- '-I PREROUTING 1 -p tcp -s %s -j %s\n' "$s" "$TCP_CHAIN"; done
      fi
    fi
    if [ "$dns_live" = 1 ]; then
      printf -- ':%s - [0:0]\n-F %s\n' "$DNS_CHAIN" "$DNS_CHAIN"
      if [ "$dns" != "0" ]; then
        if [ -n "$bind" ]; then
          printf -- '-A %s -p udp -m udp --dport 53 -j DNAT --to-destination %s:%s\n' "$DNS_CHAIN" "$bind" "$dns"
          printf -- '-A %s -p tcp -m tcp --dport 53 -j DNAT --to-destination %s:%s\n' "$DNS_CHAIN" "$bind" "$dns"
        else
          printf -- '-A %s -p udp -m udp --dport 53 -j REDIRECT --to-ports %s\n' "$DNS_CHAIN" "$dns"
          printf -- '-A %s -p tcp -m tcp --dport 53 -j REDIRECT --to-ports %s\n' "$DNS_CHAIN" "$dns"
        fi
        for s in $LAN_SRC; do
          printf -- '-I PREROUTING 1 -p udp -m udp --dport 53 -s %s -j %s\n' "$s" "$DNS_CHAIN"
          printf -- '-I PREROUTING 1 -p tcp -m tcp --dport 53 -s %s -j %s\n' "$s" "$DNS_CHAIN"
        done
      fi
    fi
    printf 'COMMIT\n*mangle\n'
    saved_delete_jumps mangle PREROUTING '^'"$UDP_CHAIN"'$'
    if [ "$udp_live" = 1 ]; then
      printf -- ':%s - [0:0]\n-F %s\n' "$UDP_CHAIN" "$UDP_CHAIN"
      if [ "$tproxy" != "0" ]; then
        printf -- '-A %s -m socket --transparent -j RETURN\n' "$UDP_CHAIN"
        printf -- '-A %s -m socket --nowildcard -j RETURN\n' "$UDP_CHAIN"
        for nl_mac in $(netloom_bypass_macs); do
          local sel
        case "$nl_mac" in
          *:*) sel="-m mac --mac-source $nl_mac" ;;
          *)   sel="-s $nl_mac" ;;
        esac
        printf -- '-A %s %s -j RETURN\n' "$UDP_CHAIN" "$sel"
        done
        guard_lines "$UDP_CHAIN"
        for d in $BYPASS; do printf -- '-A %s -d %s -j RETURN\n' "$UDP_CHAIN" "$d"; done
        local onip="0.0.0.0"; [ -n "$bind" ] && onip="$bind"
        printf -- '-A %s -p udp -j TPROXY --on-port %s --on-ip %s --tproxy-mark %s\n' "$UDP_CHAIN" "$tproxy" "$onip" "$MARK"
        for s in $LAN_SRC; do printf -- '-I PREROUTING 1 -s %s -j %s\n' "$s" "$UDP_CHAIN"; done
      fi
    fi
    printf 'COMMIT\n'
    # admin 已明确不再重建 WAN DROP；apply 只批量清理历史 guard。
    if saved_chain_exists filter "$GUARD_CHAIN"; then
      printf '*filter\n'
      saved_delete_jumps filter INPUT '^'"$GUARD_CHAIN"'$'
      printf -- '-F %s\n-X %s\nCOMMIT\n' "$GUARD_CHAIN" "$GUARD_CHAIN"
    fi
  } >"$LIVE_RULES" 2>/dev/null
}

restore_live_rules(){
  if ! "$IPTSAVE" >"$LIVE_SAVE" 2>>"$LOG"; then
    rm -f "$LIVE_SAVE"
    fail_json "读取现有 iptables 规则失败"
    return 1
  fi
  gen_live_rules "$@"
  if ! "$IPTRESTORE" --noflush --test "$LIVE_RULES" >>"$LOG" 2>&1; then
    rm -f "$LIVE_SAVE"
    fail_json "批量规则集校验未通过，详见 transparent.log"
    return 1
  fi
  if ! "$IPTRESTORE" --noflush "$LIVE_RULES" >>"$LOG" 2>&1; then
    rm -f "$LIVE_SAVE"
    fail_json "批量规则下发失败，详见 transparent.log"
    return 1
  fi
  rm -f "$LIVE_SAVE"
  return 0
}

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
  # [no-wan-guard] admin 2026-12-10: 「不要通过这些规则去操作, 只绑定 lan1 网卡 IP 即可,
  # 公网由 admin 自行 NAT/端口转发」。撤掉 OPENCLASH_WAN_GUARD 的 WAN 入站 DROP 规则:
  # 此处只清理历史旧链/旧跳链, 不再重建任何 DROP。代理端口能否走公网由 admin 自行
  # NAT/端口转发控制(透明代理 REDIRECT 引流本身不受影响, 不在此函数)。
  for i in 1 2 3 4 5 6 7 8; do ipt -t filter -D INPUT -j "$GUARD_CHAIN" || break; done
  ipt -t filter -F "$GUARD_CHAIN" 2>/dev/null
  ipt -t filter -X "$GUARD_CHAIN" 2>/dev/null
  if [ "${OC_WG_SILENT:-0}" != "1" ]; then
    jout "{\"ok\":true,\"action\":\"wan-guard\",\"note\":\"已按 admin 要求撤除 WAN 入站防护规则(仅绑定 lan1 IP, 公网自行 NAT/端口转发)\"}"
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
  rm -f "$STATE" "$DNS_CONFLICT_STATE"
  log "removed"
  return 0
}

# ---- 应用 ----
do_apply(){
  ensure_libdir || { fail_json "无法建立 xtables 扩展目录"; return 1; }
  local redir tproxy dns d s p dns_skip=0
  redir=$(cfg_num redir-port); tproxy=$(cfg_num tproxy-port); dns=$(cfg_dns_port)
  [ -n "$redir" ]   || redir=0
  [ -n "$tproxy" ]  || tproxy=0
  [ -n "$dns" ]     || dns=0
  rm -f "$DNS_CONFLICT_STATE"
  if [ "$dns" != "0" ] && [ -n "$(dns_foreign_rules)" ]; then
    # DNS 冲突不能拖垮整个 LAN 接管：只跳过 DNS 重定向，保留 TCP/UDP 代理。
    dns_skip=1
    log "DNS 53 已由 AdGuard/NetFence/ShellCrash 接管，跳过 OPENCLASH_DNS；LAN TCP 接管继续"
    dns=0
  fi
  # [v1.0.34.9 方案A] 监听态让位: AdGuardHome 改为直接 bind 53(独占 53)后,
  # 它的接管【不再体现为 iptables 规则】—— 独占形态下 AdGuard 不下发任何
  # 53 REDIRECT(自己 redirect 自己会成环), 所以上面的规则扫描看不见它。
  # 只有补上「谁在监听 53」这一维, 才能把 53 的归属判对:
  #   客户端 53 查询直接进 AdGuardHome(源 IP 原样保留),
  #   而不是被本插件插在链首的 OPENCLASH_DNS 抢走 -> mihomo 中转 ->
  #   AdGuardHome 只看到路由器自身 IP。
  # 仅当 53 已被【非 mihomo 自身】的进程监听时才让位; 本插件自己的 DNS
  # 监听端口是 7874(cfg_dns_port), 不会与 53 混淆。
  if [ "$dns" != "0" ] && dns_port_listening 53; then
    dns_skip=1
    log "53 端口已被其他进程监听(AdGuardHome 独占 53)，跳过 OPENCLASH_DNS；LAN TCP 接管继续"
    dns=0
  fi
  if [ "$redir" = "0" ] && [ "$tproxy" = "0" ]; then
    fail_json "config.yaml 未配置 redir-port 或 tproxy-port，请先在配置页开启透明端口"; return 1
  fi
  if [ "$(ext_count)" -lt 3 ]; then
    fail_json "三个 iptables 用户态扩展未齐备，无法下发透明规则"; return 1
  fi
  local started=$SECONDS
  restore_live_rules "$redir" "$tproxy" "$dns" || return 1
  # 策略路由跟随本次配置，重复 apply 不累积重复 rule/route。
  "$IP" rule  del fwmark "$MARK" table "$TABLE" >>"$LOG" 2>&1
  "$IP" route del local 0.0.0.0/0 dev lo table "$TABLE" >>"$LOG" 2>&1
  if [ "$tproxy" != "0" ]; then
    "$IP" rule  add fwmark "$MARK" table "$TABLE" >>"$LOG" 2>&1
    "$IP" route add local 0.0.0.0/0 dev lo table "$TABLE" >>"$LOG" 2>&1
  fi
  [ "$dns_skip" = 1 ] && : > "$DNS_CONFLICT_STATE"
  printf 'redir=%s tproxy=%s dns=%s\n' "$redir" "$tproxy" "$dns" > "$STATE"
  log "applied redir=$redir tproxy=$tproxy dns=$dns mode=restore-noflush elapsed=$((SECONDS-started))s"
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

# [v1.0.34.9 方案A] 53 归属持续对账(边沿触发, 供 watchdog tick 调用)。
#
# 为什么需要: do_apply 的让位判定只在 apply 那一瞬间成立。若 OpenClash 先启动
# (此时 53 还没人监听 -> 接管 53), 之后 AdGuardHome 才起来独占 53, 那么
# OPENCLASH_DNS 仍留在 PREROUTING 链首抢 53 -> 客户端查询又被绕一圈 ->
# AdGuardHome 看到的源 IP 仍是路由器自身。本动作让 watchdog 定期核对
# 「53 归谁」, 发现漂移就重跑一次 apply 把 53 让出去。
#
# 参数 $2: 上次状态 (takeover=上次接管了 53 / standby=上次已让位)。
# 输出 JSON: need_reapply(0/1) + reason。
do_dns53_reconcile(){
  local prev="${1:-unknown}" now="takeover" reason="" listening=0
  if dns_port_listening 53; then now="standby"; listening=1; fi
  if [ "$prev" = "$now" ]; then reason="状态一致"; else reason="状态漂移: $prev -> $now"; fi
  local need=0
  [ "$prev" != "$now" ] && need=1
  jout "{\"ok\":true,\"action\":\"dns53-reconcile\",\"prev\":\"$prev\",\"now\":\"$now\",\"need_reapply\":$need,\"listening\":$listening,\"method\":\"${DNS_LISTEN_METHOD:-none}\",\"reason\":\"$reason\"}"
  return 0
}
do_status(){
  ensure_libdir
  local redir tproxy tundev tunen autoroute active=0 iprule=0 iproute=0 ec libready=0 wg=0 wgn=0 dnsconf=0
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
  # 每个链只读取一次；旧实现按自身 IP 数量重复执行 iptables -S，状态回读
  # 在 apply 尾部又会把多网口设备拖过 20s。
  local guard_tcp=0 guard_udp=0 reply_exclude=0 x
  local tcp_rules udp_rules input_rules guard_rules
  tcp_rules=$("$IPT" -t nat -S "$TCP_CHAIN" 2>/dev/null)
  udp_rules=$("$IPT" -t mangle -S "$UDP_CHAIN" 2>/dev/null)
  for x in $(own_ipv4s); do
    [[ "$tcp_rules" == *"-d $x/32 -j RETURN"* ]] && guard_tcp=$((guard_tcp+1))
    [[ "$udp_rules" == *"-d $x/32 -j RETURN"* ]] && guard_udp=$((guard_udp+1))
  done
  # [v1.0.23] reply 方向排除是否在链上(只读回读, 无需设备侧 console)
  [[ "$udp_rules" == *"-m socket --nowildcard -j RETURN"* ]] && reply_exclude=1
  # [v1.0.26] WAN 防护链是否在位(只读回读)
  input_rules=$("$IPT" -t filter -S INPUT 2>/dev/null)
  guard_rules=$("$IPT" -t filter -S "$GUARD_CHAIN" 2>/dev/null)
  [[ "$input_rules" == *"-j $GUARD_CHAIN"* ]] && wg=1
  wgn=$(printf '%s\n' "$guard_rules" | grep -c -- '-j DROP')
  [ -f "$DNS_CONFLICT_STATE" ] && dnsconf=1
  [ -n "$(dns_foreign_rules)" ] && dnsconf=1
  # [v1.0.34.9 方案A] 监听态也纳入冲突判定: AdGuard 独占 53 时规则集里
  # 看不到它, 但 53 确实已被它占住 —— 状态必须如实反映让位事实。
  dns_port_listening 53 && dnsconf=1
  jout "{\"ok\":true,\"action\":\"status\",\"dns_owner_conflict\":$dnsconf,\"iptables\":\"legacy\",\"ext_deployed\":$ec,\"libdir_ready\":$libready,\"tun_device\":$tundev,\"tun_enable\":$tunen,\"tun_auto_route\":$autoroute,\"redir_port\":$redir,\"tproxy_port\":$tproxy,\"rules_active\":$active,\"ip_rule\":$iprule,\"ip_route\":$iproute,\"port_forward_guard\":$guard_tcp,\"port_forward_guard_udp\":$guard_udp,\"reply_exclude_udp\":$reply_exclude,\"nftables\":\"unsupported\",\"nftables_note\":\"内核无 nf_tables 子系统，补 nft 工具也无效\",\"wan_guard\":$wg,\"wan_guard_drop\":$wgn}"
}

# ---- nftables 原生后端分派（内核支持且用户态可用时优先）----
NFT_BIN="${OC_NFT:-/usr/sbin/nft}"
nft_available(){
  [ "${OC_FW_BACKEND:-auto}" = "iptables" ] && return 1
  [ "${OC_FW_BACKEND:-auto}" = "nftables" ] || [ -x "$NFT_BIN" ] || return 1
  grep -q "^nf_tables " /proc/modules && return 0
  local m
  for m in nf_tables nft_chain_nat nft_nat nft_redir nft_tproxy nft_socket nft_ct nft_compat; do
    insmod "/lib/modules/5.10.194/nft/$m.ko" 2>/dev/null
  done
  grep -q "^nf_tables " /proc/modules
}
if [ "${OC_FW_BACKEND:-auto}" = "nftables" ] || nft_available; then
  exec /bin/bash "$(cd "$(dirname "$0")" && pwd)/transparent_nft.sh" "$@"
fi

ACTION="${1:-status}"
case "$ACTION" in
  status)      do_status ;;
  dns53-reconcile) do_dns53_reconcile "$2" ;;
  validate)    ensure_libdir || { fail_json "无法建立 xtables 扩展目录"; exit 1; }; \
               redir=$(cfg_num redir-port); tproxy=$(cfg_num tproxy-port); \
               [ -n "$redir" ] || redir=0; [ -n "$tproxy" ] || tproxy=0; \
               if [ "$redir" = "0" ] && [ "$tproxy" = "0" ]; then fail_json "config.yaml 未配置 redir-port 或 tproxy-port"; exit 1; fi; \
               gen_rules "$redir" "$tproxy" "$(cfg_dns_port)"; \
               if "$IPTRESTORE" --test "$RULES" >>"$LOG" 2>&1; then jout "{\"ok\":true,\"action\":\"validate\",\"ext_deployed\":$(ext_count),\"redir_port\":$redir,\"tproxy_port\":$tproxy,\"note\":\"规则集解析通过，未落任何规则\"}"; else fail_json "规则集校验未通过，详见 transparent.log"; fi ;;
  apply)       mkdir -p /tmp/iktmp; exec 9>"${OC_NET_LOCK:-/tmp/iktmp/ikuai-net-plugins.lock}"; \
               if flock -x 9; then do_apply && do_status; else fail_json "网络插件规则锁获取失败"; fi ;;
  remove)      mkdir -p /tmp/iktmp; exec 9>"${OC_NET_LOCK:-/tmp/iktmp/ikuai-net-plugins.lock}"; \
               if flock -x 9; then do_remove && do_status; else fail_json "网络插件规则锁获取失败"; fi ;;
  wan-guard)   do_wan_guard ;;
  ensure-tun)  do_ensure_tun ;;
  # [v1.0.32] 设备自身流量代理(B): 独立脚本, 不改本文件的 PREROUTING/LAN 透明链,
  # fail-closed + 自检自动撤除 + 一键回退。动作名去掉 self- 前缀后转发。
  self-*)      exec /bin/bash "$(cd "$(dirname "$0")" && pwd)/self_proxy.sh" "${ACTION#self-}" ;;
  *)           fail_json "未知动作: $ACTION" ;;
esac
