#!/bin/bash
# oc_watchdog.sh v4 · OpenClash 设备本地自回滚看门狗 + Web 可读状态/事件回显
#
# v2(1.0.18) 上线、v3(1.0.19) 补 Web 回显。v3 回显在真机坐实了 setsid 脱离
# 常驻 monitor 没起来(tickTs=0 / cMONITOR=0 / 仅 BOOT)。v4(1.0.20) 把周期 tick
# 改由 Go 引擎自身托管(go/ocwatchdog.go, 框架监督的长驻进程, 每 2s 调 tick),
# 不再依赖脱离会话的 bash 常驻进程与 pidfile 防重; 回滚/边沿/超时/disarm/
# 开机自恢复逻辑一律未动, 只新增 monitor-start 起点事件 + 基线按需刷新。
#
# 回显两路(都是设备现成只读通道):
#   (1) service.sh show() 经 /Action/call show TYPE=data 回读 __json_result__, v3 在其中
#       加 watchdog 结构化对象: tickTs/nowTs/pid/armed/deadline/tun/baseline/各事件计数/
#       last/timeline/timeout/tick。判活口径: nowTs-tickTs<=3*tick 且连续两次采样 tickTs 递增。
#   (2) 事件行镜像到 logs/engine.log, 现成 GET /api/logs?source=engine&lines=N 可读带
#       时间戳的全文时间线(带 [OCWATCHDOG] 前缀区分)。
#
# watchdog.status 是纯 key=value: 数字字段只含数字, 枚举字段只含 [A-Z,], 无空格/引号/
# 反斜杠/换行。service.sh 用 awk 白名单重排成 JSON, 绝不把任意文本塞进 show 响应
# (固件 jq 插值会被裸双引号/反斜杠污染整个 installed 列表, 既有实锤)。
#
# 回滚三动作(不变): config.yaml 回基线(关 tun.enable) + transparent.sh remove(撤引流)
#                 + 重启引擎。do_remove 只删 iptables 不改 config, 单靠它不够。
# disarm(不变): 验证通过、Web 仍可达时把 tun.enable 改回 0。Web 挂了 PATCH 发不出 -> 超时自回滚。
# ④ 开机自恢复(不变): install.sh boot 见 pending 残留即立即回滚, boot 场景不主动 restart。
#
# 注入: OC_DATA_DIR / OC_WD_TIMEOUT(默认120) / OC_WD_TICK(默认2) /
#       OC_WD_REMOVE_CMD / OC_WD_RESTART_CMD / OC_WD_PROBE_CMD(可选)
set -u
SELF="$(cd "$(dirname "$0")" && pwd)/$(basename "$0")"
D="${OC_DATA_DIR:-$(cd "$(dirname "$0")" && pwd)/data}"
mkdir -p "$D/logs" 2>/dev/null
CFG="$D/config.yaml"
BASE="$D/config.yaml.wd-baseline"
PENDING="$D/watchdog.pending"
EVENTS="$D/logs/watchdog-events.log"
ENGINELOG="$D/logs/engine.log"
STATUS="$D/watchdog.status"
# [v1.0.34.9 方案A] 53 归属状态( takeover=本插件接管着 53 / standby=已让位给
# AdGuardHome 等独占方)。用于边沿检测: 只在归属发生漂移时才重跑 apply,
# 避免每 tick 都动 iptables 造成抖动。
DNS53_STATE="$D/dns53_owner.state"
TIMEOUT="${OC_WD_TIMEOUT:-120}"
TICK="${OC_WD_TICK:-2}"
REMOVE_CMD="${OC_WD_REMOVE_CMD:-}"
RESTART_CMD="${OC_WD_RESTART_CMD:-}"
PROBE_CMD="${OC_WD_PROBE_CMD:-}"

cARM=0; cGUARD=0; cREVERT=0; cDISARM=0; cBOOT=0; cMONITOR=0
WD_LAST="NONE"; WD_TIMELINE=""; WD_TICKTS=0

