package main

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

type RingLog struct {
	mu    sync.Mutex
	lines []string
	cap   int
	debug bool
}

func NewRingLog(cap int) *RingLog { return &RingLog{cap: cap} }

// SetLevel 设置日志级别；只有 debug 级别会记录 DEBUG 日志。
func (l *RingLog) SetLevel(level string) {
	l.mu.Lock()
	l.debug = level == "debug"
	l.mu.Unlock()
}

func (l *RingLog) add(level, s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if level == "DEBUG" && !l.debug {
		return
	}
	ts := time.Now().Format("2006-01-02 15:04:05")
	line := fmt.Sprintf("%s [%s] %s", ts, level, s)
	l.lines = append(l.lines, line)
	if len(l.lines) > l.cap {
		l.lines = l.lines[len(l.lines)-l.cap:]
	}
}

func (l *RingLog) Infof(f string, a ...any)  { l.add("INFO", fmt.Sprintf(f, a...)) }
func (l *RingLog) Debugf(f string, a ...any) { l.add("DEBUG", fmt.Sprintf(f, a...)) }
func (l *RingLog) Warnf(f string, a ...any)  { l.add("WARN", fmt.Sprintf(f, a...)) }

func (l *RingLog) Lines(n int) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n <= 0 || n > len(l.lines) {
		n = len(l.lines)
	}
	out := make([]string, n)
	copy(out, l.lines[len(l.lines)-n:])
	return out
}

func (l *RingLog) Text(n int) string { return strings.Join(l.Lines(n), "\n") }
