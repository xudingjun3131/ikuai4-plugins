#!/bin/bash
# oc_watchdog.sh v2 · OpenClash 设备本地自回滚看门狗（生产候选 / 仍待真机联调）
#
# 修复的缺口：③ 真开 TUN 会把 tun.enable=true 写进 config.yaml 并改默认路由/引流，
# 可能当场刷挂 Web —— 而 Web 是唯一取证与回滚通道（POST remove / PATCH configs
# 都走它）。Web 一挂，回滚命令就发不出去 = 无法自回滚。
#
# v2 关键修订（相对 v1「经 Web 显式 arm/disarm」）：
#   - 不新增任何 /api 端点、不改 Go 引擎（设备侧 /api/watchdog 404 无影响）；
#   - 常驻监测 config.yaml 的 tun.enable 边沿：稳态(false)持续滚动快照基线，
#     一旦 detect 到 false→true（③ 动作落盘）即锁定基线 + 落【持久化】pending；
#   - 超时未 disarm 就【设备本地】回滚三动作，全程不经 Web；
#   - disarm = 测试把 tun.enable 改回 0（验证通过且 Web 仍可达）—— 复用现有
#     PATCH /api/configs，无需新端点；Web 若真挂了，恰恰 PATCH 不出去 → 超时自回滚；
#   - ④ 开机自恢复：install.sh boot 调 `boot`，见 pending 残留即立即回滚（不等超时），
#     因引擎即将/刚启动会读回磁盘 config.yaml 基线，boot 场景不主动 restart。
#
# 回滚三动作：config.yaml 回基线(关 tun.enable) + transparent.sh remove(撤引流)
#            + 重启引擎(让磁盘基线生效)。do_remove() 只删 iptables 不改 config，
#            单靠它不够（上一轮已证）；三者缺一 TUN 会被重新拉起。
#
# 注入(真机填值 / harness mock)：
#   OC_DATA_DIR                 数据目录(默认脚本旁 data/)，config.yaml 在此
#   OC_WD_TIMEOUT  =120         超时窗口秒（真机联调按测试节奏定，未验项）
#   OC_WD_TICK     =1           监测周期秒
#   OC_WD_REMOVE_CMD            透明引流撤销命令(真机: /bin/bash .../transparent.sh remove)
#   OC_WD_RESTART_CMD           重启引擎命令(真机: /usr/ikuai/function/plugin_openclash restart)
#   OC_WD_PROBE_CMD            可选探活；留空=纯超时语义(默认，最稳、不依赖网络栈)
set -u
SELF="$(cd "$(dirname "$0")" && pwd)/$(basename "$0")"
D="${OC_DATA_DIR:-$(cd "$(dirname "$0")" && pwd)/data}"
mkdir -p "$D/logs" 2>/dev/null
CFG="$D/config.yaml"
BASE="$D/config.yaml.wd-baseline"
PENDING="$D/watchdog.pending"      # 内容=deadline epoch；持久化，跨重启存活
EVENTS="$D/logs/watchdog-events.log"
TIMEOUT="${OC_WD_TIMEOUT:-120}"
TICK="${OC_WD_TICK:-1}"
REMOVE_CMD="${OC_WD_REMOVE_CMD:-}"
RESTART_CMD="${OC_WD_RESTART_CMD:-}"
PROBE_CMD="${OC_WD_PROBE_CMD:-}"
log(){ printf '%s %s\n' "$(date '+%F %T')" "$*" >>"$EVENTS" 2>/dev/null; }

