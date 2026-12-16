package rules

// [rules-import v1.2.1.0] 粘贴导入: 规则文本(JSON 或 YAML)→ 规则列表。
// 支持三种载荷形态: 单条规则对象、裸数组、{"rules":[...]} 包装(与 rules.json
// 导出一致)。键名沿用规则 JSON schema(snake_case, 如 body_replace)。
// JSON/YAML 自动识别: 去掉 BOM 后以 { 或 [ 开头按 JSON, 否则按 YAML。

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/GitterBois/runhooks/internal/httpx"
	"gopkg.in/yaml.v3"
)

const importIDPrefix = "imp-"

// ImportRuleText parses text into a rule list; format "" / "auto" sniffs
// JSON by leading { / [ and falls back to YAML. Missing "enabled" defaults
// to false; missing ids get imp-<rand>; sub-* ids are rejected.
func ImportRuleText(text, format string) ([]Rule, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("empty text")
	}
	f := strings.ToLower(strings.TrimSpace(format))
	if f == "" || f == "auto" {
		t := strings.TrimSpace(strings.TrimPrefix(text, "\uFEFF"))
		if strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
			f = "json"
		} else {
			f = "yaml"
		}
	}
	var raw any
	var err error
	switch f {
	case "json":
		err = json.Unmarshal([]byte(text), &raw)
	case "yaml":
		err = yaml.Unmarshal([]byte(text), &raw)
	default:
		return nil, fmt.Errorf("unknown format %q (json|yaml|auto)", format)
	}
	if err != nil {
		return nil, err
	}
	var list []any
	switch v := raw.(type) {
	case map[string]any:
		// [app-export v1.2.1.0] Reqable 类工具导出格式: {name, enabled, paths:[
		//   {host, method, regrexPath, rules:[{type, regularAction, mode, matchKey, modifyValue}]}]}
		// 优先识别(paths 键), 转换为 NetLoom 原生规则。
		if _, ok := v["paths"]; ok {
			return importAppExport(v)
		}
		if rs, ok := v["rules"].([]any); ok {
			list = rs
		} else {
			list = []any{v}
		}
	case []any:
		list = v
	default:
		return nil, fmt.Errorf("unsupported payload: expect rule object, array or {\"rules\":[...]}")
	}
	out := make([]Rule, 0, len(list))
	for i, item := range list {
		b, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, fmt.Errorf("rule[%d]: %w", i+1, err)
		}
		if _, ok := m["enabled"]; !ok {
			m["enabled"] = false // 默认停用；被启用需求组选中后才生效
		}
		b, _ = json.Marshal(m)
		var r Rule
		if err := json.Unmarshal(b, &r); err != nil {
			return nil, fmt.Errorf("rule[%d]: %w", i+1, err)
		}
		if r.Type == "" {
			return nil, fmt.Errorf("rule[%d]: type required", i+1)
		}
		if r.ID == "" {
			r.ID = NewImportID()
		}
		if strings.HasPrefix(r.ID, SubRulePrefix) {
			return nil, fmt.Errorf("rule[%d]: sub-* ids are subscription-managed", i+1)
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no rules found in text")
	}
	return out, nil
}

// NewImportID mints a short unique rule id for pasted rules without one.
func NewImportID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("imp-%d", time.Now().UnixNano())
	}
	return importIDPrefix + hex.EncodeToString(b[:])
}

// UpsertRules merges parsed rules into the chain: replace by id in place,
// append new ones. Returns (replaced, appended).
func (c *Chain) UpsertRules(list []Rule) (int, int, error) {
	cur := c.List()
	index := make(map[string]int, len(cur))
	for i := range cur {
		index[cur[i].ID] = i
	}
	replaced, appended := 0, 0
	for _, r := range list {
		if idx, ok := index[r.ID]; ok {
			cur[idx] = r
			replaced++
		} else {
			cur = append(cur, r)
			appended++
		}
	}
	if err := c.Save(cur); err != nil {
		return 0, 0, err
	}
	return replaced, appended, nil
}

