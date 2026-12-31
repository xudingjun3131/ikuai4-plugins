package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/GitterBois/runhooks/internal/rules"
)

func rulesCollection(chain *rules.Chain, onChange func()) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if chain == nil {
			http.Error(w, "rules unavailable", http.StatusServiceUnavailable)
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{"rules": chain.List()})
		case http.MethodPost:
			var rule rules.Rule
			if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
				return
			}
			if rule.ID == "" {
				rule.ID = newID()
			}
			if rule.Type == "" {
				http.Error(w, "type required", http.StatusBadRequest)
				return
			}
			// 新建默认停用；只有被启用需求组选中才由组服务激活。
			rule.Enabled = false
			list := chain.List()
			list = append(list, rule)
			if err := chain.Save(list); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if onChange != nil {
				onChange()
			}
			saved, _ := ruleByID(chain.List(), rule.ID)
			writeJSON(w, http.StatusCreated, saved)
		case http.MethodPut:
			// 载入内置规则集(规则面板「内置规则」按钮): 整包替换当前规则。
			// 停用/删掉的内置规则想找回来就走这条, 不用重装。
			if err := chain.Save(rules.DefaultRules()); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if onChange != nil {
				onChange()
			}
			writeJSON(w, http.StatusOK, map[string]any{"rules": chain.List(), "loaded": "builtin"})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

func rulesItem(chain *rules.Chain, onChange func()) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if chain == nil {
			http.Error(w, "rules unavailable", http.StatusServiceUnavailable)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/api/rules/")
		if id == "" || strings.Contains(id, "/") {
			http.NotFound(w, r)
			return
		}
		list := chain.List()
		idx := -1
		for i := range list {
			if list[i].ID == id {
				idx = i
				break
			}
		}
		switch r.Method {
		case http.MethodGet:
			if idx < 0 {
				http.Error(w, `{"error":"not_found"}`, http.StatusNotFound)
				return
			}
			writeJSON(w, http.StatusOK, list[idx])
		case http.MethodPut:
			var rule rules.Rule
			if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
				return
			}
			rule.ID = id
			if idx < 0 {
				list = append(list, rule)
			} else {
				list[idx] = rule
			}
			if err := chain.Save(list); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if onChange != nil {
				onChange()
			}
			saved, _ := ruleByID(chain.List(), id)
			writeJSON(w, http.StatusOK, saved)
		case http.MethodDelete:
			if idx < 0 {
				http.Error(w, `{"error":"not_found"}`, http.StatusNotFound)
				return
			}
			list = append(list[:idx], list[idx+1:]...)
			if err := chain.Save(list); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if onChange != nil {
				onChange()
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

func ruleByID(list []rules.Rule, id string) (rules.Rule, bool) {
	for _, r := range list {
		if r.ID == id {
			return r, true
		}
	}
	return rules.Rule{ID: id}, false
}

func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// [rules-import v1.2.1.0] POST /api/rules/import: 粘贴导入规则文本。
// body: {"format":"auto"|"json"|"yaml", "text":"..."}；载荷支持单条规则、
// 裸数组、{"rules":[...]}（与 rules.json 导出一致）。缺 enabled 默认 false，
// 缺 id 自动 imp-<rand>；sub-* id 拒绝（订阅管理层）。
func rulesImportHandler(chain *rules.Chain, onChange func()) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if chain == nil {
			http.Error(w, "rules unavailable", http.StatusServiceUnavailable)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Format string `json:"format"`
			Text   string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid json body", http.StatusBadRequest)
			return
		}
		parsed, err := rules.ImportRuleText(body.Text, body.Format)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		replaced, appended, err := chain.UpsertRules(parsed)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if onChange != nil {
			onChange()
		}
		ids := make([]string, 0, len(parsed))
		view := make([]rules.Rule, 0, len(parsed))
		current := chain.List()
		for _, r := range parsed {
			ids = append(ids, r.ID)
			saved, _ := ruleByID(current, r.ID)
			view = append(view, saved)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "imported": len(parsed), "replaced": replaced,
			"appended": appended, "ids": ids, "rules": view,
		})
	}
}
