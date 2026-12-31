package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// ---------------------------------------------------------------------------
// [v1.0.34.17] 日志尾部安全读取 / 日志体积封顶 / mihomo 孤儿清理
//
// 根因(真机 logs/death.log 抓到的 dmesg 原文):
//
//	oom-kill:constraint=CONSTRAINT_NONE,...,global_oom,task=openclashd,pid=12487
//	Out of memory: Killed process 12487 (openclashd) total-vm:7477084kB,
//	              anon-rss:5695096kB, file-rss:0kB, shmem-rss:0kB, UID:0
//
// 引擎 RSS 涨到 5.4GB 被内核 OOM killer 用 SIGKILL 杀掉(退出码 137), 守护随即
// 把它拉起 —— 用户看到的现象就是「启动后就重启」「启动后过一会儿自己没了」。
//
// 5.4GB 是怎么来的? 旧版 hLogs / logTailLocked 都是同一套四连:
//	1) os.ReadFile(整个 core.log)   ← 整个文件进内存
//	2) string(b)                     ← 再复制一整份
//	3) strings.Split(整份文本, "\n")  ← 再切成一堆子串
//	4) strings.Join(尾部 n 行)        ← 再拼一整份
//
// core.log 是 mihomo 的 stdout/stderr(真机 config 里 log-level: info, 连接与
// 规则一多就刷得很快), 已经涨到 GB 级。一条 /api/logs 请求就能瞬时吃掉 3~4 倍
// 文件大小的内存: 2.5GB 的文件 × 2 份拷贝 ≈ 5GB, 与 5.4GB 的 anon-rss 对得上;
// 实测该请求耗时 24 秒后 502, 随后引擎又被 OOM 杀掉。
//
// 这一版:
//   - 只从文件尾往前按块读(单次最多 4MB), 凑够 n 行就停 → 内存恒定在 MB 级;
//   - 给所有日志加体积封顶, 超限就地截断只保留尾部 → 日志不会再涨到 GB;
//   - 启动时清掉上一次被 SIGKILL 遗留的 mihomo 孤儿(引擎每被打死一次就漏一个,
//     实测一次事故能攒到 12 个并存, 每个约 60MB RSS)。
// ---------------------------------------------------------------------------

const (
	logTailBlockSize = 64 << 10 // 每次往前读 64KB
	logTailMaxRead   = 4 << 20  // 单次最多读 4MB(约几万行日志, 足够排查)
)

// logTailLimits 日志文件封顶上限(字节)。超过就就地截断, 只保留尾部。
var logTailLimits = map[string]int64{
	"core.log":        16 << 20,
	"engine.log":      8 << 20,
	"engine.err.log":  4 << 20,
	"diag.log":        4 << 20,
	"death.log":       4 << 20,
	"procwatch.log":   4 << 20,
	"transparent.log": 4 << 20,
}

var nlByte = []byte{'\n'}

// tailFileLines 从文件尾往前读, 返回最后 n 行文本。
//
// 关键: 只读最多 logTailMaxRead 字节, 内存占用与文件大小无关 —— 这正是旧版
// os.ReadFile(整个文件) + string(b) 副本把引擎撑到 5.4GB 的地方。
// 第二个返回值是文件总字节数(供诊断/告警), 第三个是错误。
func tailFileLines(path string, n int) (string, int64, error) {
	if n <= 0 {
		n = 200
	}
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	size := fi.Size()
	if size == 0 {
		return "", 0, nil
	}
	read := int64(logTailMaxRead)
	if size < read {
		read = size
	}
	var blocks [][]byte
	newlines := 0
	off := size
	for read > 0 {
		chunk := int64(logTailBlockSize)
		if read < chunk {
			chunk = read
		}
		off -= chunk
		b := make([]byte, chunk)
		if _, err := f.ReadAt(b, off); err != nil && err != io.EOF {
			return "", size, err
		}
		blocks = append(blocks, b)
		newlines += bytes.Count(b, nlByte)
		read -= chunk
		if newlines >= n {
			break
		}
	}
	// blocks[0] 是文件尾那一块, 拼回去要倒序
	var buf bytes.Buffer
	for i := len(blocks) - 1; i >= 0; i-- {
		buf.Write(blocks[i])
	}
	data := buf.Bytes()
	if off > 0 {
		// 第一行可能是被切断的半行, 丢掉
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		} else {
			data = nil
		}
	}
	return tailLines(string(data), n), size, nil
}

