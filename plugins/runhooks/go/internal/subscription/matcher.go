package subscription

import (
	"net"
	"regexp"
	"strings"

	"github.com/GitterBois/runhooks/internal/proxy"
)

// flowMatcherItem 是 applyAll 已经完成的适配结果。匹配快照只引用这些
// 不可变结果，MatchFlow 不再读取 Parsed 或订阅 JSON。
type flowMatcherItem struct {
	id      string
	adapted *Adapted
}

// flowMatcher 是一次 applyAll 构建的只读快照，由 Manager 原子替换。
type flowMatcher struct {
	scope  *proxy.ScopeStore
	subs   []subscriptionFlowMatcher
	hasGeo bool
}

type subscriptionFlowMatcher struct {
	id         string
	domains    []string
	dstNets    []*net.IPNet
	countries  map[string]struct{}
	paths      []*regexp.Regexp
	userAgents []string
	rules      []flowRuleMatcher
}

type flowRuleMatcher struct {
	host    string
	path    *regexp.Regexp
	pathSet bool
}

func newFlowMatcher(items []flowMatcherItem, scope *proxy.ScopeStore) *flowMatcher {
	m := &flowMatcher{
		scope: scope,
		subs:  make([]subscriptionFlowMatcher, 0, len(items)),
	}
	for _, item := range items {
		if item.adapted == nil {
			continue
		}
		a := item.adapted
		s := subscriptionFlowMatcher{
			id:      item.id,
			domains: append([]string(nil), a.Scope.Domains...),
			dstNets: parseFlowCIDRs(a.Scope.DstIPs),
			paths:   compileFlowREs(a.Scope.Paths),
		}
		if len(a.Scope.Countries) > 0 {
			s.countries = make(map[string]struct{}, len(a.Scope.Countries))
			for _, country := range a.Scope.Countries {
				country = strings.ToUpper(strings.TrimSpace(country))
				if country == "" {
					continue
				}
				s.countries[country] = struct{}{}
				m.hasGeo = true
			}
		}
		if len(a.Scope.UserAgents) > 0 {
			s.userAgents = make([]string, 0, len(a.Scope.UserAgents))
			for _, ua := range a.Scope.UserAgents {
				if ua == "" {
					continue
				}
				s.userAgents = append(s.userAgents, strings.ToLower(ua))
			}
		}
		if len(a.Rules) > 0 {
			s.rules = make([]flowRuleMatcher, 0, len(a.Rules))
			for _, ar := range a.Rules {
				r := flowRuleMatcher{host: ar.Host}
				if ar.Path != "" {
					r.pathSet = true
					// 与 rules.Chain 一致：无效 path 正则不命中，而不是退化成全匹配。
					r.path, _ = regexp.Compile(ar.Path)
				}
				s.rules = append(s.rules, r)
			}
		}
		m.subs = append(m.subs, s)
	}
	return m
}

// MatchFlow 返回该流归属的启用订阅 ID，顺序与订阅列表一致。所有规则均在
// applyAll 时适配和编译；这里只做内存匹配，GEOIP 查询也至多一次。
func (m *Manager) MatchFlow(host, path, userAgent, dstIP string) []string {
	matcher := m.matcher.Load()
	if matcher == nil {
		return []string{}
	}
	return matcher.match(host, path, userAgent, dstIP)
}

func (m *flowMatcher) match(host, path, userAgent, dstIP string) []string {
	ids := make([]string, 0)
	if len(m.subs) == 0 {
		return ids
	}

	var ip net.IP
	for i := range m.subs {
		if len(m.subs[i].dstNets) > 0 {
			ip = net.ParseIP(dstIP)
			break
		}
	}
	country := ""
	if m.hasGeo && m.scope != nil && dstIP != "" {
		country = m.scope.Country(dstIP)
	}
	lowerUA := strings.ToLower(userAgent)
	for i := range m.subs {
		if m.subs[i].match(host, path, lowerUA, ip, country) {
			ids = append(ids, m.subs[i].id)
		}
	}
	return ids
}

func (m *subscriptionFlowMatcher) match(host, path, lowerUA string, ip net.IP, country string) bool {
	for _, pattern := range m.domains {
		if proxy.HostMatch(pattern, host) {
			return true
		}
	}
	if ip != nil {
		for _, network := range m.dstNets {
			if network.Contains(ip) {
				return true
			}
		}
	}
	if country != "" {
		if _, ok := m.countries[country]; ok {
			return true
		}
	}
	for _, re := range m.paths {
		if re.MatchString(path) {
			return true
		}
	}
	for _, ua := range m.userAgents {
		if strings.Contains(lowerUA, ua) {
			return true
		}
	}
	for i := range m.rules {
		if m.rules[i].match(host, path) {
			return true
		}
	}
	return false
}

func (m *flowRuleMatcher) match(host, path string) bool {
	if m.host != "" && !proxy.HostMatch(m.host, host) {
		return false
	}
	if m.pathSet && (m.path == nil || !m.path.MatchString(path)) {
		return false
	}
	return true
}

func parseFlowCIDRs(patterns []string) []*net.IPNet {
	var out []*net.IPNet
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		if !strings.Contains(pattern, "/") {
			ip := net.ParseIP(pattern)
			if ip == nil {
				continue
			}
			bits := 128
			if ip4 := ip.To4(); ip4 != nil {
				ip = ip4
				bits = 32
			}
			mask := net.CIDRMask(bits, bits)
			out = append(out, &net.IPNet{IP: ip.Mask(mask), Mask: mask})
			continue
		}
		if _, network, err := net.ParseCIDR(pattern); err == nil {
			out = append(out, network)
		}
	}
	return out
}

func compileFlowREs(patterns []string) []*regexp.Regexp {
	var out []*regexp.Regexp
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		if re, err := regexp.Compile(pattern); err == nil {
			out = append(out, re)
		}
	}
	return out
}
