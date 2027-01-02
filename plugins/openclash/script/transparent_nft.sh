#!/bin/bash
# OpenClash v1.0.35 · 透明流量接管（nftables 原生后端）
# 由 script/transparent.sh 在内核具备 nf_tables 与 /usr/sbin/nft 时调用。
# 约定: stdout 只输出一行 JSON；诊断日志写 $LOG。
#
# 内核能力（固件 Build202701011827 起）:
#   /lib/modules/5.10.194/nft/*.ko: nf_tables, nft_chain_nat, nft_nat, nft_redir,
#   nft_tproxy, nft_socket, nft_ct, nft_compat ... + /usr/sbin/nft v1.0.6
# 规则表: table ip openclash（与 iptables-legacy 的 nat/mangle/filter 链并存，
# 不修改固件原生链与 NetLoom/AdGuard/NetFence 规则）。

set -u

OC_DATA_DIR="${OC_DATA_DIR:-${EXT_PLUGIN_CONFIG_DIR:-/tmp}/openclash}"
OC_INSTALL_DIR="${OC_INSTALL_DIR:-$(cd "$(dirname "$0")/.." 2>/dev/null && pwd)}"
CFG="$OC_DATA_DIR/config.yaml"
NFT="${OC_NFT:-/usr/sbin/nft}"
IPT="${OC_IPT:-/usr/sbin/iptables}"
IP="${OC_IP:-/sbin/ip}"
LOG="$OC_DATA_DIR/logs/transparent.log"
RULES="$OC_DATA_DIR/transparent.nft"
STATE="$OC_DATA_DIR/transparent.state"
DNS_CONFLICT_STATE="$OC_DATA_DIR/dns_owner_conflict"
NFT_MOD_DIR="/lib/modules/5.10.194/nft"
NFT_MODS="nf_tables nft_chain_nat nft_compat nft_ct nft_nat nft_redir nft_socket nft_tproxy nft_counter nft_limit nft_log"

TABLE=100
MARK=1
NFT_TABLE="ip openclash"
TCP_CHAIN=oc_tcp
UDP_CHAIN=oc_udp
DNS_CHAIN=oc_dns
GUARD_CHAIN=oc_wan_guard
BYPASS="0.0.0.0/8 10.0.0.0/8 127.0.0.0/8 169.254.0.0/16 172.16.0.0/12 192.168.0.0/16 224.0.0.0/4 240.0.0.0/4"
LAN_SRC="10.0.0.0/8 172.16.0.0/12 192.168.0.0/16"

mkdir -p "$OC_DATA_DIR/logs" 2>/dev/null
log(){ printf '%s %s\n' "$(date '+%F %T')" "$*" >>"$LOG" 2>/dev/null; }
jout(){ printf '%s\n' "$1"; }
fail_json(){ jout "{\"ok\":false,\"action\":\"${ACTION:-unknown}\",\"error\":\"$1\"}"; log "FAIL: $1"; }

load_nft_modules(){
  grep -q "^nf_tables " /proc/modules && return 0
  local m
  for m in $NFT_MODS; do insmod "$NFT_MOD_DIR/$m.ko" 2>/dev/null; done
  grep -q "^nf_tables " /proc/modules
}

nft_run(){ "$NFT" "$@" >>"$LOG" 2>&1; }

own_ipv4s(){ "$IP" addr show 2>/dev/null | awk '$1=="inet" { split($2,a,"/"); print a[1] }' | sort -u; }
wan_devs(){ "$IP" route show 2>/dev/null | grep '^default ' | sed -n 's/.* dev \([^ ]*\).*/\1/p' | sort -u; }
cfg_num(){
  [ -f "$CFG" ] || { printf '0'; return; }
  local v
  v=$(awk -v k="$1" '
    $0 ~ "^[[:space:]]*"k"[[:space:]]*:" { v=$0; sub(/^[^:]*:[[:space:]]*/,"",v); gsub(/[^0-9]/,"",v); print (v==""?0:v); exit }
  ' "$CFG" | head -1)
  case "$v" in ''|*[!0-9]*) v=0;; esac
  printf '%s' "$v"
}
cfg_dns_port(){
  [ -f "$CFG" ] || { printf '0'; return; }
  awk -F: '/^dns[[:space:]]*:/ {d=1; next} d && /^[^[:space:]#]/ {d=0} \
    d && /enable[[:space:]]*:/ { if ($0 ~ /true|yes|1/) e=1; else e=0 } \
    d && /listen/ && e {gsub(/[^0-9]/,"",$NF); print ($NF==""?0:$NF); exit}' "$CFG" | head -1
}
cfg_bind_ip(){
  [ -f "$CFG" ] || return 0
  awk -v k="bind-address" '
    $0 ~ "^[[:space:]]*"k"[[:space:]]*:" {
      v=$0; sub(/^[^:]*:[[:space:]]*/,"",v); sub(/[[:space:]]*#.*/,"",v);
      gsub(/^[[:space:]"'\''\r]+|[[:space:]"'\''\r]+$/,"",v); print v; exit
    }' "$CFG" | head -1
}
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

# 识别外部 53 接管（同时看 iptables-legacy 与 nftables 规则集）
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
  "$NFT" list ruleset 2>/dev/null | awk '
    /^table / { tbl=$2" "$3; next }
    tbl=="ip openclash" { next }
    /dport 53/ && /(dnat|redirect)/ { print tbl": "$0 }
  '
}

