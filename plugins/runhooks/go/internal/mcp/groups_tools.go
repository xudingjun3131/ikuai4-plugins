package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/GitterBois/runhooks/internal/capture"
	"github.com/GitterBois/runhooks/internal/groups"
)

// [v1.7.2.31] 需求组(scope group) MCP 工具。
//
// 需求组是 capture_policy 里 domains / groups 两个字段的唯一写入来源:
// groups.Store 把启用组合并后, 先下发解密 range(ApplyScope)、引流设备
// (ApplyDevices)、订阅激活(ApplySubscriptions), 最后才写 capture.Config。
// 所以直接 set_capture_policy 改 domains 会被组重放覆盖, 唯一正确的入口
// 就是这里暴露的 groups CRUD。此前 MCP 只有规则/订阅/脚本工具, 没有
// 任何 group 工具 —— 于是"不能创建需求组""不能添加域名"。

// groupFields 是 create_group / update_group 共用的字段集。
// 全部用指针: nil = 未提交(保持原值), 显式 [] 或 "" = 清空该字段。
type groupFields struct {
	Name          *string          `json:"name,omitempty" jsonschema:"需求组名称"`
	Enabled       *bool            `json:"enabled,omitempty" jsonschema:"是否勾选启用; create_group 省略时默认 true"`
	RuleIDs       *[]string        `json:"rule_ids,omitempty" jsonschema:"引用的规则 ID(imp-* / sub-* 等)"`
	Scripts       *[]string        `json:"scripts,omitempty" jsonschema:"引用的脚本文件名"`
	CustomRuleIDs *[]string        `json:"custom_rule_ids,omitempty" jsonschema:"组内自建规则 ID"`
	CustomScripts *[]string        `json:"custom_scripts,omitempty" jsonschema:"组内自建脚本名"`
	Devices       *[]groups.Device `json:"devices,omitempty" jsonschema:"组内设备选择器 [{ip,mac,name}]"`
	DomainMode    *string          `json:"domain_mode,omitempty" jsonschema:"域名范围: 全部域名填 all, 仅 domains 里的域名填 only"`
	Domains       *[]string        `json:"domains,omitempty" jsonschema:"仅这些域名(domain_mode 为 only)时的白名单, 支持 *.example.com / .example.com; 空数组表示不记录任何域名"`
	CaptureMode   *string          `json:"capture_mode,omitempty" jsonschema:"抓包模式: proxy_record(默认,代理并记录) / proxy_only(只代理不记录) / off(不代理不记录)"`
}

func normDomainMode(v string) (string, error) {
	switch m := strings.ToLower(strings.TrimSpace(v)); m {
	case "":
		return "", nil
	case "all", "only":
		return m, nil
	default:
		return "", fmt.Errorf("invalid domain_mode %q: use all or only", v)
	}
}

func normCaptureMode(v string) (string, error) {
	switch m := strings.ToLower(strings.TrimSpace(v)); m {
	case "":
		return "", nil
	case "proxy_record", "proxy_only", "off":
		return m, nil
	default:
		return "", fmt.Errorf("invalid capture_mode %q: use proxy_record, proxy_only or off", v)
	}
}

// normDomains 统一小写去空白(域名大小写不敏感); 去重与长度限制交给
// groups.normalize 的 cleanList。
func normDomains(in []string) []string {
	out := make([]string, 0, len(in))
	for _, d := range in {
		d = strings.ToLower(strings.TrimSpace(d))
		if d != "" {
			out = append(out, d)
		}
	}
	return out
}

func (p groupFields) applyTo(g *groups.Group) error {
	if p.Name != nil {
		g.Name = *p.Name
	}
	if p.Enabled != nil {
		g.Enabled = *p.Enabled
	}
	if p.RuleIDs != nil {
		g.RuleIDs = append([]string(nil), (*p.RuleIDs)...)
	}
	if p.Scripts != nil {
		g.Scripts = append([]string(nil), (*p.Scripts)...)
	}
	if p.CustomRuleIDs != nil {
		g.CustomRuleIDs = append([]string(nil), (*p.CustomRuleIDs)...)
	}
	if p.CustomScripts != nil {
		g.CustomScripts = append([]string(nil), (*p.CustomScripts)...)
	}
	if p.Devices != nil {
		g.Devices = append([]groups.Device(nil), (*p.Devices)...)
	}
	if p.DomainMode != nil {
		mode, err := normDomainMode(*p.DomainMode)
		if err != nil {
			return err
		}
		if mode != "" {
			g.DomainMode = mode
		}
	}
	if p.Domains != nil {
		g.Domains = normDomains(*p.Domains)
	}
	if p.CaptureMode != nil {
		mode, err := normCaptureMode(*p.CaptureMode)
		if err != nil {
			return err
		}
		if mode != "" {
			g.CaptureMode = mode
		}
	}
	return nil
}

