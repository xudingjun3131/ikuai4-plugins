// Package capture implements persistent conditional capture and flow attribution.
package capture

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/GitterBois/runhooks/internal/store"
)

// Device is the selector/identity shape shared with the plugin devices.json.
type Device = store.DeviceAttribution

// Config selects flows to retain. Dimensions are ANDed; values within one
// dimension are ORed. Empty dimensions and Enabled=false do not filter.
// [groups v1.6] DomainMode/Domains 是需求组带进来的域名维度: "all"(默认) 不按域名
// 过滤, "only" 时只保留命中 Domains 的会话。
type Config struct {
	Enabled         bool     `json:"enabled"`
	Devices         []Device `json:"devices"`
	RuleIDs         []string `json:"rule_ids"`
	SubscriptionIDs []string `json:"subscription_ids"`
	DomainMode      string   `json:"domain_mode,omitempty"`
	Domains         []string `json:"domains,omitempty"`

	// [v1.7.2.2] 独立需求组条件。非空时 Attribut 以它为准: 组内各维度 AND,
	// 组间 OR —— 不能再把所有启用组 union 成一个全局 AND, 那会让 A 组的规则
	// 去约束 B 组的设备流量, 两组都出不了会话。置空时退回上面的合并条件,
	// 兼容 /api/capture/policy 手工配置与升级前的旧 capture-policy.json。
	Groups []GroupCondition `json:"groups,omitempty"`
}

// GroupCondition 是一个需求组自己的抓包条件(组内 AND)。
// 设备在各组之间可以重叠: 每组独立判定, 互不干扰。
type GroupCondition struct {
	Devices         []Device `json:"devices,omitempty"`
	RuleIDs         []string `json:"rule_ids,omitempty"`
	SubscriptionIDs []string `json:"subscription_ids,omitempty"`
	DomainMode      string   `json:"domain_mode,omitempty"`
	Domains         []string `json:"domains,omitempty"`
	// CaptureMode 是本组的代理/记录三态: proxy_record(默认,又代理又记录)、
	// proxy_only(只代理不记录)、off(不代理不记录)。off 组域名不进解密白名单。
	CaptureMode string `json:"capture_mode,omitempty"`
}

type RuleMatcher interface {
	MatchRules(host, path, method string) []string
}

type SubscriptionMatcher interface {
	MatchFlow(host, path, userAgent, dstIP string) []string
}

// Policy is safe for concurrent proxy and MCP/API callers.
type Policy struct {
	mu          sync.RWMutex
	cfg         Config
	path        string
	devicesPath string
	rules       RuleMatcher
	subs        SubscriptionMatcher

	known          []Device
	onConfigChange func() // [devices-source] Set 成功后广播，通知前端刷新设备清单
	knownCheck     time.Time
	knownMod       time.Time
	knownSize      int64
}

func NewPolicy(dataDir, devicesPath string, rules RuleMatcher) (*Policy, error) {
	p := &Policy{
		path:        filepath.Join(dataDir, "capture-policy.json"),
		devicesPath: devicesPath,
		rules:       rules,
	}
	if err := p.load(); err != nil {
		return nil, err
	}
	return p, nil
}

func emptyConfig() Config {
	return Config{
		Devices: []Device{}, RuleIDs: []string{}, SubscriptionIDs: []string{},
		DomainMode: "all", Domains: []string{},
	}
}

