#!/bin/bash
# [v1.0.34.13] 引擎守护 —— 引擎进程被系统强杀后自动拉起。
#
# 真机现象(2026-12-28, 10.10.10.1 / 10.10.11.1): 引擎进程被内核 OOM killer
# 或外部 kill -9 干掉后, 固件框架不会拉起它(iKuai 只在开机跑 install.sh boot),
# 插件就一直停在「已停止」; 用户看到的就是「启动后就重启」「点启动、过会儿又没了」。
#
# 这里用一个 setsid 脱离会话的守护进程盯住引擎 PID:
#   - 引擎活着            → 继续盯
#   - 引擎没了且非用户停的 → 按退避策略重启
#   - 窗口内失败次数超上限 → 放弃(避免崩溃循环把设备拖垮)
#
# 退出条件: 用户主动 stop(service.sh 写 stopped 标记) / 超过重启上限。
# 守护进程自己的 pid 写在 $D/oc_supervisor.pid; 重复拉起时先确认旧的还在不在。
#
# [v1.0.34.14] 死亡现场取证:
#   - procwatch.log: 每 2 秒一条紧凑进程表快照(轮转保留), 引擎被杀后往前翻就能
#     看到「杀之前那一瞬」都有哪些进程在跑 —— 能抓到转瞬即逝的凶手;
#   - death.log: 发现引擎消失那一刻的完整现场(ps/dmesg/cgroup/OOM 计数/PSI/引擎
#     残留状态);
#   - engine.log: 留一行摘要。
#
# 环境: OC_DATA_DIR(数据目录) / OC_INSTALL_DIR(插件目录)
# 可调: OC_SUP_MAX(窗口内最大重启次数, 默认 5) / OC_SUP_WINDOW(窗口秒数, 默认 600)
#       OC_SUP_BACKOFF(退避基数秒, 默认 5) / OC_SUP_POLL(巡检间隔秒, 默认 2)
# [v1.0.34.16] MAX_RESTART 默认 5 → 8: 引擎偶发被外部因素杀掉时, 不至于被
# 几次偶发就打懵、直接躺平不拉起。

D="${OC_DATA_DIR:-}"
INSTALL_DIR="${OC_INSTALL_DIR:-}"
[ -n "$D" ] || exit 1
[ -n "$INSTALL_DIR" ] || INSTALL_DIR="$(cd "$(dirname "$0")/.." && pwd)"

LOG="$D/logs/engine.log"
DEATHLOG="$D/logs/death.log"
PROCWATCH="$D/logs/procwatch.log"
PIDFILE="$D/openclashd.pid"
SUP_PID="$D/oc_supervisor.pid"
STOP_FLAG="$D/engine.stopped"
MAX_RESTART="${OC_SUP_MAX:-8}"
WINDOW="${OC_SUP_WINDOW:-600}"
BACKOFF_BASE="${OC_SUP_BACKOFF:-5}"
POLL="${OC_SUP_POLL:-2}"

mkdir -p "$D/logs" 2>/dev/null
log(){ printf '%s [OCSUPERVISOR] %s\n' "$(date '+%F %T')" "$*" >>"$LOG" 2>/dev/null; }

# snapshot_procs 每 2 秒记一条紧凑进程表。引擎被杀后往前翻这个文件,
# 就能看到「被杀之前那一瞬」是谁在跑 —— 固件里那种一露面就收手的清理进程
# 也能被逮到。文件超过 512KB 就从头重写, 只保留最近的现场。
snapshot_procs()
{
	local line p comm alive
	line="$(date '+%F %T')"
	alive="dead"
	[ -f "$PIDFILE" ] && kill -0 "$(cat "$PIDFILE" 2>/dev/null)" 2>/dev/null && alive="alive"
	for p in /proc/[0-9]*; do
		[ -r "$p/comm" ] || continue
		comm="$(cat "$p/comm" 2>/dev/null)"
		[ -n "$comm" ] || continue
		line="$line ${p##*/}:$comm"
	done
	printf '%s engine=%s |%s\n' "$line" "$alive" >>"$PROCWATCH" 2>/dev/null
	# 轮转: 超过 512KB 就清空重写(保留最后一部分即可, 用 tail 裁剪)。
	if [ -f "$PROCWATCH" ]; then
		local sz
		sz="$(wc -c < "$PROCWATCH" 2>/dev/null)"
		case "$sz" in ''|*[!0-9]*) ;; *)
			if [ "$sz" -gt 524288 ]; then
				tail -c 262144 "$PROCWATCH" > "$PROCWATCH.tmp" 2>/dev/null && mv "$PROCWATCH.tmp" "$PROCWATCH" 2>/dev/null
			fi
			;;
		esac
	fi
}