func viewOf(s *groups.Store, id string) (groups.View, bool) {
	for _, v := range s.Views() {
		if v.ID == id {
			return v, true
		}
	}
	return groups.View{}, false
}

// groupWarnings 指出「保存成功但不会如预期生效」的常见配置(不阻断保存)。
func groupWarnings(g groups.Group) []string {
	out := []string{}
	if g.DomainMode == "all" && len(g.Domains) > 0 {
		out = append(out, "domain_mode=all: domains 已保存但不生效; 只抓这些域名请把 domain_mode 设为 only")
	}
	if !g.Enabled {
		out = append(out, "enabled=false: 该组未启用, 保存后不会改变抓包条件; 用 set_group_enabled 勾选")
	}
	return out
}

// groupResult 组装「写后回显」: 组(含实时错误) + 合并后的生效条件 + 调用方补充字段。
func groupResult(s *groups.Store, id string, extra map[string]any) (map[string]any, error) {
	v, ok := viewOf(s, id)
	if !ok {
		return nil, fmt.Errorf("group %q not found", id)
	}
	out := map[string]any{"group": v, "effective": s.Effective()}
	if w := groupWarnings(v.Group); len(w) > 0 {
		out["warnings"] = w
	}
	for k, val := range extra {
		out[k] = val
	}
	return out, nil
}

func groupJSONResult(out map[string]any) (*sdk.CallToolResult, any, error) {
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return textResult(string(b)), out, nil
}

