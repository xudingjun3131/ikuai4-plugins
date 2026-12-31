package main

import (
	"fmt"
	"syscall"
)

// [v1.0.34.15] detachSession —— 把引擎从调用方的会话/进程组里摘出来。
//
// 真机(2026-12-28, iKuai OS V4)复盘: 固件**不带 setsid 工具**
// (service.sh 里 `command -v setsid` 恒为空, 守护日志会打
// 「setsid 不可用! 引擎无法独立会话」), 所以 1.0.34.14 那版
// 「用 setsid 给引擎独立会话」的修复在这台设备上根本没生效。
//
// 引擎一直是 service.sh 的后台子进程, 与固件框架调用方同属一个进程组;
// 调用方一收工, 该组可能被整组回收, 引擎于是被裸 SIGKILL —— 既没有
// 「signal terminated」也没有 panic 栈, 现场全丢。
//
// 引擎自己调 setsid()/setpgid() 不依赖固件带不带工具, 比在脚本里找
// setsid 可靠得多:
//   - setsid()  成功 → 新会话 + 新进程组, 彻底脱离调用方;
//   - 失败(EPERM, 本身已是进程组组长)→ 退一步 setpgid(0,0) 建新进程组,
//     同样能躲开 `kill -- -PGID` 这类整组回收。
//
// 返回可读结果, 直接打进引擎日志, 便于真机对证是否真的脱离了。
func detachSession() string {
	before := fmt.Sprintf("pid=%d ppid=%d pgid=%d",
		syscall.Getpid(), syscall.Getppid(), syscall.Getpgrp())
	// syscall.Setsid() 成功时返回新会话首进程(= 自己)的 pid。
	if sid, err := syscall.Setsid(); err == nil {
		return fmt.Sprintf("setsid 成功 (%s -> pgid=%d sid=%d)",
			before, syscall.Getpgrp(), sid)
	}
	if err := syscall.Setpgid(0, 0); err == nil {
		return fmt.Sprintf("setpgid 成功 (%s -> pgid=%d)", before, syscall.Getpgrp())
	}
	return fmt.Sprintf("失败, 仍在原进程组 (%s)", before)
}
