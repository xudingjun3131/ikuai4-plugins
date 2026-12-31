package main

import (
	"os"
	"syscall"
)

// dupStderr 把进程的 fd 2 重定向到目标文件(不经 shell, 引擎自身完成)。
// service.sh 只能重定向到固件插件日志, 插件页读不到; 这里让引擎自建一份
// engine.err.log, panic / runtime fatal 的现场才会留在插件自己的日志里。
func dupStderr(f *os.File) error {
	return syscall.Dup2(int(f.Fd()), int(os.Stderr.Fd()))
}