func (p *Policy) load() error {
	p.cfg = emptyConfig()
	b, err := os.ReadFile(p.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var cfg Config
	if err := json.Unmarshal(b, &cfg); err != nil {
		return fmt.Errorf("capture-policy.json: %w", err)
	}
	cfg, err = normalizeConfig(cfg)
	if err != nil {
		return err
	}
	p.cfg = cfg
	return nil
}

func normalizeConfig(in Config) (Config, error) {
	out := emptyConfig()
	out.Enabled = in.Enabled
	if len(in.Devices) > 4096 || len(in.RuleIDs) > 4096 || len(in.SubscriptionIDs) > 4096 {
		return out, fmt.Errorf("too many capture selectors")
	}
	for _, d := range in.Devices {
		d.IP = strings.TrimSpace(d.IP)
		d.MAC = strings.ToLower(strings.TrimSpace(d.MAC))
		d.Name = strings.TrimSpace(d.Name)
		if d.IP == "" && d.MAC == "" && d.Name == "" {
			return out, fmt.Errorf("device selector requires ip, mac or name")
		}
		if d.IP != "" && net.ParseIP(d.IP) == nil {
			return out, fmt.Errorf("invalid device ip %q", d.IP)
		}
		if d.MAC != "" {
			if _, err := net.ParseMAC(d.MAC); err != nil {
				return out, fmt.Errorf("invalid device mac %q", d.MAC)
			}
		}
		if len(d.Name) > 128 {
			return out, fmt.Errorf("device name too long")
		}
		out.Devices = append(out.Devices, d)
	}
	if len(in.Domains) > 4096 {
		return out, fmt.Errorf("too many domain selectors")
	}
	switch strings.ToLower(strings.TrimSpace(in.DomainMode)) {
	case "", "all":
		out.DomainMode = "all"
	case "only":
		out.DomainMode = "only"
	default:
		return out, fmt.Errorf("invalid domain_mode %q", in.DomainMode)
	}
	out.Domains = make([]string, 0, len(in.Domains))
	seenDomain := map[string]bool{}
	for _, d := range in.Domains {
		d = strings.ToLower(strings.TrimSpace(d))
		if d == "" || len(d) > 256 || seenDomain[d] {
			continue
		}
		seenDomain[d] = true
		out.Domains = append(out.Domains, d)
	}
	var err error
	if out.RuleIDs, err = normalizeIDs(in.RuleIDs); err != nil {
		return out, err
	}
	if out.SubscriptionIDs, err = normalizeIDs(in.SubscriptionIDs); err != nil {
		return out, err
	}
	// [v1.7.2.2] 组条件按同样的规则归一化(设备/IP/域名/ID 合法性), 但每组
	// 独立保留, 不在这里做跨组合并 —— 那是导致组间交叉约束的老错误。
	out.Groups, err = normalizeGroups(in.Groups)
	if err != nil {
		return out, err
	}
	return out, nil
}

// normalizeGroups 逐个归一化需求组条件。复用 normalizeConfig 的字段校验,
// 避免两套校验规则漂移。
func normalizeGroups(in []GroupCondition) ([]GroupCondition, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]GroupCondition, 0, len(in))
	for _, g := range in {
		c, err := normalizeConfig(Config{
			Devices: g.Devices, RuleIDs: g.RuleIDs,
			SubscriptionIDs: g.SubscriptionIDs,
			DomainMode:      g.DomainMode, Domains: g.Domains,
		})
		if err != nil {
			return nil, err
		}
		out = append(out, GroupCondition{
			Devices: c.Devices, RuleIDs: c.RuleIDs,
			SubscriptionIDs: c.SubscriptionIDs,
			DomainMode:      c.DomainMode, Domains: c.Domains,
			CaptureMode: g.CaptureMode,
		})
	}
	return out, nil
}

