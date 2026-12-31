package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/GitterBois/runhooks/internal/subscription"
)

// [v1.7.2.1] 订阅整包规则集合: 把「这一条订阅」解析出的全部规则(域名/改写/
// 脚本/MITM 主机/远程引用)作为一个大 JSON/YAML 文档查看、编辑、互转、复制、
// 导出。与 /api/rules/bundle(整个规则库)的区别: 作用域是单条订阅, 且挂在
// 订阅编辑抽屉里 —— 用户点「编辑」就能看到, 不必去规则库找。
//
// GET  读取该订阅当前解析快照, 输出两种格式整包文本
// POST 把粘贴/编辑后的整包文本解析后输出两种格式(只做格式转换, 不落盘)
// PUT  把编辑后的整包写回该订阅的解析结果并立即重新适配生效
//
// 注意: 订阅下一次「重新解析」或自动更新会从源 URL 重新解析并覆盖本地编辑,
// 这是订阅机制的固有行为, 前端须显著提示, 别让用户以为编辑永久生效。

// bundleDoc 组装整包文档。Parsed 里的 struct 先经 JSON 往返, 保证 JSON 与
// YAML 两边字段名完全一致(json tag), 互转无损。
func bundleDoc(m *subscription.Manager, id string) (map[string]any, error) {
	sub, ok := m.Get(id)
	if !ok {
		return nil, fmt.Errorf("订阅不存在: %s", id)
	}
	p, err := m.ParsedOf(id)
	if err != nil {
		p = emptyParsed() // 没解析过也给合法空文档, 不让前端白屏
	}
	if p.MitmHosts == nil {
		p.MitmHosts = []string{}
	}
	if p.Rules == nil {
		p.Rules = []subscription.Rule{}
	}
	if p.Rewrites == nil {
		p.Rewrites = []subscription.Rewrite{}
	}
	if p.Scripts == nil {
		p.Scripts = []subscription.Script{}
	}
	if p.RemoteRefs == nil {
		p.RemoteRefs = []subscription.RemoteRef{}
	}
	if p.Warnings == nil {
		p.Warnings = []string{}
	}
	return map[string]any{
		"subscription": map[string]any{
			"id":           sub.ID,
			"name":         sub.Name,
			"url":          sub.URL,
			"format":       string(sub.Format),
			"enabled":      sub.Enabled,
			"interval_min": sub.IntervalMin,
			"last_update":  sub.LastUpdate,
		},
		"format":      p.Format,
		"rules":       p.Rules,
		"rewrites":    p.Rewrites,
		"scripts":     p.Scripts,
		"mitm_hosts":  p.MitmHosts,
		"remote_refs": p.RemoteRefs,
		"warnings":    p.Warnings,
		"skipped":     p.Skipped,
	}, nil
}

func emptyParsed() *subscription.Parsed {
	return &subscription.Parsed{}
}

// canonicalMap 把含 struct/slice 的文档归一成纯 JSON map, 使 json.MarshalIndent
// 与 yaml.Marshal 输出同一套字段名且 key 有序。
func canonicalMap(doc map[string]any) (map[string]any, error) {
	b, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// jsonSafe 递归把 yaml 解出的 map[any]any 转成 map[string]any, 保证能再
// json.Marshal(否则 yaml 里的非字符串 key 会让 encoding/json 直接报错)。
func jsonSafe(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, vv := range x {
			out[k] = jsonSafe(vv)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, vv := range x {
			out[fmt.Sprint(k)] = jsonSafe(vv)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, vv := range x {
			out[i] = jsonSafe(vv)
		}
		return out
	default:
		return v
	}
}

// parseBundleText 把整包文本(JSON 或 YAML)解析成规范 JSON map。
func parseBundleText(text, format string) (map[string]any, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("整包文档不能为空")
	}
	f := strings.ToLower(strings.TrimSpace(format))
	if f == "" || f == "auto" {
		t := strings.TrimSpace(strings.TrimPrefix(text, "\uFEFF"))
		if strings.HasPrefix(t, "{") {
			f = "json"
		} else {
			f = "yaml"
		}
	}
	var raw any
	switch f {
	case "json":
		if err := json.Unmarshal([]byte(text), &raw); err != nil {
			return nil, err
		}
	case "yaml":
		if err := yaml.Unmarshal([]byte(text), &raw); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unknown format %q (json|yaml|auto)", format)
	}
	b, err := json.Marshal(jsonSafe(raw))
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("整包文档必须是一个对象: %w", err)
	}
	return out, nil
}

func bundleCount(m map[string]any) int {
	n := 0
	for _, k := range []string{"rules", "rewrites", "scripts", "mitm_hosts", "remote_refs"} {
		if a, ok := m[k].([]any); ok {
			n += len(a)
		}
	}
	return n
}

// writeBundle 输出 {json, yaml, count} 两种整包文本。
func writeBundle(w http.ResponseWriter, canonical map[string]any) {
	jb, err := json.MarshalIndent(canonical, "", "  ")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	yb, err := yaml.Marshal(canonical)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"json":  string(jb),
		"yaml":  string(yb),
		"count": bundleCount(canonical),
	})
}

// subscriptionBundleHandler 挂在 /api/subscriptions/{id}/bundle, 由
// subscriptionsItem 按 action=="bundle" 分派进来。
func subscriptionBundleHandler(w http.ResponseWriter, r *http.Request, m *subscription.Manager, id string) {
	if m == nil {
		http.Error(w, "subscription unavailable", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		doc, err := bundleDoc(m, id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		c, err := canonicalMap(doc)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeBundle(w, c)
	case http.MethodPost:
		var body struct {
			Format string `json:"format"`
			Text   string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid json body", http.StatusBadRequest)
			return
		}
		c, err := parseBundleText(body.Text, body.Format)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeBundle(w, c) // 只转换, 不落盘
	case http.MethodPut:
		var body struct {
			Format string `json:"format"`
			Text   string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid json body", http.StatusBadRequest)
			return
		}
		c, err := parseBundleText(body.Text, body.Format)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		b, err := json.Marshal(c)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var p subscription.Parsed
		if err := json.Unmarshal(b, &p); err != nil {
			http.Error(w, "整包文档字段不合法: "+err.Error(), http.StatusBadRequest)
			return
		}
		if err := m.SetParsed(id, &p); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		doc, err := bundleDoc(m, id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		cc, err := canonicalMap(doc)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeBundle(w, cc)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}
