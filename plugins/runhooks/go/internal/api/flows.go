package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/GitterBois/runhooks/internal/store"
)

func listFlowsHandler(sink *store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		filter, err := parseFlowFilter(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if sink == nil {
			writeJSON(w, http.StatusOK, flowsResponse{Flows: []flowDTO{}})
			return
		}
		// [perf-opt P0-b] 精简 DTO 不需要 body, 走零拷贝元数据快照。
		list := sink.ListMeta(filter)
		total := len(list)
		// [perf-defect P1-1] 分页: limit<=0 表示不截断(兼容旧客户端), 但仍用精简
		// DTO; 显式 limit 时只 marshal 切片内的条目, 不再一次吐 5000 条全量 body。
		limit, offset := parsePaging(r)
		if offset > total {
			offset = total
		}
		end := total
		if limit > 0 && offset+limit < end {
			end = offset + limit
		}
		out := make([]flowDTO, 0, end-offset)
		for _, f := range list[offset:end] {
			out = append(out, flowToSummaryDTO(f))
		}
		writeJSON(w, http.StatusOK, flowsResponse{Flows: out, Total: total})
	}
}

// parsePaging 解析 limit/offset; 非法值一律退化为安全默认(limit=0 不截断、
// offset=0), 不 5xx。limit 上限 1000 防单请求过大。
func parsePaging(r *http.Request) (limit, offset int) {
	q := r.URL.Query()
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("limit"))); err == nil && v > 0 {
		limit = v
		if limit > 1000 {
			limit = 1000
		}
	}
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("offset"))); err == nil && v > 0 {
		offset = v
	}
	return
}

func parseFlowFilter(r *http.Request) (store.Filter, error) {
	q := r.URL.Query()
	f := store.Filter{
		Host: strings.TrimSpace(q.Get("host")), Method: strings.TrimSpace(q.Get("method")),
		Q: strings.TrimSpace(q.Get("q")), Device: strings.TrimSpace(q.Get("device")),
		RuleID: strings.TrimSpace(q.Get("rule_id")), SubscriptionID: strings.TrimSpace(q.Get("subscription_id")),
	}
	if rt := strings.ToLower(strings.TrimSpace(q.Get("resp_type"))); rt != "" {
		if !store.IsValidResponseType(rt) {
			return store.Filter{}, fmt.Errorf("invalid resp_type: %q (合法值: %s)", rt, strings.Join(store.ResponseTypeValues, ","))
		}
		f.RespType = rt
	}
	rawStatus := strings.TrimSpace(q.Get("status"))
	if rawStatus != "" {
		n, err := strconv.Atoi(rawStatus)
		if err != nil || n < 100 || n > 599 {
			return store.Filter{}, fmt.Errorf("invalid status: %q", rawStatus)
		}
		f.Status = n
	}
	switch strings.ToLower(strings.TrimSpace(q.Get("op"))) {
	case "or":
		f.Op = store.CondOR
	default:
		f.Op = store.CondAND
	}
	// cond=field:op:value or field:value (op defaults). Repeatable.
	for _, raw := range q["cond"] {
		c, err := parseCond(raw)
		if err != nil {
			return store.Filter{}, err
		}
		f.Conds = append(f.Conds, c)
	}
	return f, nil
}

func parseCond(raw string) (store.Cond, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return store.Cond{}, fmt.Errorf("empty cond")
	}
	parts := strings.SplitN(raw, ":", 3)
	switch len(parts) {
	case 1:
		return store.Cond{Field: "q", Op: "contains", Value: parts[0]}, nil
	case 2:
		return store.Cond{Field: parts[0], Value: parts[1]}, nil
	default:
		return store.Cond{Field: parts[0], Op: parts[1], Value: parts[2]}, nil
	}
}

func getFlowHandler(sink *store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/api/flows/")
		id = strings.Trim(id, "/")
		if id == "" || strings.Contains(id, "/") {
			http.NotFound(w, r)
			return
		}
		if sink == nil {
			http.NotFound(w, r)
			return
		}
		f, ok := sink.Get(store.FlowID(id))
		if !ok {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, flowToDTO(f))
	}
}

func clearFlowsHandler(sink *store.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if sink != nil {
			sink.Clear()
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// flowsCollection dispatches GET list and DELETE clear on /api/flows.
func flowsCollection(sink *store.Store) http.HandlerFunc {
	list := listFlowsHandler(sink)
	clear := clearFlowsHandler(sink)
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			list(w, r)
		case http.MethodDelete:
			clear(w, r)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
