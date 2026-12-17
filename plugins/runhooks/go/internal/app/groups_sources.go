package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/GitterBois/runhooks/internal/capture"
	"github.com/GitterBois/runhooks/internal/groups"
	"github.com/GitterBois/runhooks/internal/proxy"
	"github.com/GitterBois/runhooks/internal/rules"
	"github.com/GitterBois/runhooks/internal/script"
	"github.com/GitterBois/runhooks/internal/subscription"
)

// groupsSources 把需求组需要的「只读探测」和「条件下发」接到现有各组件上。
// 组本身不直接依赖这些包, 便于单测与后续替换。
type groupsSources struct {
	chain         *rules.Chain
	gallery       *script.Gallery
	runner        *script.Runner
	subs          *subscription.Manager
	capture       *capture.Policy
	scope         *proxy.ScopeStore
	devicesPath   string // [v1.7.2.2] 外壳 devices.json 路径(-devices-file)
	rulesFlagPath string // [v1.7.2.2] 外壳 rules_on 标记, 删除它触发 iptables 重建
}

func (s *groupsSources) RuleExists(id string) bool {
	for _, r := range s.chain.List() {
		if r.ID == id {
			return true
		}
	}
	return false
}

func (s *groupsSources) ScriptExists(name string) bool {
	for _, n := range s.gallery.ListInstalled() {
		if n == name {
			return true
		}
	}
	return false
}

func (s *groupsSources) ScriptErrors() []groups.ScriptIssue {
	errs := s.runner.Errors()
	out := make([]groups.ScriptIssue, 0, len(errs))
	for _, e := range errs {
		out = append(out, groups.ScriptIssue{
			Script: e.Script, Phase: e.Phase, Message: e.Message, Count: e.Count,
		})
	}
	return out
}

// SubscriptionIssues 把某条订阅的拉取失败、解析跳过、适配降级、脚本抓取失败
// 汇总成人话, 直接显示在引用了它的需求组上。
func (s *groupsSources) SubscriptionIssues(subID string) []string {
	sub, ok := s.subs.Get(subID)
	if !ok {
		return []string{"引用的订阅已不存在，请重新选择订阅规则"}
	}
	var out []string
	if sub.LastError != "" {
		out = append(out, "订阅拉取/解析失败: "+sub.LastError)
	}
	if parsed, err := s.subs.ParsedOf(subID); err != nil {
		out = append(out, "订阅解析结果读取失败: "+err.Error())
	} else if parsed != nil {
		if parsed.Skipped > 0 {
			out = append(out, fmt.Sprintf("订阅有 %d 行未识别被跳过", parsed.Skipped))
		}
		for i, w := range parsed.Warnings {
			if i >= 5 {
				out = append(out, fmt.Sprintf("另有 %d 条解析提示未展开", len(parsed.Warnings)-5))
				break
			}
			out = append(out, "解析提示: "+w)
		}
		for _, sc := range parsed.Scripts {
			if sc.FetchErr != "" {
				out = append(out, fmt.Sprintf("脚本 %s 抓取失败: %s", sc.Name, sc.FetchErr))
			}
		}
	}
	return out
}

func (s *groupsSources) Apply(cfg capture.Config) error {
	if _, err := s.capture.Set(cfg); err != nil {
		return err
	}
	// 需求组是规则唯一启用源：只启用当前有效组选中的规则，其他一律停用。
	return s.chain.SetActiveRules(cfg.RuleIDs)
}

// ApplySubscriptions 同步订阅产物的激活集合。订阅 Enabled 只控制更新，
// 不能让已被关闭需求组的域名/脚本继续留在连接层。
func (s *groupsSources) ApplySubscriptions(ids []string) error {
	if s.subs == nil {
		return nil
	}
	return s.subs.SetActiveSubscriptions(ids)
}

// [v1.7.2.2] ApplyScope 把启用组显式点名的域名并入连接层解密白名单。
// 只收集 domain_mode=only 的组: 选「全部域名」的组不追加域名(否则会把
// 白名单意外收窄成那几个域名, 反而漏抓)。组保存失败时整条回滚。
func (s *groupsSources) ApplyScope(domains []string) error {
	if s.scope == nil {
		return nil
	}
	return s.scope.SetGroupDomains(domains)
}

