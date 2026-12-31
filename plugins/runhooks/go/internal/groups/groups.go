// Package groups 实现「需求组」: 把规则、脚本、设备、域名范围收进一个组,
// 勾选多个组即共同决定抓包分析条件(合并进 capture.Policy), 并汇总每个组的
// 解析/运行报错, 让错误在页面上直接可见、可修正。
package groups

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/GitterBois/runhooks/internal/capture"
	"github.com/GitterBois/runhooks/internal/store"
)

// Device 与外壳 devices.json / capture 选择器共用同一形状。
type Device = store.DeviceAttribution

// Group 是一个需求组(持久化在 <dataDir>/groups.json)。
type Group struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Enabled bool     `json:"enabled"`
	RuleIDs []string `json:"rule_ids"`
	Scripts []string `json:"scripts"`
	// 本组自己新增的规则/脚本(可在组内增删改)。归属显式记录, 不再靠 ID 前缀
	// 猜来源 —— 用户把自定义规则改成任意可读名字时仍能被正确归类。
	CustomRuleIDs []string `json:"custom_rule_ids"`
	CustomScripts []string `json:"custom_scripts"`
	Devices       []Device `json:"devices"`
	DomainMode    string   `json:"domain_mode"` // all|only
	Domains       []string `json:"domains"`
	// CaptureMode 本组代理/记录三态: proxy_record(默认,又代理又记录)、
	// proxy_only(只代理不记录)、off(不代理不记录)。
	CaptureMode string `json:"capture_mode"`
}

// Issue 是组内一个可修正的问题; Source 指明去哪里修。
type Issue struct {
	Source  string `json:"source"` // config|rule|script|subscription|runtime
	Ref     string `json:"ref"`
	Message string `json:"message"`
}

// View 是列表页看到的对象: 组本身 + 实时计算出来的错误。
type View struct {
	Group
	Errors []Issue `json:"errors"`
}

// ScriptIssue 是脚本运行期错误(由 script.Runner 汇总后喂进来)。
type ScriptIssue struct {
	Script  string
	Phase   string
	Message string
	Count   int
}

// Sources 把 groups 与其他包的耦合收窄成只读探测 + 一个应用动作, 便于单测。
type Sources interface {
	RuleExists(id string) bool
	ScriptExists(name string) bool
	ScriptErrors() []ScriptIssue
	SubscriptionIssues(subID string) []string
	Apply(cfg capture.Config) error
	// [v1.7.2.2] 把启用组显式配置的域名并入连接层解密范围。需求组写了
	// 「仅这些域名」却没进 scope, 流量会走隧道直通、连 flow 都不产生,
	// 记录层再怎么判都是 0 会话。返回 error 时组保存失败并回滚。
	ApplyScope(domains []string) error
	// [v1.7.2.2] 把启用组的设备并集同步到引流层 devices.json。需求组里
	// 勾选的设备此前只进 capture-policy.json(记录层), 从没写回外壳用于生成
	// iptables REDIRECT 的 devices.json, 第二台设备的包根本不被引流到引擎。
	ApplyDevices(devices []Device) error
}

// Store 是需求组的并发安全存储。
type Store struct {
	mu     sync.RWMutex
	path   string
	groups []Group
	src    Sources
}