// [app-export v1.2.1.0] importAppExport 把 Reqable 类工具的规则导出包转换为
// NetLoom 原生规则。映射:
//   - paths[].host / method      → match.host / match.methods
//   - paths[].regrexPath         → 带 scheme 视为「按 host 全路径」(路径留空);
//     无 scheme 的当作路径正则(match.path)
//   - rules[].regularAction      → modifyBody: body_replace(from=matchKey,
//     to=modifyValue, regex= mode=="regular"；RE2 由 CompilePseudoRE 兼容翻译)
//     modifyHeader: headerMut(set/remove)；其余动作跳过
//   - 顶层 enabled               → 每条规则 enabled
//   - 顶层 name                  → 规则 id 前缀(同名按序号去重)，重导入原位更新
func importAppExport(m map[string]any) ([]Rule, error) {
	name, _ := m["name"].(string)
	enabled := true
	if en, ok := m["enabled"]; ok {
		if b, ok := en.(bool); ok {
			enabled = b
		}
	}
	paths, _ := m["paths"].([]any)
	if len(paths) == 0 {
		return nil, fmt.Errorf("app-export: no paths[] entries")
	}
	if name == "" {
		name = "imported"
	}
	out := make([]Rule, 0, len(paths))
	for pi, p := range paths {
		pm, ok := p.(map[string]any)
		if !ok {
			continue
		}
		host := appStr(pm["host"])
		method := appStr(pm["method"])
		var methods []string
		if method != "" && !strings.EqualFold(method, "all") {
			methods = []string{strings.ToUpper(method)}
		}
		pathFilter := appPathFilter(appStr(pm["regrexPath"]))
		inner, _ := pm["rules"].([]any)
		for ii, iraw := range inner {
			irm, ok := iraw.(map[string]any)
			if !ok {
				continue
			}
			phase := "response"
			if strings.EqualFold(appStr(irm["type"]), "request") {
				phase = "request"
			}
			r := Rule{
				Enabled: enabled,
				Match:   Match{Host: host, Path: pathFilter, Methods: methods},
			}
			switch strings.ToLower(appStr(irm["regularAction"])) {
			case "modifybody":
				from := appStr(irm["matchKey"])
				if from == "" {
					continue
				}
				regex := strings.EqualFold(appStr(irm["mode"]), "regular")
				if regex {
					if _, err := httpx.CompilePseudoRE(from); err != nil {
						return nil, fmt.Errorf("paths[%d].rules[%d]: matchKey %q: %w", pi+1, ii+1, from, err)
					}
				}
				r.ID = appRuleID(name, pi, ii, len(out)+1)
				r.Type = TypeBodyReplace
				r.BodyReplace = &BodyReplace{
					Phase: phase, From: from, To: appStr(irm["modifyValue"]), Regex: regex,
				}
				out = append(out, r)
			case "modifyheader":
				hk := appStr(irm["modifyKey"])
				if hk == "" {
					hk = appStr(irm["matchKey"])
				}
				if hk == "" {
					continue
				}
				hm := &HeaderMut{Phase: phase}
				if strings.EqualFold(appStr(irm["headerAction"]), "remove") {
					hm.Remove = []string{hk}
				} else {
					hm.Set = map[string]string{hk: appStr(irm["modifyValue"])}
				}
				r.ID = appRuleID(name, pi, ii, len(out)+1)
				r.Type = TypeHeader
				r.Match = Match{Host: host, Path: pathFilter, Methods: methods}
				r.Header = hm
				out = append(out, r)
			default:
				// mock/redirect/localFile 等动作暂无对应原生类型, 跳过并在计数外。
				continue
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("app-export: no supported operations found (只支持 modifyBody/modifyHeader)")
	}
	return out, nil
}

// appPathFilter: 带 scheme 的 URL 正则(如 ^https?://.*\.host/.* )不直接当
// match.path 用(NetLoom 的 match.path 只匹配请求路径), 拆出路径部分; 纯路径
// 正则原样使用。
func appPathFilter(regrexPath string) string {
	regrexPath = strings.TrimSpace(regrexPath)
	if regrexPath == "" {
		return ""
	}
	t := regrexPath
	if strings.HasPrefix(t, "^") {
		t = t[1:]
	}
	rest := ""
	for _, scheme := range []string{"https://", "http://", "https://*", "http://*"} {
		if strings.HasPrefix(t, scheme) {
			t = t[len(scheme):]
			rest = t
			break
		}
	}
	if rest == t && rest != "" {
		// 无 scheme: 整体当路径正则。
		if _, err := httpx.CompilePseudoRE(regrexPath); err != nil {
			return ""
		}
		return regrexPath
	}
	// 带了 scheme: 取第一个 / 之后的部分; 剩余为空或通配(.*|.*) 视为不限路径。
	if idx := strings.Index(rest, "/"); idx >= 0 {
		tail := rest[idx+1:]
		tail = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(tail, "$"), ")"))
		if tail == ".*" || tail == ".+" || tail == "" {
			return ""
		}
		if _, err := httpx.CompilePseudoRE(tail); err == nil {
			return tail
		}
	}
	return ""
}

func appRuleID(name string, pi, ii, seq int) string {
	base := strings.TrimSpace(name)
	if base == "" {
		base = "imported"
	}
	if seq == 1 {
		return importIDPrefix + base
	}
	return fmt.Sprintf("%s%s-%d", importIDPrefix, base, seq)
}

func appStr(v any) string {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}
