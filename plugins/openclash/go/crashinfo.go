package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

// [v1.0.34.13] 崩溃取证 —— 真机「引擎启动后莫名退出」的现场留存。
//
// 2026-12-28 真机复盘(10.10.10.1 / 10.10.11.1): 引擎进程起来几十秒后就没了,
// engine.log 里既没有 "signal terminated"(没有走 SIGTERM 优雅退出), 也没有
// panic / fatal —— 现场一个字节都没有。原因是 service.sh 把引擎的 stdout/stderr
// 一起重定向到了固件的插件日志, 而插件自己的日志页只读 engine.log(仅 logger 输出),
// 于是「崩溃栈 / 被谁杀的 / 当时内存水位」全部落在插件页看不到的地方。
//
// 这里补四样东西, 全部落在 $DATA_DIR/logs/ 下, 由 /api/logs 直接可读:
//  1) panic / runtime fatal 栈 → engine.err.log(debug.SetCrashOutput)
//  2) stderr 兜底重定向 → engine.err.log(runtime 之外的报错也在内)
//  3) 运行标记 engine.run → 上次非正常退出(被强杀)时, 下次启动明确记一笔
//  4) 内存水位 → 每次重操作前后打点; 内核 OOM 场景能看出 MemAvailable 归零

const (
	crashLogName = "engine.err.log"
	runMarkName  = "engine.run"
)

// installCrashCapture 把 panic 栈与 stderr 收进 engine.err.log。
// 注意: 引擎 stderr 从此不再进固件插件日志(改由插件自己的日志页承接)——
// 这是有意的, 固件插件日志既不在插件页里, 也不带时间戳上下文。
func installCrashCapture(dataDir string) {
	logsDir := filepath.Join(dataDir, "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(logsDir, crashLogName), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	// panic / runtime fatal: 运行时默认写 stderr, SetCrashOutput 额外写一份到我们的文件。
	// (Go 1.25 签名: SetCrashOutput(f *os.File, opts debug.CrashOptions) error)
	_ = debug.SetCrashOutput(f, debug.CrashOptions{})
	// stderr 兜底: fd 2 重定向到同一文件, runtime 之外的报错也能看到。
	if err := dupStderr(f); err == nil {
		// 置 nil finalizer: 否则 os.File 被 GC 回收时会 close(fd),
		// 把已经 dup 到 fd 2 的输出一起关掉。
		runtime.SetFinalizer(f, nil)
	}
}

// markRunStart 写运行标记; 若上次标记仍在, 说明上次不是干净退出(被强杀/崩溃)。
func markRunStart(dataDir string, logger interface{ Printf(string, ...any) }) {
	p := filepath.Join(dataDir, "logs", runMarkName)
	if b, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		logger.Printf("上次运行非正常结束(遗留标记: %s) —— 进程被外部强杀(SIGKILL/内核 OOM)或运行时崩溃",
			strings.TrimSpace(string(b)))
	}
	_ = os.WriteFile(p, []byte(fmt.Sprintf("pid=%d start=%s", os.Getpid(), time.Now().Format(time.RFC3339))), 0o644)
}

// markRunClean 干净退出时清掉运行标记。
func markRunClean(dataDir string) {
	_ = os.Remove(filepath.Join(dataDir, "logs", runMarkName))
}

// memWatermark 读 /proc/meminfo 与 /proc/self/status, 输出一行内存水位。
// 内核 OOM killer 是本插件真机「无声消失」的头号嫌疑, 有了这行就能对证。
func memWatermark() string {
	total, avail := readMeminfoKB()
	return fmt.Sprintf("mem total=%dMB avail=%dMB rss=%dMB", total/1024, avail/1024, readSelfRSSKB()/1024)
}

func readMeminfoKB() (total, avail int64) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			total = v
		case "MemAvailable:":
			avail = v
		}
	}
	return
}

func readSelfRSSKB() int64 {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "VmRSS:") {
			continue
		}
		f := strings.Fields(line)
		if len(f) >= 2 {
			if v, err := strconv.ParseInt(f[1], 10, 64); err == nil {
				return v
			}
		}
	}
	return 0
}