load_status(){
  [ -f "$STATUS" ] || return 0
  while IFS='=' read -r k v; do
    case "$k" in
      cARM|cGUARD|cREVERT|cDISARM|cBOOT|cMONITOR)
        case "$v" in ''|*[!0-9]*) : ;; *) printf -v "$k" '%s' "$v" ;; esac ;;
      last|timeline)
        case "$v" in *[!A-Z,]*) : ;; *) printf -v "$k" '%s' "$v" ;; esac ;;
    esac
  done < "$STATUS"
  [ -n "${last:-}" ] && WD_LAST="$last"
  [ -n "${timeline:-}" ] && WD_TIMELINE="$timeline"
}

write_status(){
  local now armed=0 deadline=0 tun=0 baseline=0 owner="${OC_WD_OWNER_PID:-$$}"
  now="$(date +%s)"
  [ -f "$PENDING" ] && { armed=1; read -r deadline < "$PENDING" 2>/dev/null || deadline=0; }
  case "$deadline" in ''|*[!0-9]*) deadline=0 ;; esac
  tun="$(tun_flag)"; [ -n "$tun" ] || tun=0
  [ -f "$BASE" ] && baseline=1
  {
    printf 'tickTs=%s\nnowTs=%s\npid=%s\narmed=%s\ndeadline=%s\ntun=%s\nbaseline=%s\n' \
      "$WD_TICKTS" "$now" "$owner" "$armed" "$deadline" "$tun" "$baseline"
    printf 'cARM=%s\ncGUARD=%s\ncREVERT=%s\ncDISARM=%s\ncBOOT=%s\ncMONITOR=%s\n' \
      "$cARM" "$cGUARD" "$cREVERT" "$cDISARM" "$cBOOT" "$cMONITOR"
    printf 'last=%s\ntimeline=%s\ntimeout=%s\ntick=%s\n' \
      "$WD_LAST" "$WD_TIMELINE" "$TIMEOUT" "$TICK"
  } > "$STATUS.tmp" 2>/dev/null && mv -f "$STATUS.tmp" "$STATUS" 2>/dev/null
}

log(){
  local tag="$1"; shift
  local msg="$*"
  case "$tag" in ARM|GUARD|REVERT|DISARM|BOOT|MONITOR) ;; *) tag=OTHER ;; esac
  local line; line="$(date '+%F %T') [$tag] $msg"
  printf '%s\n' "$line" >>"$EVENTS" 2>/dev/null
  printf '%s [OCWATCHDOG] [%s] %s\n' "$(date '+%F %T')" "$tag" "$msg" >>"$ENGINELOG" 2>/dev/null
  load_status
  case "$tag" in
    ARM)     cARM=$((cARM+1)) ;;
    GUARD)   cGUARD=$((cGUARD+1)) ;;
    REVERT)  cREVERT=$((cREVERT+1)) ;;
    DISARM)  cDISARM=$((cDISARM+1)) ;;
    BOOT)    cBOOT=$((cBOOT+1)) ;;
    MONITOR) cMONITOR=$((cMONITOR+1)) ;;
  esac
  WD_LAST="$tag"
  WD_TIMELINE="$(printf '%s\n' "${WD_TIMELINE:+$WD_TIMELINE,}$tag" | tr ',' '\n' \
    | grep -E '^[A-Z]+$' | tail -n 8 \
    | awk 'NR>1{printf ","}{printf "%s",$0}')"
  write_status
}

