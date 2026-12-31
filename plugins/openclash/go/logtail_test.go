package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// [v1.0.34.17] 回归: 日志尾部读取必须是 O(尾部) 而不是 O(整个文件)。
func TestTailFileLines(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "core.log")
	var sb strings.Builder
	for i := 1; i <= 5000; i++ {
		sb.WriteString(fmt.Sprintf("line-%d-%s\n", i, strings.Repeat("x", i%37)))
	}
	if err := os.WriteFile(p, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	out, size, err := tailFileLines(p, 10)
	if err != nil {
		t.Fatal(err)
	}
	if size != int64(sb.Len()) {
		t.Fatalf("size = %d, want %d", size, sb.Len())
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 10 {
		t.Fatalf("lines = %d, want 10", len(lines))
	}
	if !strings.Contains(lines[9], "5000") {
		t.Fatalf("last line = %q, want contain 5000", lines[9])
	}
	if !strings.Contains(lines[0], "4991") {
		t.Fatalf("first line = %q, want contain 4991", lines[0])
	}
}

// 大文件时也必须只读尾部, 且结果行数正确(旧实现会整份读进来再切, GB 级直接
// 把进程撑爆)。
func TestTailFileLinesBigFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "core.log")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	chunk := strings.Repeat("A", 1023) + "\n"
	for i := 0; i < 40000; i++ { // ~40MB
		if _, err := f.WriteString(chunk); err != nil {
			t.Fatal(err)
		}
	}
	f.Close()
	out, size, err := tailFileLines(p, 5)
	if err != nil {
		t.Fatal(err)
	}
	if size < 39*1024*1024 {
		t.Fatalf("size = %d, want >= 39MB", size)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("lines = %d, want 5", len(lines))
	}
	for _, l := range lines {
		if strings.Trim(l, "A\n") != "" {
			t.Fatalf("unexpected content %q", l)
		}
	}
}

// 日志封顶: 超限就截断, 并保留尾部内容。
func TestCapLogFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "core.log")
	body := strings.Repeat("0123456789", 1000) // 10000 字节
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	before, cut := capLogFile(p, 4096)
	if !cut {
		t.Fatalf("cut = false, want true (before=%d)", before)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() > 4096 {
		t.Fatalf("size = %d, want <= 4096", fi.Size())
	}
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(body, string(got)) {
		t.Fatalf("tail mismatch: got %q", string(got[len(got)-20:]))
	}
	// 未超限的文件不动
	small := filepath.Join(dir, "small.log")
	if err := os.WriteFile(small, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, cut := capLogFile(small, 4096); cut {
		t.Fatal("small file should not be truncated")
	}
}

// 孤儿识别: 命令行里必须带我们自己的数据目录。
func TestCmdlineHasDataDir(t *testing.T) {
	cmd := "mihomo\x00-d\x00/var/plugins/openclash/data\x00-f\x00/var/plugins/openclash/data/config.yaml\x00"
	if !cmdlineHasDataDir(cmd, "/var/plugins/openclash/data") {
		t.Fatal("should match")
	}
	if cmdlineHasDataDir(cmd, "/var/plugins/other/data") {
		t.Fatal("should not match")
	}
	// 尾斜杠等价
	if !cmdlineHasDataDir(cmd, "/var/plugins/openclash/data/") {
		t.Fatal("trailing slash should match")
	}
}