// [v1.7.2.2] ApplyDevices 把启用组的设备并集同步到引流层 devices.json。
// 需求组此前只写 capture-policy.json(记录层), 而 iptables REDIRECT 由外壳
// 按 devices.json 生成 —— 第二台设备的包从未被引流到引擎, 会话恒 0。
// 采用「并集追加、不删用户已有设备」: devices.json 里用户在设置页勾选、
// 不属于任何需求组的设备保留, 避免覆盖用户配置。内容无变化时不写文件、
// 不撤 rules_on 标记(启动重放不会抖动规则)。
// 引擎只改数据文件 + 撤标记; iptables 仍由外壳 watchdog 单一 owner 重建,
// 不新增第二个 owner(双 owner 互相撤建会抖动成抓包恒 0)。
func (s *groupsSources) ApplyDevices(devices []capture.Device) error {
	if s.devicesPath == "" {
		return nil
	}
	// [v1.7.2.3] 账本: 记录上一轮由需求组写入 devices.json 的设备键(IP 优先)。
	// 1.7.2.2 只做「并集追加/补全」, 从不做差集移除 —— 需求组取消勾选某设备后
	// devices.json 仍留着它, 外壳 iptables 继续 REDIRECT 它的 80/443 到引擎;
	// 而记录层已不把它归入任何启用组, 引擎判定 bypass(transparent) 走隧道直连,
	// 直连超时 -> 该设备所有网站打不开。这里用账本做差集: 只移除「上轮组带入、
	// 本轮不再需要」的设备, 用户手工勾选(不在账本里)的设备一律保留。
	ledger := filepath.Join(filepath.Dir(s.devicesPath), "group_devices.json")
	keyOf := func(d capture.Device) string {
		if ip := strings.TrimSpace(d.IP); ip != "" {
			return "ip:" + ip
		}
		if mac := strings.ToLower(strings.TrimSpace(d.MAC)); mac != "" {
			return "mac:" + mac
		}
		return "name:" + strings.TrimSpace(d.Name)
	}
	prev := map[string]bool{}
	if b, err := os.ReadFile(ledger); err == nil {
		var keys []string
		if json.Unmarshal(b, &keys) == nil {
			for _, k := range keys {
				prev[k] = true
			}
		}
	}
	var existing []capture.Device
	if b, err := os.ReadFile(s.devicesPath); err == nil {
		if json.Unmarshal(b, &existing) != nil {
			existing = nil // 坏文件按空处理, 由本次写入修复
		}
	}
	// 当前组设备并集: 规范化 + 按主键去重
	curDevs := make([]capture.Device, 0, len(devices))
	curKeys := map[string]bool{}
	for _, d := range devices {
		d.IP = strings.TrimSpace(d.IP)
		d.MAC = strings.ToLower(strings.TrimSpace(d.MAC))
		d.Name = strings.TrimSpace(d.Name)
		k := keyOf(d)
		if k == "name:" {
			continue
		}
		if curKeys[k] {
			continue
		}
		curKeys[k] = true
		curDevs = append(curDevs, d)
	}
	// merged: 先按保留集过滤 existing, 再并入 curDevs 中缺失的
	merged := make([]capture.Device, 0, len(existing)+len(curDevs))
	idx := map[string]int{}
	for _, d := range existing {
		k := keyOf(d)
		if k == "name:" {
			continue
		}
		if prev[k] && !curKeys[k] {
			continue // 上轮由组带入、本轮已取消 -> 从引流层移除
		}
		if _, ok := idx[k]; ok {
			continue
		}
		idx[k] = len(merged)
		merged = append(merged, d)
	}
	for _, d := range curDevs {
		k := keyOf(d)
		if at, ok := idx[k]; ok {
			if merged[at].MAC == "" {
				merged[at].MAC = d.MAC
			}
			if merged[at].Name == "" {
				merged[at].Name = d.Name
			}
			if merged[at].IP == "" {
				merged[at].IP = d.IP
			}
			continue
		}
		idx[k] = len(merged)
		merged = append(merged, d)
	}
	// 账本先落盘(即使 devices.json 内容未变也要更新, 保证下次差集基线正确)
	keys := make([]string, 0, len(curKeys))
	for k := range curKeys {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lb, _ := json.Marshal(keys)
	lb = append(lb, '\n')
	if old, err := os.ReadFile(ledger); err != nil || !bytes.Equal(old, lb) {
		_ = os.MkdirAll(filepath.Dir(ledger), 0o700)
		if err := os.WriteFile(ledger, lb, 0o600); err != nil {
			return err
		}
	}
	// devices.json 原子写; 内容未变不撤标记(启动重放不抖动 iptables)
	b, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if cur, err := os.ReadFile(s.devicesPath); err == nil && bytes.Equal(cur, b) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.devicesPath), 0o700); err != nil {
		return err
	}
	tmp := s.devicesPath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.devicesPath); err != nil {
		return err
	}
	// 撤标记: 外壳 watchdog 下一轮(<=10s)按新 devices.json 幂等重建 iptables
	if s.rulesFlagPath != "" {
		_ = os.Remove(s.rulesFlagPath)
	}
	return nil
}

// 保证接口实现完整(编译期断言)。
var _ groups.Sources = (*groupsSources)(nil)