# 只取 tun 顶层块内的 enable。真机 config.yaml 6.5MB/10万行 rules, 不能每 tick
# 全文 awk; 先 grep -m1 判定 tun 块是否存在(命中即停), 再用 awk -A16 只在块内找,
# 遇到下一个顶层键即停。兼容 yaml.v3 的 4 空格缩进与按键名排序。
tun_flag(){
  [ -f "$CFG" ] || { printf '0'; return; }
  local blk v
  blk="$(grep -m1 -A16 '^tun[[:space:]]*:' "$CFG" 2>/dev/null)"
  [ -n "$blk" ] || { printf '0'; return; }
  v="$(printf '%s\n' "$blk" | awk '
    NR==1 { next }
    /^[^[:space:]#]/ { exit }
    /^[[:space:]]+enable[[:space:]]*:/ { if ($0 ~ /true|yes/) print 1; else print 0; exit }
  ' | head -1)"
  [ -n "$v" ] && printf '%s' "$v" || printf '0'
}
# 稳态只在 config.yaml 比基线新时才刷新快照。真机 config.yaml 6.5MB/10万行,
# 每 2s 全量 cp 会持续写 flash; cp 后对齐 mtime, 后续 tick 不再拷贝。
# tun.enable=1 的边沿分支绝不刷新基线(基线必须停在开启 TUN 之前的配置)。
refresh_baseline(){
  [ -f "$CFG" ] || return 0
  if [ ! -f "$BASE" ] || [ "$CFG" -nt "$BASE" ]; then
    cp -f "$CFG" "$BASE" 2>/dev/null || true
    touch -r "$CFG" "$BASE" 2>/dev/null || true
  fi
}
rollback(){
  local restart="${1:-1}"
  [ -f "$BASE" ] && cp -f "$BASE" "$CFG"
  [ -n "$REMOVE_CMD" ] && /bin/bash -c "$REMOVE_CMD" >>"$D/logs/watchdog.log" 2>&1 || true
  if [ "$restart" = "1" ] && [ -n "$RESTART_CMD" ]; then
    /bin/bash -c "$RESTART_CMD" >>"$D/logs/watchdog.log" 2>&1 || true
  fi
  rm -f "$PENDING"
  log REVERT "config.yaml 回基线 + 撤引流(不经 Web)"
}
tick(){
  local f dl now
  load_status          # 每次 tick(含稳态)先读回 status, 否则会用初值覆盖事件计数
  f="$(tun_flag)"; [ -n "$f" ] || f=0
  now="$(date +%s)"
  WD_TICKTS="$now"
  # [v1.0.28] WAN 入站防护掉链自愈: 每 tick 只做只读检查, 缺 INPUT 跳链或链内
  # 无 DROP 才调独立幂等动作重建, 避免每 2s 全量改 iptables 造成抖动。
  local wg_script wg_dir ipt in_ok=0 drop_ok=0
  wg_dir="$(cd "$(dirname "$0")" && pwd)"
  wg_script="$wg_dir/transparent.sh"
  ipt="${OC_IPT:-/usr/sbin/iptables}"
  # [v1.0.34.9 方案A] 53 归属边沿对账:
  # AdGuardHome 独占 53 后, 若本插件仍留着 OPENCLASH_DNS 在链首抢 53,
  # 客户端查询会被绕一圈, AdGuardHome 看到的源 IP 就不是真实客户端。
  # apply 那一瞬间的判定挡不住「后启动」的情况, 这里按 tick 定期核对归属,
  # 只在漂移时重跑 apply(幂等, 不空转)。
  if [ -f "$wg_script" ]; then
    local prev53="unknown" rec53 rec_out
    [ -f "$DNS53_STATE" ] && prev53="$(cat "$DNS53_STATE" 2>/dev/null)"
    case "$prev53" in takeover|standby) : ;; *) prev53="unknown" ;; esac
    rec_out=$(OC_DATA_DIR="$D" OC_INSTALL_DIR="$wg_dir/.." \
      /bin/bash "$wg_script" dns53-reconcile "$prev53" 2>/dev/null)
    case "$rec_out" in
      *'"need_reapply":1'*)
        # 归属漂移: 重新 apply 让 53 归到正确的一方。
        OC_DATA_DIR="$D" OC_INSTALL_DIR="$wg_dir/.." \
          /bin/bash "$wg_script" apply >/dev/null 2>&1 || true
        printf '%s [OCWATCHDOG] DNS 53 归属漂移, 已重新 apply 对账: %s\n' \
          "$(date '+%F %T')" "$rec_out" >> "$ENGINELOG" 2>/dev/null || true
        ;;
    esac
    # 记录本次归属(apply 后的真实结果): 由 transparent.sh 落盘。
    if [ -f "$D/dns_owner_conflict" ]; then
      printf 'standby' > "$DNS53_STATE"
    else
      printf 'takeover' > "$DNS53_STATE"
    fi
  fi
  if [ -f "$wg_script" ]; then
    # [no-wan-guard] 已按 admin 2026-12-10 撤除 WAN guard, 不再自愈重建 DROP 规则。
    # 仅在检测到历史残留旧 INPUT 跳链时清理一次(do_wan_guard 现在只清理不重建),
    # 避免每 tick 空转重建。
    if "$ipt" -t filter -S INPUT 2>/dev/null | grep -q -- '-j OPENCLASH_WAN_GUARD'; then
      OC_DATA_DIR="$D" OC_INSTALL_DIR="$wg_dir/.." \
        /bin/bash "$wg_script" wan-guard >/dev/null 2>&1 || true
      printf '%s [OCWATCHDOG] WAN guard 残留旧链已清理(不再重建)\n' \
        "$(date '+%F %T')" >> "$ENGINELOG" 2>/dev/null || true
    fi
  fi
  if [ "$f" = "0" ]; then
    if [ -f "$PENDING" ]; then
      rm -f "$PENDING"; log DISARM "tun.enable 已回 0(验证通过/Web 仍可达), 取消回滚"
    else
      refresh_baseline
    fi
  else
    if [ ! -f "$PENDING" ]; then
      dl=$((now + TIMEOUT)); printf '%s\n' "$dl" > "$PENDING"
      log ARM "tun.enable 0-1 边沿, 锁定基线(sha=$(sha256sum "$BASE"|cut -c1-12)), deadline=$dl"
    else
      read -r dl < "$PENDING" 2>/dev/null || dl=0
      if [ "$now" -ge "$dl" ]; then
        local probe_ok=1
        [ -n "$PROBE_CMD" ] && { /bin/bash -c "$PROBE_CMD" >/dev/null 2>&1 || probe_ok=0; }
        if [ "$probe_ok" = "1" ] || [ -z "$PROBE_CMD" ]; then
          log GUARD "超时且未 disarm -> 触发本地自回滚"
          rollback 1
        fi
      fi
    fi
  fi
  write_status
}
monitor(){
  load_status; WD_TICKTS="$(date +%s)"
  log MONITOR "启动 timeout=$TIMEOUT tick=$TICK"
  while :; do tick; sleep "$TICK"; done
}
# v1.0.20: 周期 tick 改由 Go 引擎(框架监督的长驻进程)托管, 每 2s 调一次 tick。
# 这里只落一条 MONITOR 事件作为起点, 让 cMONITOR / last / timeline 有明确起点,
# 不再要求一个脱离会话的常驻 bash 进程活着。
monitor-start(){
  load_status
  WD_TICKTS="$(date +%s)"
  log MONITOR "引擎内建周期 tick 接管 timeout=$TIMEOUT tick=$TICK (不再依赖 setsid 常驻)"
}
boot(){
  local recovered=false
  load_status
  if [ -f "$PENDING" ]; then
    log BOOT "检测到未收尾 pending(上次带破坏态重启) -> 立即自回滚"
    rollback 0
    recovered=true
  else
    log BOOT "无 pending, 正常开机"
  fi
  printf '{"ok":true,"action":"boot","recovered":%s}\n' "$recovered"
}
status(){
  load_status; write_status
  printf '{"armed":%s,"deadline":%s,"now":%s,"tun":%s,"tickTs":%s,"last":"%s"}\n' \
    "$([ -f "$PENDING" ] && echo true || echo false)" \
    "$([ -f "$PENDING" ] && cat "$PENDING" || echo 0)" \
    "$(date +%s)" "$(tun_flag)" "$WD_TICKTS" "$WD_LAST"
}
spawn(){
  if command -v setsid >/dev/null 2>&1; then
    setsid /bin/bash "$SELF" monitor </dev/null >/dev/null 2>&1 &
  else
    nohup /bin/bash "$SELF" monitor </dev/null >/dev/null 2>&1 &
  fi
  printf '{"ok":true,"action":"spawn","pid":%s}\n' "$!"
}
case "${1:-status}" in
  arm|disarm) printf '{"ok":true,"action":"%s","note":"v3 自动边沿, 兼容保留"}\n' "$1";;
  tick)     tick;;
  monitor-start) monitor-start;;
  monitor)  monitor;;
  boot)     boot;;
  status)   status;;
  spawn)    spawn;;
  *) printf '{"ok":false,"error":"未知动作: %s"}\n' "$1"; return 1;;
esac
