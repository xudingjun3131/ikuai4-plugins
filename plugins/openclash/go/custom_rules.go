package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// [custom-rules v1.0.24] 对齐 Clash Verge 的「订阅之上叠加自定义规则」:
//   - custom-rules.txt  用户只维护自己那几行(插件页「规则」tab 编辑)
//   - sub-rules.json    订阅更新时保存的订阅原始 rules 基线
//   - config.yaml.rules = custom ++ sub (自定义置顶优先命中)
//
// 订阅更新只刷新 sub 基线并重建, 不再覆盖 custom。
// 升级迁移: 首次缺 sub-rules.json 时, 把现有 config.yaml 的 rules 全量作为 sub 基线、
// custom 为空(用户此前手写的规则仍在 config 里, 页面提示粘到自定义块)。
const (
	customRulesFile = "custom-rules.txt"
	subRulesFile    = "sub-rules.json"
)

func (a *App) customRulesPath() string { return filepath.Join(a.DataDir, customRulesFile) }
func (a *App) subRulesPath() string    { return filepath.Join(a.DataDir, subRulesFile) }

func parseRuleLines(text string) []string {
	out := []string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	return out
}

func (a *App) loadCustomRules() []string {
	b, err := os.ReadFile(a.customRulesPath())
	if err != nil {
		return nil
	}
	return parseRuleLines(string(b))
}

func (a *App) saveCustomRules(rules []string) error {
	text := ""
	if len(rules) > 0 {
		text = strings.Join(rules, "\n") + "\n"
	}
	tmp := a.customRulesPath() + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, a.customRulesPath())
}

func (a *App) loadSubRules() ([]string, error) {
	b, err := os.ReadFile(a.subRulesPath())
	if err == nil {
		var s []string
		if json.Unmarshal(b, &s) == nil && len(s) > 0 {
			return s, nil
		}
	}
	return a.migrateSubRules()
}

func (a *App) migrateSubRules() ([]string, error) {
	b, err := os.ReadFile(a.Core.ConfigPath)
	if err != nil {
		return []string{"MATCH,DIRECT"}, nil
	}
	var m map[string]any
	if yaml.Unmarshal(b, &m) != nil || m == nil {
		return []string{"MATCH,DIRECT"}, nil
	}
	sub := ruleLines(m["rules"])
	if len(sub) == 0 {
		sub = []string{"MATCH,DIRECT"}
	}
	if err := a.saveSubRules(sub); err != nil {
		return sub, err
	}
	return sub, nil
}

func (a *App) saveSubRules(rules []string) error {
	b, err := json.MarshalIndent(rules, "", "  ")
	if err != nil {
		return err
	}
	tmp := a.subRulesPath() + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, a.subRulesPath())
}

// rebuildRulesText 生成 config.yaml 文本: rules = custom ++ sub。
func (a *App) rebuildRulesText(custom, sub []string) (string, error) {
	b, err := os.ReadFile(a.Core.ConfigPath)
	if err != nil {
		return "", err
	}
	var m map[string]any
	if yaml.Unmarshal(b, &m) != nil || m == nil {
		return "", fmt.Errorf("config.yaml 不是合法 YAML map")
	}
	merged := []any{}
	for _, r := range custom {
		merged = append(merged, r)
	}
	for _, r := range sub {
		merged = append(merged, r)
	}
	if len(merged) == 0 {
		merged = append(merged, "MATCH,DIRECT")
	}
	m["rules"] = merged
	return string(mustYAML(m)), nil
}

func mustYAML(m map[string]any) []byte {
	out, _ := yaml.Marshal(m)
	return out
}
