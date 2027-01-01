#!/bin/bash
# OpenClash v1.0.35.1 · 设备自身代理（nftables 原生后端）
# 由 script/self_proxy.sh 在内核支持 nf_tables 时调用，动作: probe/apply/remove/commit/status。
# 规则落在独立表 `table ip openclash_self`，与 `table ip openclash` 透明链解耦，
# 撤除/重建透明规则不会误伤自身代理，反之亦然。

set -u

OC_DATA_DIR="${OC_DATA_DIR:-${EXT_PLUGIN_CONFIG_DIR:-/tmp}/openclash}"
OC_INSTALL_DIR="${OC_INSTALL_DIR:-$(cd "$(dirname "$0")/.." 2>/dev/null && pwd)}"
CFG="$OC_DATA_DIR/config.yaml"
NFT="${OC_NFT:-/usr/sbin/nft}"
IPT="${OC_IPT:-/usr/sbin/iptables}"
LOG="$OC_DATA_DIR/logs/transparent-self.log"
RULES="$OC_DATA_DIR/self-proxy.nft"
STATE="$OC_DATA_DIR/transparent.self.state"
NFT_MOD_DIR="/lib/modules/5.10.194/nft"
NFT_MODS="nf_tables nft_chain_nat nft_nat nft_ct nft_compat"

NFT_TABLE="ip openclash_self"
CHAIN=OPENCLASH_SELF
MARK=2333
FAKEIP_DEFAULT="198.18.0.0/16"
BYPASS="0.0.0.0/8 10.0.0.0/8 127.0.0.0/8 169.254.0.0/16 172.16.0.0/12 192.168.0.0/16 224.0.0.0/4 240.0.0.0/4"

__selfdir="$(cd "$(dirname "$0")" 2>/dev/null && pwd)"
[ -f "$__selfdir/plugin_lan_bind.sh" ] && . "$__selfdir/plugin_lan_bind.sh"
self_bind_ip(){
  local a=""
  if type lan_bind_addr >/dev/null 2>&1; then a=$(lan_bind_addr 2>/dev/null | head -1); fi
  case "$a" in ''|'*') a=127.0.0.1;; esac
  printf '%s' "$a"
}

mkdir -p "$OC_DATA_DIR/logs" 2>/dev/null
log(){ printf '%s %s\n' "$(date '+%F %T')" "$*" >>"$LOG" 2>/dev/null; }
jout(){ printf '%s\n' "$1"; }
fail_json(){ jout "{\"ok\":false,\"action\":\"self-${ACTION}\",\"error\":\"$1\"}"; log "FAIL[$ACTION]: $1"; }
nft_run(){ "$NFT" "$@" >>"$LOG" 2>&1; }

load_nft_modules(){
  grep -q "^nf_tables " /proc/modules && return 0
  local m; for m in $NFT_MODS; do insmod "$NFT_MOD_DIR/$m.ko" 2>/dev/null; done
  grep -q "^nf_tables " /proc/modules
}