func NewStore(dataDir string, src Sources) (*Store, error) {
	s := &Store{path: filepath.Join(dataDir, "groups.json"), groups: []Group{}, src: src}
	if err := s.load(); err != nil {
		return nil, err
	}
	// 启动时把已有组重新应用到抓包条件(引擎重启后内存态会丢)。
	if err := s.applyLocked(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) load() error {
	b, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var list []Group
	if err := json.Unmarshal(b, &list); err != nil {
		return fmt.Errorf("groups.json: %w", err)
	}
	for i := range list {
		list[i] = normalize(list[i])
	}
	s.groups = list
	return nil
}

func normalize(in Group) Group {
	out := in
	out.Name = strings.TrimSpace(in.Name)
	switch strings.ToLower(strings.TrimSpace(in.DomainMode)) {
	case "only":
		out.DomainMode = "only"
	default:
		out.DomainMode = "all"
	}
	switch strings.ToLower(strings.TrimSpace(in.CaptureMode)) {
	case "proxy_only":
		out.CaptureMode = "proxy_only"
	case "off":
		out.CaptureMode = "off"
	default:
		out.CaptureMode = "proxy_record"
	}
	out.RuleIDs = cleanList(in.RuleIDs)
	out.Scripts = cleanList(in.Scripts)
	out.CustomRuleIDs = cleanList(in.CustomRuleIDs)
	out.CustomScripts = cleanList(in.CustomScripts)
	out.Domains = cleanList(in.Domains)
	out.Devices = cleanDevices(in.Devices)
	if out.ID == "" {
		out.ID = newID()
	}
	return out
}

func cleanList(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || len(v) > 256 || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func cleanDevices(in []Device) []Device {
	seen := map[string]bool{}
	out := make([]Device, 0, len(in))
	for _, d := range in {
		d.IP = strings.TrimSpace(d.IP)
		d.MAC = strings.ToLower(strings.TrimSpace(d.MAC))
		d.Name = strings.TrimSpace(d.Name)
		key := d.IP + "|" + d.MAC + "|" + d.Name
		if key == "||" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, d)
	}
	return out
}

func newID() string {
	b := make([]byte, 5)
	if _, err := rand.Read(b); err != nil {
		return "grp-fallback"
	}
	return "grp-" + hex.EncodeToString(b)
}

func (s *Store) persistLocked() error {
	b, err := json.MarshalIndent(s.groups, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// Effective 把已勾选的组并成一个抓包条件: 各维度取并集(同维 OR), 组间也是并集。
// 只要有一个已启用组选了「全部域名」, 域名维度就放开。
func (s *Store) Effective() capture.Config {
	s.mu.RLock()
	list := append([]Group(nil), s.groups...)
	s.mu.RUnlock()
	return effectiveFrom(list)
}

func effectiveFrom(list []Group) capture.Config {
	cfg := capture.Config{
		Devices: []Device{}, RuleIDs: []string{}, SubscriptionIDs: []string{},
		DomainMode: "all", Domains: []string{}, Groups: []capture.GroupCondition{},
	}
	anyEnabled := false
	domainAll := false
	seenDev := map[string]bool{}
	seenRule := map[string]bool{}
	seenDomain := map[string]bool{}
	for _, g := range list {
		if !g.Enabled {
			continue
		}
		anyEnabled = true
		// [v1.7.2.2] 每个启用组保留一份独立条件(组内 AND, 组间 OR)。
		// 设备不跨组去重 —— 同一台设备属于多个组是合法且常见的。
		cfg.Groups = append(cfg.Groups, capture.GroupCondition{
			Devices:     append([]Device(nil), g.Devices...),
			RuleIDs:     append([]string(nil), g.RuleIDs...),
			DomainMode:  g.DomainMode,
			Domains:     append([]string(nil), g.Domains...),
			CaptureMode: g.CaptureMode,
		})
		for _, d := range g.Devices {
			key := d.IP + "|" + d.MAC + "|" + d.Name
			if !seenDev[key] {
				seenDev[key] = true
				cfg.Devices = append(cfg.Devices, d)
			}
		}
		for _, id := range g.RuleIDs {
			if !seenRule[id] {
				seenRule[id] = true
				cfg.RuleIDs = append(cfg.RuleIDs, id)
			}
		}
		// 只有显式选「全部域名」才放开；「仅这些域名」即使一个都没填也只按空名单处理
		//（不记录任何域名），不再默认全选。admin 2026-12-14 要求去掉「不选=全选」。
		if g.DomainMode == "all" {
			domainAll = true
		} else {
			for _, d := range g.Domains {
				dl := strings.ToLower(d)
				if !seenDomain[dl] {
					seenDomain[dl] = true
					cfg.Domains = append(cfg.Domains, dl)
				}
			}
		}
	}
	cfg.Enabled = anyEnabled
	if !domainAll {
		cfg.DomainMode = "only"
	}
	return cfg
}

func (s *Store) applyLocked() error {
	if s.src == nil {
		return nil
	}
	// [v1.7.2.2] 顺序不能反: 先让组域名进解密白名单、让组设备进引流层,
	// 流量才会进引擎、才会被解密、才会产生 flow; 最后才下发记录层条件。
	// 少任何一步, 记录层修得再对都是 0 会话。
	eff := effectiveFrom(s.groups)
	// 可选扩展：生产 groupsSources 同时门控订阅层域名/规则/脚本。
	// 老 fake/独立工具不实现此接口时保持原行为，避免破坏旧集成。
	if src, ok := s.src.(interface{ ApplySubscriptions([]string) error }); ok {
		if err := src.ApplySubscriptions(effectiveSubscriptionIDs(s.groups)); err != nil {
			return err
		}
	}
	if err := s.src.ApplyScope(effectiveScopeDomains(s.groups)); err != nil {
		return err
	}
	if err := s.src.ApplyDevices(eff.Devices); err != nil {
		return err
	}
	return s.src.Apply(eff)
}

// effectiveSubscriptionIDs 收集启用组引用的订阅。引用既可能来自生成的
// sub-* 规则，也可能只选择了 sub-*.js 脚本（百度订阅就是后者）。
func effectiveSubscriptionIDs(list []Group) []string {
	seen := map[string]bool{}
	var out []string
	for _, g := range list {
		if !g.Enabled {
			continue
		}
		refs := append(append([]string(nil), g.RuleIDs...), g.Scripts...)
		for _, id := range subscriptionIDsOf(refs) {
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	sort.Strings(out)
	return out
}

// [v1.7.2.2] effectiveScopeDomains 收集启用组里 domain_mode=only 的域名并集。
// 选「全部域名」的组不贡献域名: 它们不收窄白名单, 也绝不会因为一个组的
// 「全部」就把全局解密放开(那会打挂证书固定类 App, 违背解密范围最小化)。
func effectiveScopeDomains(list []Group) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, g := range list {
		// off(不代理不记录)组的域名不进解密白名单 —— 该组流量直接 bypass。
		if !g.Enabled || g.DomainMode != "only" || g.CaptureMode == "off" {
			continue
		}
		for _, d := range g.Domains {
			d = strings.ToLower(strings.TrimSpace(d))
			if d == "" || seen[d] {
				continue
			}
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

// List 返回归一化后的组(不含实时错误)。
func (s *Store) List() []Group {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Group(nil), s.groups...)
}

func (s *Store) Get(id string) (Group, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, g := range s.groups {
		if g.ID == id {
			return g, true
		}
	}
	return Group{}, false
}

// Views 返回带实时错误的列表, 错误按组聚合且稳定排序。
func (s *Store) Views() []View {
	s.mu.RLock()
	list := append([]Group(nil), s.groups...)
	s.mu.RUnlock()
	out := make([]View, 0, len(list))
	for _, g := range list {
		out = append(out, View{Group: g, Errors: s.issues(g)})
	}
	return out
}

// issues 汇总一个组的所有「运行/解析报错」: 配置不完整、引用失效、脚本运行
// 异常、以及该组引用的订阅在拉取/解析/脚本抓取阶段留下的错误。
func (s *Store) issues(g Group) []Issue {
	out := []Issue{}
	if strings.TrimSpace(g.Name) == "" {
		out = append(out, Issue{Source: "config", Ref: g.ID, Message: "需求组未命名"})
	}
	if g.DomainMode == "only" && len(g.Domains) == 0 {
		// 新语义(admin 2026-12-14): 空名单不是「条件失效/全选」，而是「一个域名都不记录」。
		out = append(out, Issue{Source: "config", Ref: g.ID, Message: "「仅这些域名」未填域名：当前不记录任何域名；如需全部域名请显式选「全部域名」"})
	}
	if len(g.RuleIDs) == 0 && len(g.Scripts) == 0 {
		out = append(out, Issue{Source: "config", Ref: g.ID, Message: "组内没有规则也没有脚本，勾选后不会改写任何流量"})
	}
	if s.src == nil {
		return out
	}
	for _, id := range g.RuleIDs {
		if !s.src.RuleExists(id) {
			out = append(out, Issue{Source: "rule", Ref: id, Message: "引用的规则不存在或已被删除"})
		}
	}
	for _, name := range g.Scripts {
		if !s.src.ScriptExists(name) {
			out = append(out, Issue{Source: "script", Ref: name, Message: "引用的脚本不存在"})
		}
	}
	for _, e := range s.src.ScriptErrors() {
		for _, name := range g.Scripts {
			if e.Script == name {
				msg := fmt.Sprintf("脚本运行报错(%s): %s", e.Phase, e.Message)
				if e.Count > 1 {
					msg += fmt.Sprintf(" ×%d", e.Count)
				}
				out = append(out, Issue{Source: "runtime", Ref: name, Message: msg})
				break
			}
		}
	}
	for _, subID := range subscriptionIDsOf(g.RuleIDs) {
		for _, msg := range s.src.SubscriptionIssues(subID) {
			out = append(out, Issue{Source: "subscription", Ref: subID, Message: msg})
		}
	}
	return out
}

// subscriptionIDsOf 从 sub- 规则 ID 反推订阅 ID, 与 capture.subscriptionFromRule 同构。
func subscriptionIDsOf(ruleIDs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, id := range ruleIDs {
		if !strings.HasPrefix(id, "sub-") {
			continue
		}
		rest := strings.TrimPrefix(id, "sub-")
		i := strings.LastIndex(rest, "-")
		if i <= 0 {
			continue
		}
		subID := rest[:i]
		if !seen[subID] {
			seen[subID] = true
			out = append(out, subID)
		}
	}
	sort.Strings(out)
	return out
}

func (s *Store) Create(in Group) (Group, error) {
	g := normalize(in)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.groups {
		if existing.ID == g.ID {
			return Group{}, fmt.Errorf("需求组 ID 已存在")
		}
	}
	s.groups = append(s.groups, g)
	if err := s.persistLocked(); err != nil {
		s.groups = s.groups[:len(s.groups)-1]
		return Group{}, err
	}
	if err := s.applyLocked(); err != nil {
		return Group{}, err
	}
	return g, nil
}

func (s *Store) Update(id string, in Group) (Group, error) {
	g := normalize(in)
	g.ID = id
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i := range s.groups {
		if s.groups[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Group{}, fmt.Errorf("需求组不存在")
	}
	old := s.groups[idx]
	s.groups[idx] = g
	if err := s.persistLocked(); err != nil {
		s.groups[idx] = old
		return Group{}, err
	}
	if err := s.applyLocked(); err != nil {
		return Group{}, err
	}
	return g, nil
}

func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.groups {
		if s.groups[i].ID != id {
			continue
		}
		old := append([]Group(nil), s.groups...)
		s.groups = append(s.groups[:i], s.groups[i+1:]...)
		if err := s.persistLocked(); err != nil {
			s.groups = old
			return err
		}
		return s.applyLocked()
	}
	return fmt.Errorf("需求组不存在")
}

// [v1.7.2.36] 需求组自定义规则与公共规则库分离的归属判定:
// 显式登记(custom_rule_ids) ∪ 旧版 grp- 前缀兜底(登记在 rule_ids 里)。
// 公共规则库 /api/rules 默认只返回不属于任何需求组的规则; 带 ?group=<gid>
// 时额外返回该组的自定义规则; 组外一律 404。

// RuleOwnedBy 判断规则 id 是否归属该需求组。
func RuleOwnedBy(g Group, id string) bool {
	for _, x := range g.CustomRuleIDs {
		if x == id {
			return true
		}
	}
	for _, x := range g.RuleIDs {
		if x == id && strings.HasPrefix(x, "grp-") {
			return true
		}
	}
	return false
}

// OwnedRuleIDs 返回所有需求组自定义规则的 id 集合(跨组汇总)。
func OwnedRuleIDs(list []Group) map[string]bool {
	out := map[string]bool{}
	for _, g := range list {
		for _, id := range g.CustomRuleIDs {
			out[id] = true
		}
		for _, id := range g.RuleIDs {
			if strings.HasPrefix(id, "grp-") {
				out[id] = true
			}
		}
	}
	return out
}

// RuleOwner 返回拥有该自定义规则的需求组 id(无归属返回 "")。
func RuleOwner(list []Group, id string) string {
	for _, g := range list {
		if RuleOwnedBy(g, id) {
			return g.ID
		}
	}
	return ""
}