# dump_death_context 抓死亡现场。全部命令都允许失败(设备上可能没有 dmesg/ps),
# 抓到什么算什么 —— 有总比没有强。
dump_death_context()
{
	local pid="$1"
	{
		echo "================ 引擎死亡现场 $(date '+%F %T') ================"
		echo "--- 引擎 pid=${pid:-none} ---"
		if [ -n "$pid" ] && [ -d "/proc/$pid" ]; then
			echo "(引擎进程目录仍存在: 可能是僵尸或正在退出)"
			head -20 "/proc/$pid/status" 2>&1
			echo "cmdline: $(tr '\000' ' ' < "/proc/$pid/cmdline" 2>/dev/null)"
		else
			echo "(引擎进程目录已消失: 进程已被彻底回收)"
		fi
		echo "--- uptime ---"; cat /proc/uptime 2>&1
		echo "--- dmesg (tail 60) ---"; dmesg 2>&1 | tail -60
		echo "--- ps ---"; ps w 2>&1 | head -80
		echo "--- vmstat oom ---"; grep -E 'oom|pgmajfault' /proc/vmstat 2>&1 | head -20
		echo "--- pressure ---"; cat /proc/pressure/memory 2>&1
		echo "--- self cgroup ---"; cat /proc/self/cgroup 2>&1
		for f in /sys/fs/cgroup/memory.max /sys/fs/cgroup/memory.current /sys/fs/cgroup/memory.peak \
				 /sys/fs/cgroup/memory.events /sys/fs/cgroup/memory/memory.limit_in_bytes \
				 /sys/fs/cgroup/memory/memory.usage_in_bytes /sys/fs/cgroup/memory/memory.failcnt \
				 /sys/fs/cgroup/memory/memory.oom_control; do
			[ -f "$f" ] && { echo "--- $f ---"; cat "$f" 2>&1; }
		done
		echo "--- 数据目录 ---"; ls -l "$D" 2>&1 | head -30
		echo "================ 现场结束 ================"
	} >>"$DEATHLOG" 2>&1
	log "已抓死亡现场 → logs/death.log (pid=${pid:-none})"
}

# [v1.0.34.16] 会话脱离现状说明 —— v1.0.34.14 时这里报「setsid 不可用」是因为
# 当时的脱离逻辑写在 service.sh 里, 依赖固件带 setsid 工具; iKuai OS V4 固件
# 并不带, 于是那版修复在真机上根本没生效。现已改为**引擎自己**调用
# syscall.Setsid()(见 go/detach_linux.go), 不依赖固件带不带工具 —— 引擎日志里
# 的「会话脱离: setsid 成功 ...」才是权威判据。
# 守护进程自身用不用 setsid 无所谓: 它与引擎不是同一进程组, 引擎被整组回收也
# 波及不到它(真机已验证: 引擎被杀的整段时间里守护一直活着)。
log "守护启动: 引擎会话脱离由引擎自身完成(go/detach_linux.go), 守护不依赖 setsid 工具"

# 独占: 已有守护在跑就直接退出(避免多份守护互相拉起)
if [ -f "$SUP_PID" ]; then
	old="$(cat "$SUP_PID" 2>/dev/null)"
	if [ -n "$old" ] && [ "$old" != "$$" ] && kill -0 "$old" 2>/dev/null; then
		exit 0
	fi
fi
echo "$$" > "$SUP_PID"
trap 'rm -f "$SUP_PID"' EXIT

fails=0
first_fail=0
while :; do
	sleep "$POLL"
	# 用户主动停的 → 守护退出(用户想停就别偷偷拉起)
	if [ -f "$STOP_FLAG" ]; then
		log "检测到用户主动停止标记, 守护退出"
		exit 0
	fi
	pid=""
	[ -f "$PIDFILE" ] && pid="$(cat "$PIDFILE" 2>/dev/null)"
	if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
		# [v1.0.34.13] 同 service.sh: PID 被别的进程占用时不能当成引擎还活着,
		# 否则守护会一直以为引擎在, 永远不去拉起。
		pc="$(tr '\000' ' ' < "/proc/$pid/cmdline" 2>/dev/null)"
		case "$pc" in
		*openclashd*)
			fails=0
			first_fail=0
			snapshot_procs
			continue
			;;
		esac
	fi
	# 引擎不在了: 先抓现场, 再判断还有没有机会重启
	snapshot_procs
	dump_death_context "$pid"
	# [v1.0.34.16] 死因提炼 —— service.sh 里的「收尸子壳」是引擎的父进程,
	# 引擎被打死时 wait 会立刻返回确切退出状态并写进 engine.log 的 [OCREAPER] 行
	# (137=SIGKILL / 143=SIGTERM / 139=SIGSEGV / 134=SIGABRT)。这里把最近一条
	# 读出来打进 engine.log, 一眼就能看出引擎到底是被谁、用什么信号弄死的。
	__last="$(grep -a "OCREAPER" "$LOG" 2>/dev/null | tail -1)"
	if [ -n "$__last" ]; then
		log "引擎死因: $__last"
	else
		log "引擎死因: 无 [OCREAPER] 记录(引擎未经过收尸子壳或日志被截断), 详见 logs/death.log"
	fi
	now="$(date +%s)"
	[ "$first_fail" = "0" ] && first_fail="$now"
	fails=$((fails+1))
	if [ $((now - first_fail)) -gt "$WINDOW" ] || [ "$fails" -gt "$MAX_RESTART" ]; then
		log "超过重启上限(窗口 ${WINDOW}s 内失败 ${fails} 次), 守护退出, 不再自动拉起"
		exit 0
	fi
	wait_s=$((BACKOFF_BASE * fails))
	log "引擎进程不在(PID=${pid:-none}), ${wait_s}s 后重启(第 ${fails}/${MAX_RESTART} 次)"
	sleep "$wait_s"
	# 退避期间可能已被别的路径拉起
	if [ -f "$PIDFILE" ]; then
		p="$(cat "$PIDFILE" 2>/dev/null)"
		if [ -n "$p" ] && kill -0 "$p" 2>/dev/null; then
			continue
		fi
	fi
	/usr/ikuai/function/plugin_openclash start >/dev/null 2>&1 || true
	log "已发起引擎重启"
	# 注意: 这里不重置 fails/first_fail —— 重启上限按「窗口内累计失败次数」算,
	# 否则每次重启尝试都会把计数清零, 上限永远触发不了, 崩溃循环会一直拉起。
done
