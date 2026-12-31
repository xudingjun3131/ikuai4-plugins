package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/GitterBois/runhooks/internal/rules"
	"github.com/GitterBois/runhooks/internal/subscription"
)

// ruleLister 由 rules.Chain 实现; 订阅条目卡片要列出它实际生成的引擎规则。
type ruleLister interface {
	List() []rules.Rule
}

func summarizeEngineRule(r rules.Rule) string {
	parts := []string{string(r.Type)}
	if r.Match.Host != "" {
		parts = append(parts, "host="+r.Match.Host)
	}
	if r.Match.Path != "" {
		parts = append(parts, "path="+r.Match.Path)
	}
	if r.BodyReplace != nil {
		parts = append(parts, fmt.Sprintf("replace %q→%q", r.BodyReplace.From, r.BodyReplace.To))
	}
	if r.Header != nil && len(r.Header.Set) > 0 {
		parts = append(parts, "set headers")
	}
	return strings.Join(parts, " · ")
}

// subscriptionsCollection: GET 列表 / POST 新增(立刻拉取解析生效)。
func subscriptionsCollection(m *subscription.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if m == nil {
			http.Error(w, "subscription unavailable", http.StatusServiceUnavailable)
			return
		}
		switch r.Method {
		case http.MethodGet:
			patch, ruleN, scriptN := m.Effective()
			// [nil-slice] Go 的 nil slice 编成 null, 前端 .length/.map 直接崩
			// (React 整个 app 白屏、Vue 面板失灵)——归一成 [] 再出站
			if patch.Domains == nil {
				patch.Domains = []string{}
			}
			if patch.DstIPs == nil {
				patch.DstIPs = []string{}
			}
			if patch.Countries == nil {
				patch.Countries = []string{}
			}
			if patch.Paths == nil {
				patch.Paths = []string{}
			}
			if patch.UserAgents == nil {
				patch.UserAgents = []string{}
			}
			list := m.List()
			if list == nil {
				list = []subscription.Sub{}
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"subs": list,
				"effective": map[string]any{
					"domains":     patch.Domains,
					"dst_ips":     patch.DstIPs,
					"countries":   patch.Countries,
					"paths":       patch.Paths,
					"user_agents": patch.UserAgents,
					"rules":       ruleN,
					"scripts":     scriptN,
				},
			})
		case http.MethodPost:
			var in struct {
				URL         string              `json:"url"`
				Name        string              `json:"name"`
				Format      subscription.Format `json:"format"`
				IntervalMin int                 `json:"interval_min"`
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
				return
			}
			sub, err := m.Add(in.URL, in.Name, in.Format, in.IntervalMin)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			writeJSON(w, http.StatusCreated, sub)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

// subscriptionsItem: PUT 改开关/备注/间隔, DELETE 删除, GET 解析明细/条目卡片,
// POST /update 立即更新。
func subscriptionsItem(m *subscription.Manager, chain ruleLister) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if m == nil {
			http.Error(w, "subscription unavailable", http.StatusServiceUnavailable)
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/api/subscriptions/")
		if rest == "" {
			http.NotFound(w, r)
			return
		}
		id := rest
		action := ""
		if i := strings.Index(rest, "/"); i >= 0 {
			id, action = rest[:i], rest[i+1:]
		}
		if strings.Contains(id, "/") || strings.Contains(action, "/") {
			http.NotFound(w, r)
			return
		}
		switch {
		// [v1.7.2.1] 订阅整包规则集合: 挂在这条订阅自己的编辑抽屉里, 作用域是
		// 单条订阅而非整个规则库。GET 看 / POST 互转(不落盘) / PUT 保存。
		case action == "bundle" && (r.Method == http.MethodGet || r.Method == http.MethodPost || r.Method == http.MethodPut):
			subscriptionBundleHandler(w, r, m, id)
		case r.Method == http.MethodDelete && action == "":
			if err := m.Remove(id); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"removed": id})
		case r.Method == http.MethodPut && action == "":
			var in struct {
				Enabled     *bool   `json:"enabled"`
				Name        *string `json:"name"`
				IntervalMin *int    `json:"interval_min"`
				URL         *string `json:"url"`
				Format      *string `json:"format"`
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
				return
			}
			// [v1.7.2.0] 编辑订阅源: 改地址/格式后立即重拉解析。
			if in.URL != nil || in.Format != nil {
				u, f := "", ""
				if in.URL != nil {
					u = *in.URL
				}
				if in.Format != nil {
					f = *in.Format
				}
				nm, iv := "", -1
				if in.Name != nil {
					nm = *in.Name
				}
				if in.IntervalMin != nil {
					iv = *in.IntervalMin
				}
				sub, err := m.SetSource(id, u, nm, f, iv)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				if in.Enabled != nil {
					if err := m.SetEnabled(id, *in.Enabled); err != nil {
						http.Error(w, err.Error(), http.StatusBadRequest)
						return
					}
					sub, _ = m.Get(id)
				}
				writeJSON(w, http.StatusOK, sub)
				return
			}
			if in.Enabled != nil {
				if err := m.SetEnabled(id, *in.Enabled); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
			}
			if in.Name != nil || in.IntervalMin != nil {
				name := ""
				interval := -1
				if in.Name != nil {
					name = *in.Name
				}
				if in.IntervalMin != nil {
					interval = *in.IntervalMin
				}
				if err := m.SetMeta(id, name, interval); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
			}
			sub, ok := m.Get(id)
			if !ok {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			writeJSON(w, http.StatusOK, sub)
		case r.Method == http.MethodPost && action == "update":
			if err := m.Update(id); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			sub, _ := m.Get(id)
			writeJSON(w, http.StatusOK, sub)
		case r.Method == http.MethodGet && action == "parsed":
			p, err := m.ParsedOf(id)
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			writeJSON(w, http.StatusOK, p)
		case r.Method == http.MethodGet && action == "items":
			// [groups v1.6] 订阅解析结果卡片化: 每张卡是一可被需求组选择的规则,
			// 外加解析警告/脚本抓取失败等「为什么没生效」的显眼卡片。
			sub, ok := m.Get(id)
			if !ok {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			parsed, err := m.ParsedOf(id)
			if err != nil {
				parsed = &subscription.Parsed{}
			}
			items := make([]map[string]any, 0, 16)
			prefix := rules.SubRulePrefix + id + "-"
			if chain != nil {
				for _, rl := range chain.List() {
					if !strings.HasPrefix(rl.ID, prefix) {
						continue
					}
					items = append(items, map[string]any{
						"id": rl.ID, "kind": "rule", "type": string(rl.Type),
						"title": rl.ID, "summary": summarizeEngineRule(rl),
						"enabled": rl.Enabled, "selectable": true,
					})
				}
			}
			if sub.LastError != "" {
				items = append(items, map[string]any{
					"id": "fatal:" + id, "kind": "error", "title": "订阅拉取/解析失败",
					"summary": sub.LastError, "selectable": false,
				})
			}
			// 原文解析出的条目全部卡片化: 已生成引擎规则的给可选 ID, 只贡献
			// 解密范围的也单独成卡, 让用户看清这条订阅到底解析出了什么。
			for _, pr := range parsed.Rules {
				items = append(items, map[string]any{
					"id": fmt.Sprintf("parsed:%s:rule:%d", id, pr.Line), "kind": "rule",
					"type": pr.Type, "title": pr.Raw,
					"summary":    fmt.Sprintf("%s %s → 解密范围/引擎规则（L%d）", pr.Type, pr.Value, pr.Line),
					"selectable": false,
				})
			}
			for _, rw := range parsed.Rewrites {
				items = append(items, map[string]any{
					"id": fmt.Sprintf("parsed:%s:rewrite:%d", id, rw.Line), "kind": "rule",
					"type": rw.Kind, "title": rw.Raw,
					"summary":    fmt.Sprintf("改写 %s → 引擎改写规则（L%d）", rw.Kind, rw.Line),
					"selectable": false,
				})
			}
			for i, h := range parsed.MitmHosts {
				items = append(items, map[string]any{
					"id": fmt.Sprintf("parsed:%s:host:%d", id, i), "kind": "rule",
					"type": "MITM", "title": h,
					"summary": "解密主机名 → 解密范围", "selectable": false,
				})
			}
			for i, msg := range parsed.Warnings {
				items = append(items, map[string]any{
					"id": fmt.Sprintf("warn:%s:%d", id, i), "kind": "warning",
					"title": "解析跳过 / 适配降级", "summary": msg, "selectable": false,
				})
			}
			for _, sc := range parsed.Scripts {
				if sc.FetchErr == "" {
					continue
				}
				items = append(items, map[string]any{
					"id": fmt.Sprintf("script:%s:%d", id, sc.Line), "kind": "error",
					"title": "脚本抓取失败", "summary": sc.Name + ": " + sc.FetchErr,
					"selectable": false,
				})
			}
			if parsed.Warnings == nil {
				parsed.Warnings = []string{}
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"items": items, "warnings": parsed.Warnings,
				"skipped": parsed.Skipped, "last_error": sub.LastError,
				"rule_count": sub.RuleCount, "rewrite_count": sub.RewriteCount,
				"script_count": sub.ScriptCount,
			})
		case r.Method == http.MethodGet && action == "raw":
			raw, err := m.RawOf(id)
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"raw": raw})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}
