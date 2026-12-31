package core

import (
	"fmt"
	"strings"
	"testing"
)

func Test_RenderIPTablesLegacy_DeterministicAndSafe(t *testing.T) {
	c := ACLConfig{Table: "netfence", BlockIPs: []string{"203.0.113.7", "198.51.100.0/24"},
		AllowIPs: []string{"192.168.1.10"}}
	s1, err := RenderIPTablesLegacy(c)
	if err != nil {
		t.Fatal(err)
	}
	s2, _ := RenderIPTablesLegacy(c)
	if s1 != s2 {
		t.Fatal("相同输入渲染结果不确定")
	}
	for _, want := range []string{"*filter", ":" + legacyChain + " - [0:0]",
		"FORWARD 跳链由 apply", "-j RETURN", "-j DROP", "COMMIT"} {
		if !strings.Contains(s1, want) {
			t.Errorf("规则集缺少 %q\n%s", want, s1)
		}
	}
	// 不能把跳到尚未创建的用户链写进 restore 文本(固件 iptables-restore 会 line N failed)
	if strings.Contains(s1, "-A FORWARD -j ") {
		t.Fatal("restore 文本内含 FORWARD 跳链, --test/--noflush 会失败")
	}
	// 放行必须排在封禁之前, 否则白名单失效
	if strings.Index(s1, "-j RETURN") > strings.Index(s1, "-j DROP") {
		t.Fatal("封禁规则排在放行之前, 白名单会被吞掉")
	}
	// 只 drop 明确列入的地址, 不产生 blanket DROP
	if strings.Count(s1, "-j DROP") != 4 {
		t.Fatalf("DROP 规则数应为 2*2=4, got %d\n%s", strings.Count(s1, "-j DROP"), s1)
	}
}

func Test_RenderIPTablesLegacy_RejectsInjection(t *testing.T) {
	for _, bad := range []string{"1.2.3.4; nft flush ruleset", "$(reboot)", "not-an-ip"} {
		if _, err := RenderIPTablesLegacy(ACLConfig{BlockIPs: []string{bad}}); err == nil {
			t.Errorf("非法地址 %q 被接受", bad)
		}
	}
	if _, err := RenderIPTablesLegacy(ACLConfig{Table: "evil; drop"}); err == nil {
		t.Error("非法表名被接受")
	}
	if _, err := RenderIPTablesLegacy(ACLConfig{LANIfaces: []string{"eth0; reboot"}}); err == nil {
		t.Error("非法接口名被接受")
	}
}

func withLookPath(t *testing.T, fn func(string) (string, error)) {
	t.Helper()
	old := lookPath
	lookPath = fn
	t.Cleanup(func() { lookPath = old })
}

func Test_DetectACLBackend_CapabilityMatrix(t *testing.T) {
	both := func(n string) (string, error) { return "/usr/sbin/" + n, nil }
	onlyIPT := func(n string) (string, error) {
		if n == "iptables" {
			return "/usr/sbin/iptables", nil
		}
		return "", fmt.Errorf("not found")
	}
	none := func(string) (string, error) { return "", fmt.Errorf("not found") }

	withLookPath(t, both)
	if got := DetectACLBackend(); got != BackendNFTables {
		t.Fatalf("有 nft 时应选 nftables, got %q", got)
	}
	lookPath = onlyIPT
	if got := DetectACLBackend(); got != BackendIPTables {
		t.Fatalf("加固固件(无 nft 有 iptables)应选 iptables-legacy, got %q", got)
	}
	lookPath = none
	if got := DetectACLBackend(); got != BackendNone {
		t.Fatalf("两者都无应返回 none, got %q", got)
	}
}

func Test_ApplyACL_LegacyDispatchAndTeardown(t *testing.T) {
	withLookPath(t, func(n string) (string, error) {
		if n == "iptables" {
			return "/usr/sbin/iptables", nil
		}
		return "", fmt.Errorf("not found")
	})
	oldRun := runIPT
	defer func() { runIPT = oldRun }()
	var calls [][]string
	jumpExists := false // apply 阶段跳链不存在; flush 阶段已存在
	runIPT = func(args ...string) (string, error) {
		calls = append(calls, append([]string(nil), args...))
		for _, a := range args {
			if a == "-C" {
				if jumpExists {
					return "", nil
				}
				return "", fmt.Errorf("no chain/target/match by that name")
			}
		}
		return "", nil
	}
	c := ACLConfig{Table: "netfence", BlockIPs: []string{"203.0.113.7"}, AllowIPs: []string{"192.168.1.10"}}
	backend, _, err := ApplyACL(c)
	if err != nil {
		t.Fatal(err)
	}
	if backend != BackendIPTables {
		t.Fatalf("下发后端 = %q, want iptables-legacy", backend)
	}
	joined := ""
	for _, a := range calls {
		joined += strings.Join(a, " ") + "\n"
	}
	for _, want := range []string{"-N " + legacyChain, "-C FORWARD -j " + legacyChain,
		"-I FORWARD 1 -j " + legacyChain, "-F " + legacyChain,
		"-s 192.168.1.10 -j RETURN", "-s 203.0.113.7 -j DROP"} {
		if !strings.Contains(joined, want) {
			t.Errorf("下发命令缺少 %q\n%s", want, joined)
		}
	}
	calls = nil
	jumpExists = true
	backend, _, err = FlushACL(c)
	if err != nil || backend != BackendIPTables {
		t.Fatalf("FlushACL backend=%q err=%v", backend, err)
	}
	joined = ""
	for _, a := range calls {
		joined += strings.Join(a, " ") + "\n"
	}
	for _, want := range []string{"-D FORWARD -j " + legacyChain, "-X " + legacyChain} {
		if !strings.Contains(joined, want) {
			t.Errorf("撤销命令缺少 %q\n%s", want, joined)
		}
	}
}

func Test_ApplyACL_NoBackendReturnsError(t *testing.T) {
	withLookPath(t, func(string) (string, error) { return "", fmt.Errorf("not found") })
	if _, _, err := ApplyACL(DefaultACLConfig()); err == nil {
		t.Error("两个后端都不可用时不应报成功")
	}
}