tun_flag(){
  [ -f "$CFG" ] || { printf '0'; return; }
  awk '/^tun[[:space:]]*:/{t=1;next} t&&/^[^[:space:]#]/{t=0} \
       t&&/^[[:space:]]*enable[[:space:]]*:/{if($0~/true|yes/)print 1;else print 0;exit}' "$CFG" | head -1
}
rollback(){
  local restart="${1:-1}"
  [ -f "$BASE" ] && cp -f "$BASE" "$CFG"
  [ -n "$REMOVE_CMD" ] && /bin/bash -c "$REMOVE_CMD" >>"$D/logs/watchdog.log" 2>&1 || true
  if [ "$restart" = "1" ] && [ -n "$RESTART_CMD" ]; then
    /bin/bash -c "$RESTART_CMD" >>"$D/logs/watchdog.log" 2>&1 || true
  fi
  rm -f "$PENDING"
  log "REVERT 完成: config.yaml 回基线 + 撤引流（不经 Web）"
}
# 单次状态转移；供 monitor 循环与 harness 直接调用
tick(){
  local f dl now
  f="$(tun_flag)"; [ -n "$f" ] || f=0
  now="$(date +%s)"
  if [ "$f" = "0" ]; then
    if [ -f "$PENDING" ]; then
      rm -f "$PENDING"; log "DISARM tun.enable 已回 0（验证通过/Web 仍可达），取消回滚"
    else
      [ -f "$CFG" ] && cp -f "$CFG" "$BASE"   # 稳态滚动刷新基线
    fi
  else
    if [ ! -f "$PENDING" ]; then
      dl=$((now + TIMEOUT)); printf '%s\n' "$dl" > "$PENDING"
      log "ARM tun.enable 0→1 边沿，锁定基线(sha=$(sha256sum "$BASE"|cut -c1-12))，deadline=$dl"
    else
      read -r dl < "$PENDING" 2>/dev/null || dl=0
      if [ "$now" -ge "$dl" ]; then
        local probe_ok=1
        [ -n "$PROBE_CMD" ] && { /bin/bash -c "$PROBE_CMD" >/dev/null 2>&1 || probe_ok=0; }
        if [ "$probe_ok" = "1" ] || [ -z "$PROBE_CMD" ]; then
          log "GUARD 超时且未 disarm → 触发本地自回滚"
          rollback 1
        fi
      fi
    fi
  fi
}
monitor(){
  log "MONITOR 启动 timeout=$TIMEOUT tick=$TICK"
  while :; do tick; sleep "$TICK"; done
}
# 开机自恢复入口：install.sh boot 在拉起引擎前后调用
boot(){
  local recovered=false
  if [ -f "$PENDING" ]; then
    log "BOOT 检测到未收尾 pending（上次带破坏态重启）→ 立即自回滚"
    rollback 0     # 不主动 restart：引擎会读回磁盘 config.yaml 基线
    recovered=true
  else
    log "BOOT 无 pending，正常开机"
  fi
  printf '{"ok":true,"action":"boot","recovered":%s}\n' "$recovered"
}
status(){
  if [ -f "$PENDING" ]; then
    local dl; read -r dl < "$PENDING" 2>/dev/null || dl=0
    printf '{"armed":true,"deadline":%s,"now":%s,"tun":%s}\n' "$dl" "$(date +%s)" "$(tun_flag)"
  else
    printf '{"armed":false,"tun":%s}\n' "$(tun_flag)"
  fi
}
spawn(){   # 真机用：脱离 install.sh/Web 会话常驻
  if command -v setsid >/dev/null 2>&1; then
    setsid /bin/bash "$SELF" monitor </dev/null >/dev/null 2>&1 &
  else
    nohup /bin/bash "$SELF" monitor </dev/null >/dev/null 2>&1 &
  fi
  printf '{"ok":true,"action":"spawn","pid":%s}\n' "$!"
}
case "${1:-status}" in
  arm|disarm) printf '{"ok":true,"action":"%s","note":"v2 自动边沿，兼容保留"}\n' "$1";;
  tick)     tick;;
  monitor)  monitor;;
  boot)     boot;;
  status)   status;;
  spawn)    spawn;;
  *) printf '{"ok":false,"error":"未知动作: %s"}\n' "$1"; return 1;;
esac