# 53 监听态判定（与 legacy 版一致，权威来源 /proc/net）
dns_port_listening(){
  local p="$1" hex f st
  case "$p" in ''|*[!0-9]*) return 1;; esac
  hex=$(printf '%04X' "$p")
  for f in /proc/net/tcp /proc/net/tcp6; do
    [ -r "$f" ] || continue
    awk -v h=":$hex" '$2 ~ h"$" && $4=="0A" { found=1 } END { exit(found?0:1) }' "$f" && return 0
  done
  for f in /proc/net/udp /proc/net/udp6; do
    [ -r "$f" ] || continue
    awk -v h=":$hex" '$2 ~ h"$" && $3=="00000000" { found=1 } END { exit(found?0:1) }' "$f" && return 0
  done
  return 1
}

nft_set(){ printf '%s\n' "$1"; }

# [coexist] 单一 NAT 归属：OpenClash 统一生成引流；NetLoom 抓包开启时，
# 其勾选设备直接 REDIRECT 到 NetLoom 透明端口，其余设备走 OpenClash。
# 停掉任一方时由对应脚本联动重应用，确保永不留下指向死端口的规则。
netloom_data_dir(){ printf '%s' "$(dirname "$OC_DATA_DIR")/runhooks"; }

netloom_active(){
  local d; d=$(netloom_data_dir)
  [ -f "$d/capture_on" ] && [ -f "$d/devices.json" ] || return 1
  return 0
}

