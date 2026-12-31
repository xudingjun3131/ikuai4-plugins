package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

// v1.0.20 · watchdog 周期 tick 由引擎自身托管。
//
// 1.0.18/1.0.19 靠 service.sh 里 `setsid ... monitor &` 拉起脱离会话的常驻进程,
// 1.0.19 新增的 Web 回显把它在真机上坐实为「没起来」: tickTs=0 / cMONITOR=0 /
// last=BOOT / timeline=BOOT / 只有一条 BOOT 日志。两种可能(只读通道证不了):
//
//	(a) 框架/init 回收了 setsid 脱离进程;
//	(b) 升级后 oc_watchdog.pid 残留或 PID 复用, start() 的 kill -0 防重误判
//	    「守护仍在」而跳过 spawn —— 而 1.0.18 的旧 monitor 不写 watchdog.status。
//
// 引擎是被框架监督的长驻进程(/api/health、engine.log 可证), 把 tick 挂进它就不
// 存在脱离进程被回收 / pidfile 假活的问题; 所有回滚/边沿/超时/disarm 逻辑仍在
// oc_watchdog.sh, 不新增 /api 端点、不改控制面键、不暴露口令。
//
// 每次 tick 都是短命子进程, 引擎退出不会留下孤儿守护; install.sh boot 钩子保留,
// 负责开机时未收尾 pending 的立即自恢复。
func (a *App) startWatchdogTicker() {
	script := filepath.Join(a.InstallDir, "script", "oc_watchdog.sh")
	go func() {
		// 升级/开机竞态: 等文件到位再落首帧, 避免脚本尚未落盘时静默放弃守护。
		for {
			if _, err := os.Stat(script); err == nil {
				break
			}
			time.Sleep(2 * time.Second)
		}
		// 首帧落一条 MONITOR 事件, 让 cMONITOR / last / timeline 有明确起点。
		a.runWatchdogScript(script, "monitor-start", 15*time.Second)
		tick := watchdogTickInterval()
		// [v1.0.32] 设备自身流量代理护栏: 规则激活但 mihomo 失联连续 3 tick 就
		// 自动撤除 OUTPUT 规则，避免「openclash 挂了设备自身外联全断」。
		selfFailures := 0
		reconcileTicks := 0
		logTicks := 0
		for {
			time.Sleep(tick)
			a.runWatchdogScript(script, "tick", 30*time.Second)
			a.selfProxyGuard(&selfFailures)
			reconcileTicks++
			if reconcileTicks >= 30 {
				reconcileTicks = 0
				// WAN/节点启动慢或自检暂时失败不能永久停用；每分钟对账一次。
				// LAN 接管仅重试此前自动 apply 失败，人工 remove 不会复活。
				a.retryTrafficTakeover()
				// ensureSelfProxy 内部仅在真实 OUTPUT 跳链缺失时重下发。
				a.ensureSelfProxy()
			}
			logTicks++
			if logTicks >= 10 {
				logTicks = 0
				// [v1.0.34.17] 日志体积封顶 —— core.log 是 mihomo 的 stdout,
				// 真机已涨到 GB 级; 旧版一条 /api/logs 请求(整份 ReadFile +
				// 整份 string 拷贝 + 整份 Split)就能把引擎撑到 5.4GB, 被内核
				// OOM killer 杀掉 → 守护反复拉起 = 用户看到的「启动后就重启」。
				for name, info := range capAllLogs(a.DataDir) {
					a.Log.Printf("日志封顶: %s %s", name, info)
				}
				// 顺手收一下 mihomo 孤儿(引擎被 SIGKILL 时子进程会变孤儿继续跑)。
				a.Core.ReapOrphanCores()
			}
		}
	}()
}

func watchdogTickInterval() time.Duration {
	if v := os.Getenv("OC_WD_TICK"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 60 {
			return time.Duration(n) * time.Second
		}
	}
	return 2 * time.Second
}

func (a *App) runWatchdogScript(script, action string, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/bash", script, action)
	cmd.Env = append(os.Environ(),
		"OC_DATA_DIR="+a.DataDir,
		"OC_WD_OWNER_PID="+strconv.Itoa(os.Getpid()),
		"OC_WD_REMOVE_CMD=/bin/bash "+filepath.Join(a.InstallDir, "script", "transparent.sh")+" remove",
		"OC_WD_RESTART_CMD=/usr/ikuai/function/plugin_openclash restart",
	)
	_ = cmd.Run()
}
