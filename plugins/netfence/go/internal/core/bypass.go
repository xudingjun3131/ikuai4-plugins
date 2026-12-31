package core

import (
	"sort"
	"strings"
	"sync"
)

// BypassGuard 实现「防绕过」分类识别: 把公共加密 DNS(DoH/DoT/DoQ) 端点与
// VPN/代理/Tor 域名标注成两个新分类, 供统一策略表按类别裁决。
//
// 调研依据(2026-12-01 GitHub REST API 实拉):
//   - hagezi/dns-blocklists ★29354: README 有专门的
//     "DoH/VPN/Tor/Proxy Bypass, stop people from sneaking around your DNS"
//     列表(adblock/doh-vpn-proxy-bypass.txt 16627 条、adblock/doh.txt 3608 条),
//     并明确要求同时封堵出站 53 与 853。
//   - oneoffdallas/dohservers ★254: list.txt hosts 格式的公共 DoH 服务器清单,
//     头部注释同样要求 "block all DNS over TLS outbound (TCP 853)"。
//   - AdguardTeam/AdGuardHome ★38998: Block DoH/DoT + 强制安全搜索。
//
// 本实现不复制任何 GPL/LGPL 源码, 只取「把绕过通道做成可分类、可策略化」的设计,
// 内置一小段真实上游域名作开箱即用的种子; 完整清单可由既有 feeds.conf 订阅。
// 分类只是打标, 默认不拦截(首装不断网), 开关在 controls.json。
type BypassEntry struct {
	Domain   string   `json:"domain"`
	Label    string   `json:"label"`
	Category Category `json:"category"`
}

type BypassGuard struct {
	mu      sync.RWMutex
	builtin []BypassEntry
	exact   map[string]BypassEntry // 归一化后缀 -> 条目(最长后缀优先)
	keys    []string               // 按长度降序, 保证子域优先命中
	extra   []string
}

func NewBypassGuard(extra []string) *BypassGuard {
	g := &BypassGuard{
		exact:   map[string]BypassEntry{},
		builtin: defaultBypassEntries(),
	}
	g.SetExtra(extra)
	return g
}

// SetExtra 替换自定义域名并重建索引。热重载时整体替换, 避免遗留旧条目。
func (g *BypassGuard) SetExtra(extra []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.exact = map[string]BypassEntry{}
	for _, e := range g.builtin {
		g.put(e)
	}
	clean := make([]string, 0, len(extra))
	seen := map[string]bool{}
	for _, raw := range extra {
		d := normalizeDomain(raw)
		if d == "" || !validExtraDomain(d) || seen[d] {
			continue
		}
		seen[d] = true
		g.put(BypassEntry{Domain: d, Label: "自定义防绕过", Category: CatProxyBypass})
		clean = append(clean, d)
	}
	g.extra = clean
	g.reindex()
}

func (g *BypassGuard) put(e BypassEntry) {
	d := normalizeDomain(e.Domain)
	if d == "" {
		return
	}
	e.Domain = d
	g.exact[d] = e
}

func (g *BypassGuard) reindex() {
	g.keys = g.keys[:0]
	for k := range g.exact {
		g.keys = append(g.keys, k)
	}
	sort.Slice(g.keys, func(i, j int) bool {
		if len(g.keys[i]) != len(g.keys[j]) {
			return len(g.keys[i]) > len(g.keys[j])
		}
		return g.keys[i] < g.keys[j]
	})
}

// Classify 返回(分类, 标签)。未命中返回 CatUnknown 与空标签。
func (g *BypassGuard) Classify(domain string) (Category, string) {
	d := normalizeDomain(domain)
	if d == "" {
		return CatUnknown, ""
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	for _, k := range g.keys {
		if d == k || strings.HasSuffix(d, "."+k) {
			e := g.exact[k]
			return e.Category, e.Label
		}
	}
	return CatUnknown, ""
}

// Counts 按分类统计内置+自定义域名数, 供 /api/bypass 与页面 KPI。
func (g *BypassGuard) Counts() map[string]int {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := map[string]int{string(CatEncryptedDNS): 0, string(CatProxyBypass): 0}
	for _, e := range g.exact {
		out[string(e.Category)]++
	}
	return out
}

// Entries 返回确定性排序的全部条目(页面表格用)。
func (g *BypassGuard) Entries() []BypassEntry {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make([]BypassEntry, 0, len(g.exact))
	for _, e := range g.exact {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Domain < out[j].Domain })
	return out
}

func (g *BypassGuard) Extras() []string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return append([]string(nil), g.extra...)
}

// defaultBypassEntries 是开箱即用的种子。域名取自上述两个上游清单的真实条目
// 与业界公知端点; 完整清单(上万条)走 feeds.conf 订阅, 不硬编码进二进制。
func defaultBypassEntries() []BypassEntry {
	dns := []string{
		// oneoffdallas/dohservers list.txt 真实条目
		"mozilla.cloudflare-dns.com", "firefox.dns.nextdns.io",
		"doh.dns.apple.com", "doh.dns.apple.com.v.aaplimg.com",
		"dns.adguard.com", "dns.adguard-dns.com", "family.adguard-dns.com",
		"unfiltered.adguard-dns.com", "dns.aaflalo.me", "doh.42l.fr",
		"doh.nl.ahadns.net", "dot.nl.ahadns.net", "dns.233py.com",
		// 公知端点
		"cloudflare-dns.com", "one.one.one.one", "dns.google",
		"dns.quad9.net", "dns9.quad9.net", "doh.opendns.com",
		"doh.cleanbrowsing.org", "dns.nextdns.io", "doh.dns.sb",
		"doh.pub", "doh.360.cn", "dns.alidns.com",
	}
	vpn := []string{
		"torproject.org", "dist.torproject.org", "bridges.torproject.org",
		"getoutline.org", "psiphon.ca", "lantern.io", "getlantern.org",
		"openvpn.net", "openvpn.org", "wireguard.com",
		"protonvpn.com", "nordvpn.com", "expressvpn.com", "surfshark.com",
		"mullvad.net", "windscribe.com", "privateinternetaccess.com",
		"v2ray.com", "v2fly.org", "shadowsocks.org",
	}
	out := make([]BypassEntry, 0, len(dns)+len(vpn))
	for _, d := range dns {
		out = append(out, BypassEntry{Domain: d, Label: "公共加密 DNS(DoH/DoT)", Category: CatEncryptedDNS})
	}
	for _, d := range vpn {
		out = append(out, BypassEntry{Domain: d, Label: "VPN/代理/Tor 绕过", Category: CatProxyBypass})
	}
	return out
}
