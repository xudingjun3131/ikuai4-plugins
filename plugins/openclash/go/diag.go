package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// [v1.0.34.14] 启动自检 —— 引擎每次启动都把「与死亡相关」的关键现场写进
// $DATA_DIR/logs/diag.log, 插件页可直接读 (/api/logs?source=diag)。
//
// 背景: 真机上引擎会毫无征兆地消失(engine.log 无 shutdown、无 panic、无 OOM 记录,
// stderr 也为空), 单靠 engine.log 无法判断是被谁杀的。这份自检把
// cgroup 内存上限 / 内核 OOM 计数 / 内存压力 / 自身资源限制 / 当时的进程表
// 全部落盘, 与守护脚本在「发现死亡那一刻」抓的现场对照, 就能定位真凶。

// diagStartup 写启动自检报告。
func diagStartup(dataDir string, logger interface{ Printf(string, ...any) }) {
	dir := filepath.Join(dataDir, "logs")
	_ = os.MkdirAll(dir, 0o755)
	path := filepath.Join(dir, "diag.log")
	// 自检文件会随每次启动追加, 超过 2MB 就清空重来(只保留最近的现场)。
	if st, err := os.Stat(path); err == nil && st.Size() > 2<<20 {
		_ = os.Remove(path)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		logger.Printf("诊断: 无法打开 diag.log: %v", err)
		return
	}
	defer f.Close()

	w := func(format string, a ...any) {
		fmt.Fprintf(f, format, a...)
		fmt.Fprintf(f, "\n")
	}

	w("=== 启动自检 %s pid=%d go=%s ===", nowRFC3339(), os.Getpid(), runtime.Version())
	w("cgroup: %s", cgroupLine())
	w("cgroup_memory: %s", cgroupMemoryLine())
	w("limits: %s", rlimitLine())
	w("mem: %s", memWatermark())
	w("oom: %s", vmstatOomLine())
	w("pressure: %s", pressureLine())
	w("procs: %s", procTableLine())
	_ = f.Sync()
	logger.Printf("启动自检已写入 logs/diag.log (cgroup=%s oom=%s)", cgroupMemoryLine(), vmstatOomLine())
}

// nowRFC3339 统一时间格式(日志与自检对齐用)。
func nowRFC3339() string {
	return time.Now().Format("2006-01-02T15:04:05Z07:00")
}

// cgroupLine 读 /proc/self/cgroup, 指出引擎所在 cgroup。
func cgroupLine() string {
	b, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return "读取失败: " + err.Error()
	}
	parts := []string{}
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		parts = append(parts, strings.TrimSpace(l))
	}
	return strings.Join(parts, " | ")
}

// cgroupMemoryLine 读 cgroup 内存上限/用量/OOM 次数。
// cgroup v2: /sys/fs/cgroup<path>/memory.max|memory.current|memory.events
// cgroup v1: /sys/fs/cgroup/memory/memory.limit_in_bytes|memory.usage_in_bytes|memory.failcnt
func cgroupMemoryLine() string {
	var sb strings.Builder
	paths := cgroupPaths()
	for _, p := range paths {
		for _, f := range []string{"memory.max", "memory.current", "memory.peak", "memory.events"} {
			v, err := os.ReadFile(filepath.Join(p, f))
			if err == nil {
				sb.WriteString(fmt.Sprintf("%s=%s ", f, strings.ReplaceAll(strings.TrimSpace(string(v)), "\n", ",")))
			}
		}
	}
	for _, f := range []string{"memory.limit_in_bytes", "memory.usage_in_bytes", "memory.max_usage_in_bytes", "memory.failcnt", "memory.oom_control"} {
		v, err := os.ReadFile(filepath.Join("/sys/fs/cgroup/memory", f))
		if err == nil {
			sb.WriteString(fmt.Sprintf("%s=%s ", f, strings.ReplaceAll(strings.TrimSpace(string(v)), "\n", ",")))
		}
	}
	if sb.Len() == 0 {
		return "读不到 cgroup 内存文件"
	}
	return sb.String()
}

// cgroupPaths 由 /proc/self/cgroup 推出 cgroup 目录列表。
func cgroupPaths() []string {
	b, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return nil
	}
	out := []string{}
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		// 形如 "0::/path" 或 "1:name=systemd:/path"
		idx := strings.LastIndex(l, ":")
		if idx < 0 {
			continue
		}
		rel := l[idx+1:]
		if rel == "/" {
			out = append(out, "/sys/fs/cgroup")
			continue
		}
		out = append(out, "/sys/fs/cgroup"+rel)
	}
	return out
}

// rlimitLine 读 /proc/self/limits 的关键项(地址空间/文件数)。
func rlimitLine() string {
	b, err := os.ReadFile("/proc/self/limits")
	if err != nil {
		return "读取失败: " + err.Error()
	}
	want := []string{"Max address space", "Max open files", "Max processes", "Max realtime priority"}
	got := []string{}
	for _, l := range strings.Split(string(b), "\n") {
		for _, w := range want {
			if strings.HasPrefix(l, w) {
				got = append(got, strings.Join(strings.Fields(l), " "))
			}
		}
	}
	return strings.Join(got, " | ")
}

// vmstatOomLine 读内核 OOM 计数 —— 数字变大就是内核 OOM killer 干过活。
func vmstatOomLine() string {
	b, err := os.ReadFile("/proc/vmstat")
	if err != nil {
		return "读取失败: " + err.Error()
	}
	got := []string{}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "oom_kill") || strings.HasPrefix(l, "pgmajfault") ||
			strings.HasPrefix(l, "oom_kill_") || strings.HasPrefix(l, "nr_oom") {
			got = append(got, strings.ReplaceAll(strings.TrimSpace(l), " ", "="))
		}
	}
	if len(got) == 0 {
		return "无 OOM 计数项"
	}
	return strings.Join(got, " ")
}

// pressureLine 读 PSI 内存压力(cgroup v2 才有)。
func pressureLine() string {
	b, err := os.ReadFile("/proc/pressure/memory")
	if err != nil {
		return "无 PSI: " + err.Error()
	}
	return strings.ReplaceAll(strings.TrimSpace(string(b)), "\n", " | ")
}

// procTableLine 列出当前所有进程的 pid + 命令(前 60 个), 便于比对「谁在现场」。
func procTableLine() string {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return "读取失败: " + err.Error()
	}
	parts := []string{}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		pid := e.Name()
		if _, err := strconv.Atoi(pid); err != nil {
			continue
		}
		cmd, _ := os.ReadFile(filepath.Join("/proc", pid, "cmdline"))
		s := strings.TrimSpace(strings.ReplaceAll(string(cmd), "\x00", " "))
		if s == "" {
			s = "[" + pid + "] (内核线程)"
		}
		parts = append(parts, pid+":"+s)
		if len(parts) >= 60 {
			break
		}
	}
	return strings.Join(parts, " || ")
}