netloom_port(){
  local d; d=$(netloom_data_dir)
  local p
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

gen_rules(){
  local redir="$1" tproxy="$2" dns="$3" bind x d s nl_mac
  bind=$(cfg_dnat_bind)
  {
    printf 'table ip openclash {\n'
    printf '  chain nat_prerouting {\n    type nat hook prerouting priority -100; policy accept;\n'
    local nl_port; nl_port=$(netloom_port)
    for nl_mac in $(netloom_bypass_macs); do
      printf '    %s tcp dport { 80, 443 } counter redirect to :%s\n' "$(netloom_selector "$nl_mac")" "$nl_port"
    done
    printf '    ip saddr { %s } ip protocol tcp jump %s\n' "$(echo "$LAN_SRC" | tr ' ' ',')" "$TCP_CHAIN"
    printf '    ip saddr { %s } udp dport 53 jump %s\n' "$(echo "$LAN_SRC" | tr ' ' ',')" "$DNS_CHAIN"
    printf '    ip saddr { %s } tcp dport 53 jump %s\n' "$(echo "$LAN_SRC" | tr ' ' ',')" "$DNS_CHAIN"
    printf '  }\n'
    printf '  chain mangle_prerouting {\n    type filter hook prerouting priority -150; policy accept;\n'
    printf '    ip saddr { %s } jump %s\n' "$(echo "$LAN_SRC" | tr ' ' ',')" "$UDP_CHAIN"
    printf '  }\n'
    printf '  chain %s {\n' "$TCP_CHAIN"
    for x in $(own_ipv4s); do printf '    ip daddr %s/32 return\n' "$x"; done
    for d in $(wan_devs); do printf '    iifname "%s" return\n' "$d"; done
    for d in $BYPASS; do printf '    ip daddr %s return\n' "$d"; done
    for nl_mac in $(netloom_bypass_macs); do
      printf '    %s return\n' "$(netloom_selector "$nl_mac")"
    done
    if [ "$redir" != "0" ]; then
      if [ -n "$bind" ]; then
        printf '    ip protocol tcp dnat to %s:%s\n' "$bind" "$redir"
      else
        printf '    ip protocol tcp redirect to :%s\n' "$redir"
      fi
    fi
    printf '  }\n'
    printf '  chain %s {\n' "$DNS_CHAIN"
    for x in $(own_ipv4s); do printf '    ip daddr %s/32 return\n' "$x"; done
    for d in $(wan_devs); do printf '    iifname "%s" return\n' "$d"; done
    if [ "$dns" != "0" ]; then
      if [ -n "$bind" ]; then
        printf '    udp dport 53 dnat to %s:%s\n' "$bind" "$dns"
        printf '    tcp dport 53 dnat to %s:%s\n' "$bind" "$dns"
      else
        printf '    udp dport 53 redirect to :%s\n' "$dns"
        printf '    tcp dport 53 redirect to :%s\n' "$dns"
      fi
    fi
    printf '  }\n'
    printf '  chain %s {\n' "$UDP_CHAIN"
    printf '    socket transparent 1 return\n'
    printf '    socket wildcard 0 return\n'
    for x in $(own_ipv4s); do printf '    ip daddr %s/32 return\n' "$x"; done
    for d in $(wan_devs); do printf '    iifname "%s" return\n' "$d"; done
    for d in $BYPASS; do printf '    ip daddr %s return\n' "$d"; done
    for nl_mac in $(netloom_bypass_macs); do
      printf '    %s return\n' "$(netloom_selector "$nl_mac")"
    done
    if [ "$tproxy" != "0" ]; then
      local onip="0.0.0.0"; [ -n "$bind" ] && onip="$bind"
      printf '    ip protocol udp tproxy ip to %s:%s mark 0x%x\n' "$onip" "$tproxy" "$MARK"
    fi
    printf '  }\n'
    printf '}\n'
  } > "$RULES" 2>/dev/null
}

do_remove(){
  load_nft_modules || { fail_json "nf_tables 内核模块加载失败"; return 1; }
  nft_run delete table ip openclash
  "$IP" rule  del fwmark "$MARK" table "$TABLE" >>"$LOG" 2>&1
  "$IP" route del local 0.0.0.0/0 dev lo table "$TABLE" >>"$LOG" 2>&1
  rm -f "$STATE" "$DNS_CONFLICT_STATE"
  log "removed (nftables)"
  return 0
}

do_apply(){
  load_nft_modules || { fail_json "nf_tables 内核模块加载失败"; return 1; }
  local redir tproxy dns dns_skip=0 bind
  redir=$(cfg_num redir-port); tproxy=$(cfg_num tproxy-port); dns=$(cfg_dns_port)
  bind=$(cfg_dnat_bind)
  if [ "$dns" != "0" ] && [ -n "$(dns_foreign_rules)" ]; then
    dns_skip=1; log "DNS 53 已由其它插件接管，跳过 OPENCLASH DNS；LAN TCP 接管继续"; dns=0
  fi
  if [ "$dns" != "0" ] && dns_port_listening 53; then
    dns_skip=1; log "53 端口已被其它进程监听，跳过 OPENCLASH DNS"; dns=0
  fi
  if [ "$redir" = "0" ] && [ "$tproxy" = "0" ]; then
    fail_json "config.yaml 未配置 redir-port 或 tproxy-port"; return 1
  fi
  gen_rules "$redir" "$tproxy" "$dns"
  if ! "$NFT" -c -f "$RULES" >>"$LOG" 2>&1; then
    fail_json "nftables 规则集校验未通过，详见 transparent.log"; return 1
  fi
  nft_run delete table ip openclash
  if ! nft_run -f "$RULES"; then
    fail_json "nftables 规则下发失败，详见 transparent.log"; return 1
  fi
  "$IP" rule  del fwmark "$MARK" table "$TABLE" >>"$LOG" 2>&1
  "$IP" route del local 0.0.0.0/0 dev lo table "$TABLE" >>"$LOG" 2>&1
  if [ "$tproxy" != "0" ]; then
    "$IP" rule  add fwmark "$MARK" table "$TABLE" >>"$LOG" 2>&1
    "$IP" route add local 0.0.0.0/0 dev lo table "$TABLE" >>"$LOG" 2>&1
  fi
  [ "$dns_skip" = 1 ] && : > "$DNS_CONFLICT_STATE"
  printf 'redir=%s tproxy=%s dns=%s\n' "$redir" "$tproxy" "$dns" > "$STATE"
  log "applied redir=$redir tproxy=$tproxy dns=$dns backend=nftables bind=${bind:-auto}"
  return 0
}

do_status(){
  load_nft_modules || true
  local redir tproxy tundev tunen autoroute active=0 iprule=0 iproute=0 dnsconf=0 nft_rules=0 nl_bypass=0
  redir=$(cfg_num redir-port); tproxy=$(cfg_num tproxy-port)
  [ -e /dev/net/tun ] && tundev=1 || tundev=0
  tunen=$(cfg_tun_flag enable); autoroute=$(cfg_tun_flag auto-route)
  [ -f "$STATE" ] && active=1
  "$IP" rule show 2>/dev/null | grep -q "fwmark" && iprule=1
  "$IP" route show table "$TABLE" 2>/dev/null | grep -q "local default" && iproute=1
  nft_rules=$("$NFT" list table ip openclash 2>/dev/null | grep -c '^\s*ip \|^\s*udp \|^\s*tcp \|^\s*socket ')
  nl_bypass=$(netloom_bypass_macs | wc -l)
  nl_rules=$(grep -c "ether saddr .* return" "$RULES" 2>/dev/null || true)
  nl_hits=$("$NFT" list table ip openclash 2>/dev/null | grep "redirect to :$(netloom_port)" | head -3 | tr "\n" ";" | tr -d "\"\\\r\t")
  [ -n "$nl_rules" ] || nl_rules=0
  [ -f "$DNS_CONFLICT_STATE" ] && dnsconf=1
  [ -n "$(dns_foreign_rules)" ] && dnsconf=1
  dns_port_listening 53 && dnsconf=1
  jout "{\"ok\":true,\"action\":\"status\",\"dns_owner_conflict\":$dnsconf,\"firewall_backend\":\"nftables\",\"iptables\":\"nft-compat\",\"nftables\":\"supported\",\"nft_rules\":$nft_rules,\"ext_deployed\":3,\"libdir_ready\":1,\"tun_device\":$tundev,\"tun_enable\":${tunen:-0},\"tun_auto_route\":${autoroute:-0},\"redir_port\":$redir,\"tproxy_port\":$tproxy,\"rules_active\":$active,\"ip_rule\":$iprule,\"ip_route\":$iproute,\"port_forward_guard\":$(own_ipv4s|wc -l),\"port_forward_guard_udp\":$(own_ipv4s|wc -l),\"reply_exclude_udp\":1,\"wan_guard\":0,\"wan_guard_drop\":0,\"netloom_bypass_macs\":$nl_bypass,\"netloom_bypass_rules\":$nl_rules,\"netloom_redirect_hits\":\"$nl_hits\",\"netloom_port\":\"$(netloom_port)\"}"
}

do_dns53_reconcile(){
  local prev="${1:-unknown}" now="takeover" reason="" listening=0
  dns_port_listening 53 && { now="standby"; listening=1; }
  [ "$prev" = "$now" ] && reason="状态一致" || reason="状态漂移: $prev -> $now"
  local need=0; [ "$prev" != "$now" ] && need=1
  jout "{\"ok\":true,\"action\":\"dns53-reconcile\",\"prev\":\"$prev\",\"now\":\"$now\",\"need_reapply\":$need,\"listening\":$listening,\"method\":\"proc-net\",\"reason\":\"$reason\"}"
}

do_ensure_tun(){
  if [ -e /dev/net/tun ]; then jout "{\"ok\":true,\"action\":\"ensure-tun\",\"tun_device\":1,\"note\":\"节点已存在\"}"; return 0; fi
  mkdir -p /dev/net 2>/dev/null
  mknod /dev/net/tun c 10 200 2>>"$LOG" || { fail_json "创建 /dev/net/tun 失败"; return 1; }
  chmod 0666 /dev/net/tun 2>>"$LOG"
  jout "{\"ok\":true,\"action\":\"ensure-tun\",\"tun_device\":1,\"note\":\"节点已创建 c 10 200\"}"
}

ACTION="${1:-status}"
case "$ACTION" in
  status) do_status ;;
  dns53-reconcile) do_dns53_reconcile "$2" ;;
  validate) load_nft_modules || { fail_json "nf_tables 不可用"; exit 1; }; \
            gen_rules "$(cfg_num redir-port)" "$(cfg_num tproxy-port)" "$(cfg_dns_port)"; \
            if "$NFT" -c -f "$RULES" >>"$LOG" 2>&1; then jout "{\"ok\":true,\"action\":\"validate\",\"backend\":\"nftables\",\"note\":\"规则集语法与内核校验通过，未落任何规则\"}"; else fail_json "规则集校验未通过，详见 transparent.log"; fi ;;
  apply) mkdir -p /tmp/iktmp; exec 9>"${OC_NET_LOCK:-/tmp/iktmp/ikuai-net-plugins.lock}"; \
         if flock -x 9; then do_apply && do_status; else fail_json "网络插件规则锁获取失败"; fi ;;
  remove) mkdir -p /tmp/iktmp; exec 9>"${OC_NET_LOCK:-/tmp/iktmp/ikuai-net-plugins.lock}"; \
          if flock -x 9; then do_remove && do_status; else fail_json "网络插件规则锁获取失败"; fi ;;
  wan-guard) jout '{"ok":true,"action":"wan-guard","note":"nftables 后端仅绑定 lan1 IP，无需 WAN DROP 规则"}' ;;
  ensure-tun) do_ensure_tun ;;
  self-*) exec /bin/bash "$(cd "$(dirname "$0")" && pwd)/self_proxy.sh" "${ACTION#self-}" ;;
  *) fail_json "未知动作: $ACTION" ;;
esac
