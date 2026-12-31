package main

import "testing"

const bigCfg = `# 注释行
mixed-port: 7890
secret: "abc123"
routing-mark: 1
authentication:
  - "user:pass"
skip-auth-prefixes:
  - 127.0.0.1/8
dns:
  enable: true
  enhanced-mode: fake-ip
  listen: 0.0.0.0:7874
  default-nameserver:
    - 223.5.5.5
  proxy-server-nameserver:
    - 223.5.5.5
  fake-ip-range: 198.18.0.1/16
  fake-ip-filter:
    - "*.lan"
tun:
  stack: gvisor
  auto-detect-interface: false
  auto-route: true
  dns-hijack:
    - 0.0.0.0:53
  route-exclude-address:
    - 0.0.0.0/8
rules:
  - DOMAIN,example.com,DIRECT
  - MATCH,PROXY
`

func TestTopLevelValue(t *testing.T) {
	if v, ok := topLevelValue([]byte(bigCfg), "secret"); !ok || v != "abc123" {
		t.Fatalf("secret = %q ok=%v", v, ok)
	}
	// 嵌套的同名键不能被当成顶层键
	if _, ok := topLevelValue([]byte("dns:\n  listen: 0.0.0.0:53\n"), "listen"); ok {
		t.Fatal("嵌套键 listen 被误判为顶层键")
	}
	if _, ok := topLevelValue([]byte(bigCfg), "not-exist"); ok {
		t.Fatal("不存在的键返回了 ok=true")
	}
}

func TestSectionValue(t *testing.T) {
	if v, ok := sectionValue([]byte(bigCfg), "dns", "enhanced-mode"); !ok || v != "fake-ip" {
		t.Fatalf("dns.enhanced-mode = %q ok=%v", v, ok)
	}
	if v, ok := sectionValue([]byte(bigCfg), "tun", "auto-route"); !ok || v != "true" {
		t.Fatalf("tun.auto-route = %q ok=%v", v, ok)
	}
	// tun 段之后的顶层键不能串段
	if _, ok := sectionValue([]byte(bigCfg), "dns", "stack"); ok {
		t.Fatal("tun.stack 被误判为 dns 段的键")
	}
}

func TestSectionHasKey(t *testing.T) {
	if !sectionHasKey([]byte(bigCfg), "dns", "fake-ip-filter") {
		t.Fatal("dns.fake-ip-filter 未找到")
	}
	if sectionHasKey([]byte(bigCfg), "dns", "not-exist") {
		t.Fatal("不存在的键返回 true")
	}
}

func TestConfigHasRequired(t *testing.T) {
	cred := proxyAuth{User: "user", Pass: "pass"}
	s, ok := configHasRequired([]byte(bigCfg), cred)
	if !ok || s != "abc123" {
		t.Fatalf("configHasRequired = %q ok=%v", s, ok)
	}
	// 认证行对不上 → 需要补注入
	if _, ok := configHasRequired([]byte(bigCfg), proxyAuth{User: "x", Pass: "y"}); ok {
		t.Fatal("认证不匹配时不应判定为已齐备")
	}
	// 缺 routing-mark → 需要补注入
	noMark := "secret: x\nauthentication:\n  - \"user:pass\"\n"
	if _, ok := configHasRequired([]byte(noMark), cred); ok {
		t.Fatal("缺 routing-mark 时不应判定为已齐备")
	}
}

func TestDnsDefaultsSatisfied(t *testing.T) {
	if !dnsDefaultsSatisfied([]byte(bigCfg)) {
		t.Fatal("默认项齐备的配置未被识别")
	}
	// 没有 tun 段(REDIR 模式常见配置)→ 满足, 不该每次启动都整份解析
	if !dnsDefaultsSatisfied([]byte("dns:\n  enable: true\n  enhanced-mode: redir-host\n  listen: 0.0.0.0:7874\n  default-nameserver:\n    - 223.5.5.5\n  proxy-server-nameserver:\n    - 223.5.5.5\n")) {
		t.Fatal("无 tun 段时应判定为满足")
	}
	// dns.enable=false: sanitize 不会改它 → 仍算满足
	if !dnsDefaultsSatisfied([]byte("dns:\n  enable: false\n  enhanced-mode: redir-host\n  listen: 0.0.0.0:7874\n  default-nameserver:\n    - 223.5.5.5\n  proxy-server-nameserver:\n    - 223.5.5.5\n")) {
		t.Fatal("dns.enable=false 时不应判定为不满足")
	}
	// fake-ip 模式缺 fake-ip-range/fake-ip-filter → 仍需补齐
	if dnsDefaultsSatisfied([]byte("dns:\n  enable: true\n  enhanced-mode: fake-ip\n  listen: 0.0.0.0:7874\n  default-nameserver:\n    - 223.5.5.5\n  proxy-server-nameserver:\n    - 223.5.5.5\n")) {
		t.Fatal("fake-ip 缺 fake-ip-range 时不应判定为满足")
	}
	// 缺 listen → 不满足
	noListen := "dns:\n  enable: true\n  enhanced-mode: fake-ip\n"
	if dnsDefaultsSatisfied([]byte(noListen)) {
		t.Fatal("缺 dns.listen 时不应判定为满足")
	}
	// auto-detect-interface 取值不对 → 不满足(需要被消毒成 false)
	wrongTun := "tun:\n  stack: gvisor\n  auto-detect-interface: true\n  auto-route: true\n"
	if dnsDefaultsSatisfied([]byte(wrongTun)) {
		t.Fatal("tun.auto-detect-interface=true 时不应判定为满足")
	}
}