func registerGroupTools(ms *sdk.Server, deps Deps) {
	// ---- list_groups -------------------------------------------------
	type listGroupsOut struct {
		Groups       []groups.View   `json:"groups"`
		Count        int             `json:"count"`
		Effective    capture.Config  `json:"effective"`
		KnownDevices []groups.Device `json:"known_devices"`
	}
	sdk.AddTool(ms, &sdk.Tool{
		Name:        "list_groups",
		Description: "List NetLoom 需求组 (scope groups) with live errors, the merged effective capture config and known LAN devices. 需求组是 capture_policy.domains / groups 的唯一写入来源。",
	}, func(_ context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
		if deps.Groups == nil {
			return nil, nil, fmt.Errorf("groups not configured")
		}
		views := deps.Groups.Views()
		if views == nil {
			views = []groups.View{}
		}
		known := []groups.Device{}
		if deps.Capture != nil {
			known = deps.Capture.KnownDevices()
		}
		out := listGroupsOut{
			Groups: views, Count: len(views),
			Effective: deps.Groups.Effective(), KnownDevices: known,
		}
		return captureResult(out)
	})

	// ---- get_group ---------------------------------------------------
	type groupIDIn struct {
		ID string `json:"id" jsonschema:"需求组 ID (grp-...)"`
	}
	sdk.AddTool(ms, &sdk.Tool{
		Name:        "get_group",
		Description: "Get one 需求组 by id, including its live errors (missing rules/scripts, empty domain whitelist, ...)",
	}, func(_ context.Context, _ *sdk.CallToolRequest, in groupIDIn) (*sdk.CallToolResult, any, error) {
		if deps.Groups == nil {
			return nil, nil, fmt.Errorf("groups not configured")
		}
		if strings.TrimSpace(in.ID) == "" {
			return nil, nil, fmt.Errorf("id required")
		}
		v, ok := viewOf(deps.Groups, in.ID)
		if !ok {
			return nil, nil, fmt.Errorf("group %q not found", in.ID)
		}
		out := map[string]any{"group": v}
		return groupJSONResult(out)
	})

	// ---- create_group ------------------------------------------------
	type createGroupIn struct {
		ID string `json:"id,omitempty" jsonschema:"可选的显式组 ID; 省略时自动生成 grp-<10位hex>"`
		groupFields
	}
	sdk.AddTool(ms, &sdk.Tool{
		Name:        "create_group",
		Description: "Create a NetLoom 需求组: bundles rules/scripts/devices + domain whitelist + capture mode and immediately applies it when enabled (default). Giving domains auto-sets domain_mode=only. Returns the stored group with live errors and the merged effective capture config.",
	}, func(_ context.Context, _ *sdk.CallToolRequest, in createGroupIn) (*sdk.CallToolResult, any, error) {
		if deps.Groups == nil {
			return nil, nil, fmt.Errorf("groups not configured")
		}
		g := groups.Group{ID: strings.TrimSpace(in.ID), Enabled: true}
		if err := in.groupFields.applyTo(&g); err != nil {
			return nil, nil, err
		}
		if strings.TrimSpace(g.Name) == "" {
			return nil, nil, fmt.Errorf("name required")
		}
		// 与 Web 控制台一致: 填了域名就是「仅这些域名」; 不填走引擎默认 all。
		if in.DomainMode == nil && len(g.Domains) > 0 {
			g.DomainMode = "only"
		}
		created, err := deps.Groups.Create(g)
		if err != nil {
			return nil, nil, err
		}
		out, err := groupResult(deps.Groups, created.ID, map[string]any{"ok": true})
		if err != nil {
			return nil, nil, err
		}
		return groupJSONResult(out)
	})

	// ---- update_group ------------------------------------------------
	type updateGroupIn struct {
		ID string `json:"id" jsonschema:"需求组 ID"`
		groupFields
	}
	sdk.AddTool(ms, &sdk.Tool{
		Name:        "update_group",
		Description: "Partially update a NetLoom 需求组 by id: omitted fields are preserved, explicit [] or \"\" clears that field. Use add_group_domains to append domains, set_group_enabled to toggle the checkbox.",
	}, func(_ context.Context, _ *sdk.CallToolRequest, in updateGroupIn) (*sdk.CallToolResult, any, error) {
		if deps.Groups == nil {
			return nil, nil, fmt.Errorf("groups not configured")
		}
		cur, ok := deps.Groups.Get(in.ID)
		if !ok {
			return nil, nil, fmt.Errorf("group %q not found", in.ID)
		}
		if err := in.groupFields.applyTo(&cur); err != nil {
			return nil, nil, err
		}
		if _, err := deps.Groups.Update(in.ID, cur); err != nil {
			return nil, nil, err
		}
		out, err := groupResult(deps.Groups, in.ID, map[string]any{"ok": true})
		if err != nil {
			return nil, nil, err
		}
		return groupJSONResult(out)
	})

	// ---- delete_group ------------------------------------------------
	sdk.AddTool(ms, &sdk.Tool{
		Name:        "delete_group",
		Description: "Delete a NetLoom 需求组 by id and re-apply the merged capture config without it",
	}, func(_ context.Context, _ *sdk.CallToolRequest, in groupIDIn) (*sdk.CallToolResult, any, error) {
		if deps.Groups == nil {
			return nil, nil, fmt.Errorf("groups not configured")
		}
		if strings.TrimSpace(in.ID) == "" {
			return nil, nil, fmt.Errorf("id required")
		}
		if _, ok := deps.Groups.Get(in.ID); !ok {
			return nil, nil, fmt.Errorf("group %q not found", in.ID)
		}
		if err := deps.Groups.Delete(in.ID); err != nil {
			return nil, nil, err
		}
		out := map[string]any{"ok": true, "removed": in.ID, "effective": deps.Groups.Effective()}
		return groupJSONResult(out)
	})

	// ---- set_group_enabled -------------------------------------------
	type setGroupEnabledIn struct {
		ID      string `json:"id" jsonschema:"需求组 ID"`
		Enabled bool   `json:"enabled" jsonschema:"true 勾选/启用, false 取消勾选"`
	}
	sdk.AddTool(ms, &sdk.Tool{
		Name:        "set_group_enabled",
		Description: "Check (enable) or uncheck (disable) a NetLoom 需求组; only checked groups contribute to capture conditions",
	}, func(_ context.Context, _ *sdk.CallToolRequest, in setGroupEnabledIn) (*sdk.CallToolResult, any, error) {
		if deps.Groups == nil {
			return nil, nil, fmt.Errorf("groups not configured")
		}
		cur, ok := deps.Groups.Get(in.ID)
		if !ok {
			return nil, nil, fmt.Errorf("group %q not found", in.ID)
		}
		cur.Enabled = in.Enabled
		if _, err := deps.Groups.Update(in.ID, cur); err != nil {
			return nil, nil, err
		}
		out, err := groupResult(deps.Groups, in.ID, map[string]any{"ok": true})
		if err != nil {
			return nil, nil, err
		}
		return groupJSONResult(out)
	})

	// ---- add_group_domains -------------------------------------------
	type addGroupDomainsIn struct {
		ID         string   `json:"id" jsonschema:"需求组 ID"`
		Domains    []string `json:"domains" jsonschema:"要追加的域名(自动转小写), 支持 *.example.com / .example.com"`
		DomainMode string   `json:"domain_mode,omitempty" jsonschema:"填 all 或 only; 省略默认 only(加域名即按白名单收窄)"`
	}
	sdk.AddTool(ms, &sdk.Tool{
		Name:        "add_group_domains",
		Description: "Append domain(s) to a NetLoom 需求组 domain whitelist (deduped, lowercased). Sets domain_mode=only unless domain_mode is given explicitly, so the domains take effect immediately once the group is enabled. Returns added/skipped lists plus the group and merged effective config.",
	}, func(_ context.Context, _ *sdk.CallToolRequest, in addGroupDomainsIn) (*sdk.CallToolResult, any, error) {
		if deps.Groups == nil {
			return nil, nil, fmt.Errorf("groups not configured")
		}
		cur, ok := deps.Groups.Get(in.ID)
		if !ok {
			return nil, nil, fmt.Errorf("group %q not found", in.ID)
		}
		add := normDomains(in.Domains)
		if len(add) == 0 {
			return nil, nil, fmt.Errorf("domains required")
		}
		mode := "only"
		if strings.TrimSpace(in.DomainMode) != "" {
			m, err := normDomainMode(in.DomainMode)
			if err != nil {
				return nil, nil, err
			}
			if m != "" {
				mode = m
			}
		}
		have := map[string]bool{}
		for _, d := range cur.Domains {
			have[strings.ToLower(strings.TrimSpace(d))] = true
		}
		added := []string{}
		skipped := []string{}
		for _, d := range add {
			if have[d] {
				skipped = append(skipped, d)
				continue
			}
			have[d] = true
			added = append(added, d)
		}
		cur.Domains = append(append([]string(nil), cur.Domains...), added...)
		cur.DomainMode = mode
		if _, err := deps.Groups.Update(in.ID, cur); err != nil {
			return nil, nil, err
		}
		out, err := groupResult(deps.Groups, in.ID, map[string]any{
			"ok": true, "added": added, "skipped": skipped,
		})
		if err != nil {
			return nil, nil, err
		}
		return groupJSONResult(out)
	})

	// ---- remove_group_domains ----------------------------------------
	type removeGroupDomainsIn struct {
		ID      string   `json:"id" jsonschema:"需求组 ID"`
		Domains []string `json:"domains" jsonschema:"要移除的域名(不区分大小写); 清空全部请用 update_group 传 domains: []"`
	}
	sdk.AddTool(ms, &sdk.Tool{
		Name:        "remove_group_domains",
		Description: "Remove domain(s) from a NetLoom 需求组 domain whitelist (case-insensitive); returns the removed list plus the group and merged effective config",
	}, func(_ context.Context, _ *sdk.CallToolRequest, in removeGroupDomainsIn) (*sdk.CallToolResult, any, error) {
		if deps.Groups == nil {
			return nil, nil, fmt.Errorf("groups not configured")
		}
		cur, ok := deps.Groups.Get(in.ID)
		if !ok {
			return nil, nil, fmt.Errorf("group %q not found", in.ID)
		}
		drop := map[string]bool{}
		for _, d := range normDomains(in.Domains) {
			drop[d] = true
		}
		if len(drop) == 0 {
			return nil, nil, fmt.Errorf("domains required (use update_group with domains: [] to clear all)")
		}
		kept := make([]string, 0, len(cur.Domains))
		removed := []string{}
		for _, d := range cur.Domains {
			key := strings.ToLower(strings.TrimSpace(d))
			if drop[key] {
				removed = append(removed, d)
				continue
			}
			kept = append(kept, d)
		}
		if len(removed) == 0 {
			return nil, nil, fmt.Errorf("none of the given domains is in group %q", in.ID)
		}
		cur.Domains = kept
		if _, err := deps.Groups.Update(in.ID, cur); err != nil {
			return nil, nil, err
		}
		out, err := groupResult(deps.Groups, in.ID, map[string]any{
			"ok": true, "removed": removed,
		})
		if err != nil {
			return nil, nil, err
		}
		return groupJSONResult(out)
	})
}
