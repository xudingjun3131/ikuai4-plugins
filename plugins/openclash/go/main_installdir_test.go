package main

import (
	"os"
	"path/filepath"
	"testing"
)

// BUG-OC1011-1 回归: service.sh 经 ikcommon source 时把 -install-dir 推成
// 空或根 "/", 引擎必须能用 os.Executable() 回退到插件目录, 否则
// transparentScript() 会拼出 /script/transparent.sh -> /api/transparent 全 500。
// 这些用例覆盖的是「运行时 InstallDir 无效」这条此前测试全漏的路径
// (transparent_test.go 里所有 App 都用显式有效 dir 构造)。

// canonicalPath 统一符号链接解析后的真实路径。macOS 的 t.TempDir() 返回
// /var/folders/... 而 /var 是指向 /private/var 的软链, resolveInstallDir 内部
// 对 exePath 做 EvalSymlinks 后结果带 /private 前缀; 设备(Linux)无此差异。
// 断言前两边都过 EvalSymlinks, 保证跨平台一致。
func canonicalPath(t *testing.T, p string) string {
	t.Helper()
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}

func TestResolveInstallDir_ValidFlagKept(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "script"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "script", "transparent.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// flagVal 有效 -> 原样返回, 不理会 exePath
	got := resolveInstallDir(dir, "/some/other/plugin/bin/openclashd")
	if got != dir {
		t.Fatalf("有效 install-dir 被改写: got %q want %q", got, dir)
	}
}

func TestResolveInstallDir_EmptyOrRootFallsBackToExe(t *testing.T) {
	// 造一个仿真的插件树: <dir>/bin/openclashd + <dir>/script/transparent.sh
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "script"), 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "bin", "openclashd")
	if err := os.WriteFile(exe, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "script", "transparent.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "/", ".", "/etc"} {
		got := resolveInstallDir(bad, exe)
		if canonicalPath(t, got) != canonicalPath(t, dir) {
			t.Fatalf("install-dir=%q 应回退到插件根 %q, got %q", bad, dir, got)
		}
	}
}

func TestResolveInstallDir_ExeSymlinkResolved(t *testing.T) {
	dir := t.TempDir()
	realBin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(realBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realBin, "openclashd"), []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 通过软链调用 exe(真机 function/plugin_* 软链同类), 应解析到真实插件根
	linkDir := t.TempDir()
	link := filepath.Join(linkDir, "openclashd")
	if err := os.Symlink(filepath.Join(realBin, "openclashd"), link); err != nil {
		t.Fatal(err)
	}
	got := resolveInstallDir("", link)
	if canonicalPath(t, got) != canonicalPath(t, dir) {
		t.Fatalf("经软链应回退到真实插件根 %q, got %q", dir, got)
	}
}

func TestResolveInstallDir_EndToEndTransparentScriptFound(t *testing.T) {
	// 关键闭环: 用回退得到的 InstallDir 构造 App, /api/transparent 必须能
	// 找到脚本(不再 500)。直接验证 transparentScript() 指向存在的文件。
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "script"), 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "bin", "openclashd")
	if err := os.WriteFile(exe, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "script", "transparent.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	instDir := resolveInstallDir("/", exe) // 真机的坏值
	a := &App{InstallDir: instDir, DataDir: dir}
	p := a.transparentScript()
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("回退后 transparentScript=%q 仍不存在: %v", p, err)
	}
}
