package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/GitterBois/runhooks/internal/capture"
	"github.com/GitterBois/runhooks/internal/groups"
)

// groupsCollection: GET 需求组列表(带实时错误+合并后的生效条件+可选设备), POST 新建。
func groupsCollection(s *groups.Store, p *capture.Policy) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s == nil {
			http.Error(w, "groups unavailable", http.StatusServiceUnavailable)
			return
		}
		switch r.Method {
		case http.MethodGet:
			known := []groups.Device{}
			if p != nil {
				known = p.KnownDevices()
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"groups":        s.Views(),
				"effective":     s.Effective(),
				"known_devices": known,
			})
		case http.MethodPost:
			var in groups.Group
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
				return
			}
			g, err := s.Create(in)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			writeJSON(w, http.StatusCreated, g)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

// groupsItem: GET 单个组, PUT 修改(含勾选/取消勾选), DELETE 删除。
func groupsItem(s *groups.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s == nil {
			http.Error(w, "groups unavailable", http.StatusServiceUnavailable)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/api/groups/")
		if id == "" || strings.Contains(id, "/") {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			g, ok := s.Get(id)
			if !ok {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			writeJSON(w, http.StatusOK, g)
		case http.MethodPut, http.MethodPatch:
			// [v1.7.4.2] PATCH 语义：只传的字段生效，省略字段保留原值。
			// 旧版 PUT 直接把请求体解码成 Group，只传 {"devices":...} 会把
			// enabled/domains/rule_ids/scripts 全部清零，导致整组失效。
			cur, ok := s.Get(id)
			if !ok {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			base, err := json.Marshal(cur)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			var merged map[string]json.RawMessage
			if err := json.Unmarshal(base, &merged); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			var patch map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil || patch == nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
				return
			}
			for k, v := range patch {
				merged[k] = v
			}
			body, _ := json.Marshal(merged)
			var in groups.Group
			if err := json.Unmarshal(body, &in); err != nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
				return
			}
			g, err := s.Update(id, in)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			writeJSON(w, http.StatusOK, g)
		case http.MethodDelete:
			if err := s.Delete(id); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"removed": id})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}
