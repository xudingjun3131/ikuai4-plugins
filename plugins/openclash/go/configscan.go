package main

import "strings"

// [v1.0.34.13] YAML 文本扫描 —— 不解析整份 config.yaml 也能判断顶层键/子块键。
//
// 真机 config.yaml 可达 6MB / 10 万条规则: yaml.Unmarshal 成 map[string]any
// 再 yaml.Marshal 回写, 峰值内存是文件体积的十几倍, 路由器上直接被内核
// OOM killer 强杀(SIGKILL, 无任何日志, 现场全丢)。而插件要确认的几件事
// (secret / 代理认证 / routing-mark / dns·tun 默认项) 全是顶层键或一层子键,
// 扫文本就够 —— 命中即完全不碰内存里的整份配置。

// quoteChars 是 YAML 里可能包住标量值的引号字符(单引号/双引号)。
var quoteChars = string([]byte{0x27, 0x22})

// topLevelValue 取顶层标量键的值(必须行首无缩进)。找不到返回 ok=false。
func topLevelValue(text []byte, key string) (string, bool) {
	prefix := key + ":"
	for _, line := range strings.Split(string(text), "\n") {
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		v := strings.TrimSpace(strings.TrimPrefix(line, prefix))
		v = strings.Trim(v, quoteChars)
		return v, true
	}
	return "", false
}

// sectionValue 取某个顶层 section 下的子键标量值。
func sectionValue(text []byte, section, key string) (string, bool) {
	prefix := key + ":"
	in := false
	for _, line := range strings.Split(string(text), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			in = strings.HasPrefix(line, section+":")
			continue
		}
		if !in {
			continue
		}
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, prefix) {
			continue
		}
		v := strings.TrimSpace(strings.TrimPrefix(t, prefix))
		v = strings.Trim(v, quoteChars)
		return v, true
	}
	return "", false
}

// sectionHasKey 判断 section 下是否已有该子键(列表/映射都算)。
func sectionHasKey(text []byte, section, key string) bool {
	prefix := key + ":"
	in := false
	for _, line := range strings.Split(string(text), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			in = strings.HasPrefix(line, section+":")
			continue
		}
		if !in {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), prefix) {
			return true
		}
	}
	return false
}

// sectionExists 判断顶层 section 是否存在(没有缩进的 "section:" 行)。
func sectionExists(text []byte, section string) bool {
	prefix := section + ":"
	for _, line := range strings.Split(string(text), "\n") {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

// configHasRequired 文本判定 config.yaml 是否已含引擎要注入的三项:
// secret / 代理认证行 / routing-mark。齐了就不需要解析整份配置。
func configHasRequired(b []byte, cred proxyAuth) (string, bool) {
	s, ok := topLevelValue(b, "secret")
	if !ok || s == "" {
		return "", false
	}
	if !strings.Contains(string(b), proxyAuthLine(cred)) {
		return "", false
	}
	if rm, ok := topLevelValue(b, "routing-mark"); !ok || rm == "" {
		return "", false
	}
	return s, true
}

// dnsDefaultsSatisfied 文本判定 dns/tun 的默认项是否已就位且取值符合预期。
// 与 sanitizeDNSMap/sanitizeTunMap 的语义一一对应: 缺项或取值不符才算「要改」。
func dnsDefaultsSatisfied(text []byte) bool {
	// dns.enable: sanitizeDNSMap 只在缺失时补 true, 已是 false 它也不动 →
	// 这里按「存在」判定, 否则 enable=false 的配置每次启动都白跑整份解析。
	if !sectionHasKey(text, "dns", "enable") {
		return false
	}
	mode, ok := sectionValue(text, "dns", "enhanced-mode")
	if !ok || mode == "" {
		return false
	}
	if v, ok := sectionValue(text, "dns", "listen"); !ok || v == "" {
		return false
	}
	if !sectionHasKey(text, "dns", "default-nameserver") {
		return false
	}
	if !sectionHasKey(text, "dns", "proxy-server-nameserver") {
		return false
	}
	if mode == "fake-ip" {
		if !sectionHasKey(text, "dns", "fake-ip-range") {
			return false
		}
		if !sectionHasKey(text, "dns", "fake-ip-filter") {
			return false
		}
	}
	// tun 段: sanitizeTunMap 只在 tun 段存在时才调用 → 没有 tun 段就是「无需改动」。
	if !sectionExists(text, "tun") {
		return true
	}
	st, ok := sectionValue(text, "tun", "stack")
	if !ok || !validTunStacks[strings.ToLower(st)] {
		return false
	}
	if v, ok := sectionValue(text, "tun", "auto-detect-interface"); !ok || v != "false" {
		return false
	}
	if v, ok := sectionValue(text, "tun", "auto-route"); !ok || v != "true" {
		return false
	}
	if !sectionHasKey(text, "tun", "dns-hijack") {
		return false
	}
	if !sectionHasKey(text, "tun", "route-exclude-address") {
		return false
	}
	return true
}