cfg_num(){
  [ -f "$CFG" ] || { printf '0'; return; }
  local v
  v=$(awk -v k="$1" '$0 ~ "^[[:space:]]*"k"[[:space:]]*:" { v=$0; sub(/^[^:]*:[[:space:]]*/,"",v); gsub(/[^0-9]/,"",v); print (v==""?0:v); exit }' "$CFG" | head -1)
  case "$v" in ''|*[!0-9]*) v=0;; esac
  printf '%s' "$v"
}
cfg_fakeip(){
  local v
  v=$(awk '/^dns[[:space:]]*:/{d=1;next} d&&/^[^[:space:]#]/{d=0} d&&/fake-ip-range[[:space:]]*:/{v=$0;sub(/^[^:]*:[[:space:]]*/,"",v);gsub(/["\x27,[:space:]]/,"",v);print v;exit}' "$CFG" 2>/dev/null | head -1)
  [ -n "$v" ] || v="$FAKEIP_DEFAULT"
  printf '%s' "$v"
}
cfg_dns_port(){
  [ -f "$CFG" ] || { printf '0'; return; }
  awk -F: '/^dns[[:space:]]*:/ {d=1; next} d && /^[^[:space:]#]/ {d=0} \
    d && /enable[[:space:]]*:/ { if ($0 ~ /true|yes|1/) e=1; else e=0 } \
    d && /listen/ && e {gsub(/[^0-9]/,"",$NF); print ($NF==""?0:$NF); exit}' "$CFG" | head -1
}
cfg_upstream_dns(){
  [ -f "$CFG" ] || return
  awk '
    /^[[:space:]]*(default-nameserver|proxy-server-nameserver|nameserver)[[:space:]]*:/ {inb=1; next}
    inb && /^[[:space:]]*-[[:space:]]*[0-9]/ { v=$0; sub(/^[[:space:]]*-[[:space:]]*/,"",v); gsub(/[[:space:]#"'"'"'].*/,"",v); if (v ~ /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$/) print v; next }
    inb && /^[^[:space:]#]/ {inb=0}
  ' "$CFG" 2>/dev/null | sort -u
}
self_ports(){
  for k in mixed-port socks-port redir-port tproxy-port port; do
    local p; p=$(cfg_num "$k"); [ "$p" != "0" ] && printf '%s\n' "$p"
  done
  local q; q=$(cfg_dns_port); [ "$q" != "0" ] && printf '%s\n' "$q"

}

gen_self_rules(){
  local redir="$1" dns="$2" fakeip="$3" bind="$4" u p d
  {
    printf 'table ip openclash_self {\n'
    printf '  chain output {\n    type nat hook output priority -100; policy accept;\n'
    printf '    ip protocol tcp jump oc_self\n'
    printf '    udp dport 53 jump oc_self\n'
    printf '  }\n'
    printf '  chain oc_self {\n'
    for u in $(cfg_upstream_dns); do
      printf '    ip daddr %s udp dport 53 return\n' "$u"
      printf '    ip daddr %s tcp dport 53 return\n' "$u"
    done
    if [ "$dns" != "0" ]; then
      printf '    udp dport 53 dnat to %s:%s\n' "$bind" "$dns"
      printf '    tcp dport 53 dnat to %s:%s\n' "$bind" "$dns"
    fi
    printf '    oifname "lo" return\n'
    for d in $BYPASS; do printf '    ip daddr %s return\n' "$d"; done
    for p in $(self_ports | sort -un); do printf '    tcp dport %s return\n' "$p"; done
    printf '    ip daddr %s tcp dnat to %s:%s\n' "$fakeip" "$bind" "$redir"
    printf '  }\n}\n'
  } > "$RULES" 2>/dev/null
}

do_self_remove_quiet(){
  nft_run delete table ip openclash_self
  # 顺手清理旧 iptables-legacy 形态残留（不碰 PREROUTING）
  local i
  for i in 1 2 3 4 5 6 7 8; do "$IPT" -t nat -D OUTPUT -p tcp -j "$CHAIN" >>"$LOG" 2>&1 || break; done
  for i in 1 2 3 4 5 6 7 8; do "$IPT" -t nat -D OUTPUT -p udp --dport 53 -j "$CHAIN" >>"$LOG" 2>&1 || break; done
  "$IPT" -t nat -F "$CHAIN" 2>/dev/null
  "$IPT" -t nat -X "$CHAIN" 2>/dev/null
  rm -f "$STATE"
  return 0
}

do_self_probe(){
  local redir dns fakeip n
  redir=$(cfg_num redir-port); dns=$(cfg_dns_port); fakeip=$(cfg_fakeip)
  n=$(cfg_upstream_dns | wc -l | tr -d ' ')
  jout "{\"ok\":true,\"action\":\"self-probe\",\"mode\":\"fakeip-selective\",\"backend\":\"nftables\",\"redir_port\":$redir,\"dns_port\":$dns,\"fakeip_range\":\"$fakeip\",\"upstream_dns_excluded\":$n,\"self_mark\":$MARK,\"note\":\"nftables 原生 OUTPUT 接管，仅 fake-ip 段 TCP 走代理\"}"
}

do_self_apply(){
  load_nft_modules || { fail_json "nf_tables 内核模块加载失败"; return 0; }
  local redir dns fakeip bind
  redir=$(cfg_num redir-port); dns=$(cfg_dns_port); fakeip=$(cfg_fakeip); bind=$(self_bind_ip)
  [ "$redir" != "0" ] || { fail_json "config.yaml 未配置 redir-port，无法接管设备自身流量"; return 0; }
  [ "$dns" != "0" ] || { fail_json "config.yaml 未配置 dns.listen，设备自身 DNS 无法走 fake-ip"; return 0; }
  [ -n "$fakeip" ] || { fail_json "无法解析 fake-ip-range"; return 0; }
  gen_self_rules "$redir" "$dns" "$fakeip" "$bind"
  if ! "$NFT" -c -f "$RULES" >>"$LOG" 2>&1; then fail_json "nftables 自身代理规则集校验未通过"; return 0; fi
  do_self_remove_quiet
  if ! nft_run -f "$RULES"; then fail_json "nftables 自身代理规则下发失败"; do_self_remove_quiet; return 0; fi
  printf 'mode=fakeip-selective redir=%s dns=%s fakeip=%s bind=%s backend=nftables pending=1\n' "$redir" "$dns" "$fakeip" "$bind" > "$STATE"
  log "applied(pending) backend=nftables redir=$redir dns=$dns fakeip=$fakeip bind=$bind"
  jout "{\"ok\":true,\"action\":\"self-apply\",\"pending\":true,\"mode\":\"fakeip-selective\",\"backend\":\"nftables\",\"redir_port\":$redir,\"dns_port\":$dns,\"fakeip_range\":\"$fakeip\",\"bind_addr\":\"$bind\",\"self_mark\":$MARK,\"note\":\"nftables 原生 OUTPUT 接管，仅 fake-ip 段 TCP 走代理；等待引擎自检\"}"
}

self_commit(){
  [ -f "$STATE" ] || { fail_json "无待确认的 self-proxy state"; return 0; }
  sed -i 's/ pending=1//' "$STATE" 2>/dev/null || true
  log "committed(nftables)"
  jout "{\"ok\":true,\"action\":\"self-commit\",\"active\":true}"
}

do_self_status(){
  load_nft_modules || true
  local active=0 pending=0 mode=none jumps=0 rules=0
  if [ -f "$STATE" ]; then
    active=1
    grep -q 'pending=1' "$STATE" && pending=1
    mode=$(awk -F'[= ]' '/^mode=/{print $2;exit}' "$STATE" 2>/dev/null)
    [ -n "$mode" ] || mode=none
  fi
  rules=$("$NFT" list table ip openclash_self 2>/dev/null | grep -c '^\s*\(ip \|udp \|tcp \|oifname \)')
  jumps=$("$NFT" list table ip openclash_self 2>/dev/null | grep -c 'jump oc_self')
  [ "$jumps" -lt 2 ] && active=0
  jout "{\"ok\":true,\"action\":\"self-status\",\"active\":$active,\"pending\":$pending,\"mode\":$mode,\"backend\":\"nftables\",\"output_jumps\":$jumps,\"chain_rules\":$rules}"
}

do_self_remove(){
  do_self_remove_quiet
  log "removed(nftables)"
  jout "{\"ok\":true,\"action\":\"self-remove\",\"active\":false,\"note\":\"nftables 自身代理 OUTPUT 规则已撤除并恢复直连；PREROUTING 透明链未改动\"}"
}

ACTION="${1:-status}"
case "$ACTION" in
  probe)  do_self_probe ;;
  apply)  do_self_apply ;;
  remove) do_self_remove ;;
  commit) self_commit ;;
  status) do_self_status ;;
  *)      fail_json "未知 self 动作: $ACTION" ;;
esac