// capLogFile 就地截断日志文件, 只保留尾部 keepBytes 字节。
// 不能用「改名轮转」: mihomo 持有的是 O_APPEND 的 fd, 改名后它会继续往老文件
// 写, 新文件永远是空的。就地截断则能让它下一次 append 直接落到新 EOF。
// 返回 (截断前大小, 是否发生了截断)。
func capLogFile(path string, maxBytes int64) (int64, bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	if fi.Size() <= maxBytes {
		return fi.Size(), false
	}
	keep := maxBytes / 2
	if keep <= 0 {
		keep = 4096
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0o644)
	if err != nil {
		return fi.Size(), false
	}
	defer f.Close()
	tail := make([]byte, keep)
	n, rerr := f.ReadAt(tail, fi.Size()-keep)
	if rerr != nil && n == 0 {
		return fi.Size(), false
	}
	tail = tail[:n]
	// 丢掉可能残缺的首行
	if i := bytes.IndexByte(tail, '\n'); i >= 0 {
		tail = tail[i+1:]
	} else {
		tail = nil
	}
	if _, err := f.WriteAt(tail, 0); err != nil {
		return fi.Size(), false
	}
	if err := f.Truncate(int64(len(tail))); err != nil {
		return fi.Size(), false
	}
	return fi.Size(), true
}

// capAllLogs 对数据目录下所有已知日志做体积封顶, 返回被截断的文件说明。
func capAllLogs(dataDir string) map[string]string {
	out := map[string]string{}
	dir := filepath.Join(dataDir, "logs")
	for name, limit := range logTailLimits {
		p := filepath.Join(dir, name)
		before, cut := capLogFile(p, limit)
		if cut {
			out[name] = fmt.Sprintf("%d → %d 字节(已截断保留尾部)", before, limit/2)
		}
	}
	return out
}

// cmdlineHasDataDir 判断进程命令行里是否带了我们这个数据目录。
// mihomo 的启动参数固定是 `-d <data-dir> -f <config>`。
func cmdlineHasDataDir(cmdline, dataDir string) bool {
	if dataDir == "" {
		return false
	}
	want := filepath.Clean(dataDir)
	parts := strings.Split(cmdline, "\x00")
	for i := 0; i < len(parts)-1; i++ {
		if parts[i] == "-d" && filepath.Clean(parts[i+1]) == want {
			return true
		}
	}
	return false
}

// killOrphanCores 清掉属于本插件数据目录、但不是 keepPID 的 mihomo 孤儿进程。
//
// 引擎被 SIGKILL 时不会执行 stopLocked, 它 fork 出来的 mihomo 就被孤儿化继续
// 跑(真机 dmesg 进程表里同时看到 12 个 mihomo, 每个约 60MB RSS)。
// 识别口径: /proc/<pid>/exe 与内核二进制是同一个文件(升级换了 inode 时退回
// 比 basename), 且命令行里的数据目录是我们的 —— 两个条件同时满足才动手。
func killOrphanCores(binPath, dataDir string, keepPID int) []int {
	killed := []int{}
	if binPath == "" || dataDir == "" {
		return killed
	}
	want, err := os.Stat(binPath)
	if err != nil {
		return killed
	}
	wantBase := filepath.Base(binPath)
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return killed
	}
	self := os.Getpid()
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if pid == self || pid == keepPID {
			continue
		}
		procDir := filepath.Join("/proc", e.Name())
		cmdline, err := os.ReadFile(filepath.Join(procDir, "cmdline"))
		if err != nil {
			continue
		}
		if !cmdlineHasDataDir(string(cmdline), dataDir) {
			continue
		}
		same := false
		if st, serr := os.Stat(filepath.Join(procDir, "exe")); serr == nil && os.SameFile(want, st) {
			same = true
		} else if exe, lerr := os.Readlink(filepath.Join(procDir, "exe")); lerr == nil {
			same = filepath.Base(exe) == wantBase
		}
		if !same {
			continue
		}
		if err := syscall.Kill(pid, syscall.SIGKILL); err == nil {
			killed = append(killed, pid)
		}
	}
	return killed
}
