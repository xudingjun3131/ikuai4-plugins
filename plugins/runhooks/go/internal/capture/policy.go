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

	known           []Device
	onConfigChange  func() // [devices-source] Set 成功后广播，通知前端刷新设备清单
	knownCheck      time.Time
	knownMod   time.Time
	knownSize  int64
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