func normalizeIDs(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, id := range in {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if len(id) > 256 {
			return nil, fmt.Errorf("selector id too long")
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

func (p *Policy) Get() Config {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return cloneConfig(p.cfg)
}

func cloneConfig(in Config) Config {
	out := in
	out.Devices = append([]Device(nil), in.Devices...)
	out.RuleIDs = append([]string(nil), in.RuleIDs...)
	out.SubscriptionIDs = append([]string(nil), in.SubscriptionIDs...)
	out.Domains = append([]string(nil), in.Domains...)
	if out.Devices == nil {
		out.Devices = []Device{}
	}
	if out.RuleIDs == nil {
		out.RuleIDs = []string{}
	}
	if out.SubscriptionIDs == nil {
		out.SubscriptionIDs = []string{}
	}
	if out.Domains == nil {
		out.Domains = []string{}
	}
	if len(in.Groups) > 0 {
		out.Groups = make([]GroupCondition, 0, len(in.Groups))
		for _, g := range in.Groups {
			cg := g
			cg.Devices = append([]Device(nil), g.Devices...)
			cg.RuleIDs = append([]string(nil), g.RuleIDs...)
			cg.SubscriptionIDs = append([]string(nil), g.SubscriptionIDs...)
			cg.Domains = append([]string(nil), g.Domains...)
			out.Groups = append(out.Groups, cg)
		}
	}
	if out.DomainMode == "" {
		out.DomainMode = "all"
	}
	return out
}

func (p *Policy) Set(in Config) (Config, error) {
	cfg, err := normalizeConfig(in)
	if err != nil {
		return Config{}, err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return Config{}, err
	}
	if err := os.MkdirAll(filepath.Dir(p.path), 0o700); err != nil {
		return Config{}, err
	}
	tmp := p.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return Config{}, err
	}
	if err := os.Rename(tmp, p.path); err != nil {
		return Config{}, err
	}
	p.mu.Lock()
	p.cfg = cfg
	cb := p.onConfigChange
	p.mu.Unlock()
	if cb != nil {
		cb()
	}
	return cloneConfig(cfg), nil
}

// SetOnConfigChange wires the config-change broadcaster (SSE devices.changed).
func (p *Policy) SetOnConfigChange(fn func()) {
	p.mu.Lock()
	p.onConfigChange = fn
	p.mu.Unlock()
}

// SetSubscriptionMatcher wires the manager after subscription initialization.
func (p *Policy) SetSubscriptionMatcher(m SubscriptionMatcher) {
	p.mu.Lock()
	p.subs = m
	p.mu.Unlock()
}

// KnownDevices returns the service device table plus policy-only selectors.
func (p *Policy) KnownDevices() []Device {
	known := p.knownDevices()
	cfg := p.Get()
	out := append([]Device(nil), known...)
	seen := map[string]bool{}
	for _, d := range known {
		seen[d.IP+"|"+d.MAC+"|"+d.Name] = true
	}
	for _, d := range cfg.Devices {
		key := d.IP + "|" + d.MAC + "|" + d.Name
		if !seen[key] {
			seen[key] = true
			out = append(out, d)
		}
	}
	if out == nil {
		out = []Device{}
	}
	return out
}

func (p *Policy) knownDevices() []Device {
	p.mu.RLock()
	path, last, mod, size := p.devicesPath, p.knownCheck, p.knownMod, p.knownSize
	known := append([]Device(nil), p.known...)
	p.mu.RUnlock()
	if path == "" || time.Since(last) < 2*time.Second {
		if known == nil {
			known = []Device{}
		}
		return known
	}
	st, err := os.Stat(path)
	p.mu.Lock()
	p.knownCheck = time.Now()
	p.mu.Unlock()
	if err != nil || (st.ModTime() == mod && st.Size() == size) {
		if known == nil {
			known = []Device{}
		}
		return known
	}
	b, err := os.ReadFile(path)
	if err == nil {
		var list []Device
		if json.Unmarshal(b, &list) == nil {
			if normalized, e := normalizeConfig(Config{Devices: list}); e == nil {
				known = normalized.Devices
				p.mu.Lock()
				p.known, p.knownMod, p.knownSize = append([]Device(nil), known...), st.ModTime(), st.Size()
				p.mu.Unlock()
			}
		}
	}
	if known == nil {
		known = []Device{}
	}
	return known
}

func clientIP(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(strings.TrimSpace(addr), "[]")
}

func hostOf(f *store.Flow) string {
	if f.Domain != "" {
		return f.Domain
	}
	if u, err := url.Parse(f.Request.URL); err == nil {
		return u.Hostname()
	}
	return ""
}

func pathOf(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Path != "" {
		return u.Path
	}
	return raw
}

func header(f *store.Flow, key string) string {
	for k, values := range f.Request.Headers {
		if strings.EqualFold(k, key) && len(values) > 0 {
			return values[0]
		}
	}
	return ""
}

func sameDevice(selector Device, ip string, known *Device) bool {
	if selector.IP != "" && selector.IP != ip {
		return false
	}
	if selector.MAC != "" && (known == nil || !strings.EqualFold(selector.MAC, known.MAC)) {
		return false
	}
	if selector.Name != "" && (known == nil || selector.Name != known.Name) {
		return false
	}
	return selector.IP != "" || selector.MAC != "" || selector.Name != ""
}

func matchingDevice(ip string, cfgDevices []Device, known []Device) (Device, bool, bool) {
	var knownMatch *Device
	for i := range known {
		if known[i].IP != "" && known[i].IP == ip {
			knownMatch = &known[i]
			break
		}
	}
	for _, selector := range cfgDevices {
		if sameDevice(selector, ip, knownMatch) {
			d := selector
			if knownMatch != nil {
				if d.IP == "" {
					d.IP = knownMatch.IP
				}
				if d.MAC == "" {
					d.MAC = knownMatch.MAC
				}
				if d.Name == "" {
					d.Name = knownMatch.Name
				}
			}
			if d.IP == "" {
				d.IP = ip
			}
			return d, true, true
		}
	}
	if knownMatch != nil {
		return *knownMatch, true, false
	}
	return Device{IP: ip}, false, false
}

func intersects(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	seen := make(map[string]bool, len(a))
	for _, v := range a {
		seen[v] = true
	}
	for _, v := range b {
		if seen[v] {
			return true
		}
	}
	return false
}

// [groups v1.6] 域名维度匹配: 支持精确、*.example.com、.example.com 后缀三种写法。
// 大小写不敏感; 空模式列表视为不过滤。
func domainsContain(patterns []string, host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return false
	}
	for _, raw := range patterns {
		p := strings.ToLower(strings.TrimSpace(raw))
		p = strings.TrimPrefix(p, "*")
		p = strings.TrimPrefix(p, ".")
		if p == "" {
			continue
		}
		if host == p || strings.HasSuffix(host, "."+p) {
			return true
		}
	}
	return false
}

func subscriptionFromRule(id string) string {
	if !strings.HasPrefix(id, "sub-") {
		return ""
	}
	rest := strings.TrimPrefix(id, "sub-")
	i := strings.LastIndex(rest, "-")
	if i <= 0 {
		return ""
	}
	return rest[:i]
}

// Attribut enriches f and reports whether it should be retained. Forwarding is
// never blocked by this decision; it runs only at the engine record boundary.
func (p *Policy) Attribut(f *store.Flow) bool {
	if f == nil {
		return false
	}
	cfg := p.Get()
	p.mu.RLock()
	rules, subs := p.rules, p.subs
	p.mu.RUnlock()
	known := p.knownDevices()
	device, _, selected := matchingDevice(clientIP(f.ClientAddr), cfg.Devices, known)
	f.Attribution.Device = device
	f.Attribution.RuleIDs = []string{}
	f.Attribution.SubscriptionIDs = []string{}
	host, path := hostOf(f), pathOf(f.Request.URL)
	if rules != nil {
		f.Attribution.RuleIDs = rules.MatchRules(host, path, f.Request.Method)
		if f.Attribution.RuleIDs == nil {
			f.Attribution.RuleIDs = []string{}
		}
	}
	if subs != nil {
		f.Attribution.SubscriptionIDs = subs.MatchFlow(host, path, header(f, "User-Agent"), f.DstIP)
		if f.Attribution.SubscriptionIDs == nil {
			f.Attribution.SubscriptionIDs = []string{}
		}
	}
	seen := map[string]bool{}
	for _, id := range f.Attribution.SubscriptionIDs {
		seen[id] = true
	}
	for _, id := range f.Attribution.RuleIDs {
		if sub := subscriptionFromRule(id); sub != "" && !seen[sub] {
			seen[sub] = true
			f.Attribution.SubscriptionIDs = append(f.Attribution.SubscriptionIDs, sub)
		}
	}
	if !cfg.Enabled {
		return true
	}
	// [v1.7.2.2] 需求组彼此独立: 组内各维度 AND, 组间 OR。
	// 每条流只要命中任意一个启用组的完整条件就保留; 某个组自己的规则/订阅/
	// 域名不得去约束另一个组的设备流量。设备可在多个组间重叠。
	if len(cfg.Groups) > 0 {
		for _, g := range cfg.Groups {
			if groupMatches(g, f, known, host) {
				return true
			}
		}
		return false
	}
	// 无组条件(升级前的旧 capture-policy.json / /api/capture/policy 手工配置):
	// 保持原来的合并条件语义, 避免行为回退。
	if len(cfg.Devices) > 0 && !selected {
		return false
	}
	if len(cfg.RuleIDs) > 0 && !intersects(cfg.RuleIDs, f.Attribution.RuleIDs) {
		return false
	}
	if len(cfg.SubscriptionIDs) > 0 && !intersects(cfg.SubscriptionIDs, f.Attribution.SubscriptionIDs) {
		return false
	}
	// only 模式下空名单 = 一个域名都不选 = 不记录任何流（不再退回全选）
	if cfg.DomainMode == "only" && !domainsContain(cfg.Domains, host) {
		return false
	}
	return true
}

// AttributWithGroup 在 Attribut 之外返回是否由某个需求组完整命中。
// 引擎用它避免「无关订阅的全局记录白名单」在组匹配前截杀组内流量。
func (p *Policy) AttributWithGroup(f *store.Flow) (bool, bool) {
	keep := p.Attribut(f)
	if !keep {
		return false, false
	}
	cfg := p.Get()
	if cfg.Enabled && len(cfg.Groups) > 0 {
		known := p.knownDevices()
		host := hostOf(f)
		for _, g := range cfg.Groups {
			if groupMatches(g, f, known, host) {
				return true, true
			}
		}
	}
	return keep, false
}

// GroupCaptureMode 返回完整命中本条流的需求组的代理/记录三态。
// 命中返回该组 capture_mode(proxy_record/proxy_only/off)与 true; 未命中返回空串与 false。
// 用于 Engine.record 按组决定记录行为: proxy_only/off 组只代理(或不代理)但不落库。
//
// [v1.7.2.24] 一条流可能同时命中多个组(组间 OR, 设备可跨组重叠)。旧实现
// 返回「第一个命中组」的模式, 结果取决于组在列表里的顺序 —— 同一份配置换个
// 顺序, 一条流可能从「不记录」变成「记录」。现改为取所有命中组里**最严格**的
// 模式: off(不代理不记录) > proxy_only(只代理不记录) > proxy_record(又代理又记录)。
// 显式排除优先于隐式包含, 且与组顺序无关。
func (p *Policy) GroupCaptureMode(f *store.Flow) (string, bool) {
	cfg := p.Get()
	if !cfg.Enabled || len(cfg.Groups) == 0 {
		return "", false
	}
	known := p.knownDevices()
	host := hostOf(f)
	mode := ""
	matched := false
	for _, g := range cfg.Groups {
		if !groupMatches(g, f, known, host) {
			continue
		}
		m := g.CaptureMode
		if m == "" {
			m = "proxy_record"
		}
		if !matched || captureModeRank(m) > captureModeRank(mode) {
			mode = m
			matched = true
		}
	}
	return mode, matched
}

// captureModeRank 给三态排序: 数字越大越严格。用于多条组命中时取最严格者。
func captureModeRank(mode string) int {
	switch mode {
	case "off":
		return 3
	case "proxy_only":
		return 2
	default: // proxy_record
		return 1
	}
}

// [v1.7.2.24] GroupOffBypass 判定 (客户端IP, 域名) 是否落在某个「不代理不记录」
// (off) 组里。命中即该连接必须隧道直通 —— 不解密、不改写、不落库, 即「真·不代理」。
//
// 只用「设备 × 域名」两个维度: 连接层判定发生在 TLS 握手之前, 拿不到
// path/method/UA, 无法评估组内的规则与订阅条件(那是请求级判断)。off 组的
// 语义是「本组流量直接放行」, 所以组内规则条件只影响记录层归属, 不影响连接层
// 排除 —— 否则 off 组一旦选中规则就退化成「只代理不记录」, 又回到老问题。
//
// off 优先于任何非 off 组: 同一 (设备,域名) 同时命中 off 组与别的组时以 off 为准。
//
// domain_mode 为 all(选「全部域名」)的 off 组在连接层不生效: 那类组没有明确域名
// 清单, 无法界定「本组流量」; 它的「不记录」语义仍由记录层按三态执行。
func (p *Policy) GroupOffBypass(clientIP, host string) bool {
	cfg := p.Get()
	if !cfg.Enabled || len(cfg.Groups) == 0 {
		return false
	}
	if clientIP == "" || host == "" {
		return false
	}
	host = normalizeHost(host)
	if host == "" {
		return false
	}
	known := p.knownDevices()
	for _, g := range cfg.Groups {
		if g.CaptureMode != "off" {
			continue
		}
		if groupOffMatches(g, clientIP, host, known) {
			return true
		}
	}
	return false
}

// normalizeHost 域名维度只认主机名: 去掉 "host:port" 的端口与 IPv6 方括号,
// 并统一小写。CONNECT 目标带端口(":443"), 不剥掉就永远匹配不上域名清单。
func normalizeHost(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	if hp, _, err := net.SplitHostPort(h); err == nil {
		return strings.Trim(hp, "[]")
	}
	return strings.Trim(h, "[]")
}

// groupOffMatches 判定 (客户端IP, 域名) 是否落在某个 off 组的设备×域名范围内。
// 只看这两个维度(连接层可判定的全部信息), 不看规则/订阅条件。
func groupOffMatches(g GroupCondition, clientIP, host string, known []Device) bool {
	if g.DomainMode != "only" || len(g.Domains) == 0 {
		return false
	}
	if len(g.Devices) > 0 {
		if _, _, selected := matchingDevice(clientIP, g.Devices, known); !selected {
			return false
		}
	}
	return domainsContain(g.Domains, host)
}

// groupMatches 判定一条流是否满足某个需求组(组内 AND)。空维度不过滤;
// "only 域名 + 空名单" 按 admin 定稿语义 = 该组不记录任何域名。
func groupMatches(g GroupCondition, f *store.Flow, known []Device, host string) bool {
	if len(g.Devices) > 0 {
		_, _, selected := matchingDevice(clientIP(f.ClientAddr), g.Devices, known)
		if !selected {
			return false
		}
	}
	if len(g.RuleIDs) > 0 && !intersects(g.RuleIDs, f.Attribution.RuleIDs) {
		return false
	}
	if len(g.SubscriptionIDs) > 0 && !intersects(g.SubscriptionIDs, f.Attribution.SubscriptionIDs) {
		return false
	}
	if g.DomainMode == "only" && !domainsContain(g.Domains, host) {
		return false
	}
	return true
}
