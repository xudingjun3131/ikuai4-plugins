package proxy

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// [v1.7.2.2] 需求组层 scope.groups.json 与用户层/订阅层按并集并入,
// 让需求组点名的域名真正进入连接层解密白名单。
func TestScopeGroupMerge(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "scope.json")
	if err := os.WriteFile(main, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// 订阅层已有 157 域名之一的简化代表
	sub := SubScopePath(main)
	if err := os.WriteFile(sub, []byte(`{"domains":["pan.baidu.com"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewScopeStore(main, "")
	if s.GroupPath() != GroupScopePath(main) {
		t.Fatal("GroupPath 与 GroupScopePath 不一致")
	}
	// 订阅白名单内应解密(不 bypass)
	if s.BypassConn("pan.baidu.com", "1.1.1.1") {
		t.Fatal("订阅白名单内域名应解密")
	}
	if !s.BypassConn("my.chsi.com.cn", "1.1.1.1") {
		t.Fatal("修复前: 需求组域名 my.chsi.com.cn 不在白名单, 应被隧道绕过")
	}

	if err := s.SetGroupDomains([]string{"my.chsi.com.cn", "*.baidu.com", "MY.CHSI.COM.CN"}); err != nil {
		t.Fatal(err)
	}
	got := s.Get()
	if got.DomainMode != "only" {
		t.Errorf("DomainMode = %q, want only", got.DomainMode)
	}
	want := []string{"pan.baidu.com", "my.chsi.com.cn", "*.baidu.com"}
	if !reflect.DeepEqual(got.Domains, want) {
		t.Errorf("Domains = %v, want %v", got.Domains, want)
	}
	// 行为: 需求组域名现在解密, 白名单外仍绕过
	if s.BypassConn("my.chsi.com.cn", "1.1.1.1") {
		t.Error("需求组域名应解密(不 bypass)")
	}
	if s.BypassConn("x.baidu.com", "1.1.1.1") {
		t.Error("通配命中的子域应解密")
	}
	if !s.BypassConn("other.com", "1.1.1.1") {
		t.Error("白名单外域名仍应绕过")
	}
	// 落盘文件存在且为合法 JSON
	if _, err := os.Stat(GroupScopePath(main)); err != nil {
		t.Errorf("scope.groups.json 未落盘: %v", err)
	}
}

// 空名单: 不删用户/订阅层配置, 白名单退回订阅层。
func TestScopeGroupEmptyClearsOnlyGroupLayer(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "scope.json")
	if err := os.WriteFile(main, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := SubScopePath(main)
	if err := os.WriteFile(sub, []byte(`{"domains":["sub.com"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewScopeStore(main, "")
	if err := s.SetGroupDomains([]string{"group.com"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetGroupDomains(nil); err != nil {
		t.Fatal(err)
	}
	got := s.Get()
	if !reflect.DeepEqual(got.Domains, []string{"sub.com"}) {
		t.Errorf("清空组层后 Domains = %v, want [sub.com]", got.Domains)
	}
}

func TestScopeSubscriptionExplicitOnlyEmptyMeansBypassAll(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "scope.json")
	if err := os.WriteFile(main, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := SubScopePath(main)
	if err := os.WriteFile(sub, []byte(`{"domain_mode":"only","domains":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewScopeStore(main, "")
	if got := s.Get().DomainMode; got != "only" {
		t.Fatalf("DomainMode=%q want only（空激活集合）", got)
	}
	if !s.BypassConn("pan.baidu.com", "1.1.1.1") {
		t.Fatal("需求组全关后仍解密百度")
	}
	if err := os.WriteFile(sub, []byte(`{"domain_mode":"only","domains":["pan.baidu.com"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Reload()
	if s.BypassConn("pan.baidu.com", "1.1.1.1") {
		t.Fatal("启用组选中订阅后未进入解密范围")
	}
}
