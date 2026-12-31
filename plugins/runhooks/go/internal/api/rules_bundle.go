package api

import (
	"encoding/json"
	"net/http"

	"gopkg.in/yaml.v3"

	"github.com/GitterBois/runhooks/internal/rules"
)

// [v1.7.2.0] 规则集合整包视图: GET 返回当前规则库的 JSON 与 YAML 两种完整文本;
// POST 把粘贴的规则文本(整包, 不是单条)解析后同样输出两种文本, 只做格式转换,
// 不落盘。前端据此实现查看 / JSON-YAML 互转 / 复制 / 导出整包 / 保存。
func bundleHandler(chain *rules.Chain) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if chain == nil {
			http.Error(w, "rules unavailable", http.StatusServiceUnavailable)
			return
		}
		var list []rules.Rule
		switch r.Method {
		case http.MethodGet:
			list = chain.List()
		case http.MethodPost:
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
			list = parsed
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		wrap := map[string]any{"rules": list}
		jb, err := json.MarshalIndent(wrap, "", "  ")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		yb, err := yaml.Marshal(wrap)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"json": string(jb), "yaml": string(yb), "count": len(list),
		})
	}
}
