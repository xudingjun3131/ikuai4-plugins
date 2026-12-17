package main

import (
	"fmt"
	"os"
	"testing"
)

func TestSelfProxyDNSRedirHostRoundTrip(t *testing.T) {
	c, _ := testCore(t, nil)
	cfg := "mixed-port: 7890\nsocks-port: 7891\nredir-port: 7892\ndns:\n  enable: true\n  enhanced-mode: redir-host\n  listen: 0.0.0.0:7874\n  fake-ip-range: 198.18.0.1/16\n  nameserver:\n    - 223.5.5.5\nrules:\n  - MATCH,DIRECT\n"
	if err := os.WriteFile(c.ConfigPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &App{Core: c, DataDir: c.DataDir}
	if err := a.ensureSelfProxyDNS(); err != nil {
		t.Fatalf("切换 fake-ip: %v", err)
	}
	m, err := readConfigMap(c.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	d := m["dns"].(map[string]any)
	if d["enable"] != true || d["enhanced-mode"] != "fake-ip" {
		t.Fatalf("未切到 fake-ip: %+v", d)
	}
	if _, err := os.Stat(selfDNSBeforePath(a)); err != nil {
		t.Fatalf("未记录原 DNS 模式: %v", err)
	}
	if err := a.restoreSelfProxyDNS(); err != nil {
		t.Fatalf("恢复原 DNS: %v", err)
	}
	m, err = readConfigMap(c.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	d = m["dns"].(map[string]any)
	if d["enable"] != true || d["enhanced-mode"] != "redir-host" {
		t.Fatalf("未恢复 redir-host: %+v", d)
	}
	if _, err := os.Stat(selfDNSBeforePath(a)); !os.IsNotExist(err) {
		t.Fatalf("恢复后 before 文件应删除: %v", err)
	}
}

func TestSelfProxyDNSAlreadyFakeDoesNotInventRestorePoint(t *testing.T) {
	c, puts := testCore(t, nil)
	cfg := "dns:\n  enable: true\n  enhanced-mode: fake-ip\n  listen: 0.0.0.0:7874\n  fake-ip-range: 198.18.0.1/16\n  fake-ip-filter:\n    - custom.example.com\n"
	if err := os.WriteFile(c.ConfigPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &App{Core: c, DataDir: c.DataDir}
	if err := a.ensureSelfProxyDNS(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(selfDNSBeforePath(a)); !os.IsNotExist(err) {
		t.Fatalf("原本就是 fake-ip 时不应制造恢复点: %v", err)
	}
	m, err := readConfigMap(c.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	filters, _ := m["dns"].(map[string]any)["fake-ip-filter"].([]any)
	seen := map[string]bool{}
	for _, v := range filters {
		seen[fmt.Sprint(v)] = true
	}
	if !seen["custom.example.com"] {
		t.Fatal("已有自定义 fake-ip-filter 被覆盖")
	}
	for _, host := range selfDDNSHosts {
		if !seen[host] {
			t.Errorf("fake-ip 已存在也不能漏 DDNS 直连域 %s", host)
		}
	}
	before := *puts
	if err := a.ensureSelfProxyDNS(); err != nil {
		t.Fatal(err)
	}
	if *puts != before {
		t.Fatal("重复补齐必须幂等，不应再次热重载")
	}
}
