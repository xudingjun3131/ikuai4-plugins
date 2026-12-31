package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/GitterBois/runhooks/internal/capture"
	"github.com/GitterBois/runhooks/internal/groups"
)

type testGroupSources struct{}

func (testGroupSources) RuleExists(string) bool              { return true }
func (testGroupSources) ScriptExists(string) bool            { return true }
func (testGroupSources) ScriptErrors() []groups.ScriptIssue  { return nil }
func (testGroupSources) SubscriptionIssues(string) []string { return nil }
func (testGroupSources) Apply(capture.Config) error          { return nil }
func (testGroupSources) ApplyScope([]string) error           { return nil }
func (testGroupSources) ApplyDevices([]capture.Device) error { return nil }

// [groups v1.6] 直接挂两个 handler, 不牵动 NewMux 的其它依赖。
func TestGroupsAPI_CRUD(t *testing.T) {
	gs, err := groups.NewStore(t.TempDir(), testGroupSources{})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/groups", groupsCollection(gs, nil))
	mux.HandleFunc("/api/groups/", groupsItem(gs))

	do := func(method, path string, body any) (int, map[string]any) {
		var r *http.Request
		if body != nil {
			b, _ := json.Marshal(body)
			r = httptest.NewRequest(method, path, bytes.NewReader(b))
			r.Header.Set("Content-Type", "application/json")
		} else {
			r = httptest.NewRequest(method, path, nil)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	code, out := do("GET", "/api/groups", nil)
	if code != 200 || out["groups"] == nil || out["effective"] == nil {
		t.Fatalf("GET /api/groups = %d %v", code, out)
	}
	code, created := do("POST", "/api/groups", map[string]any{
		"name": "学信网改写", "enabled": true, "rule_ids": []string{"imp-666"},
		"scripts": []string{"a.js"}, "devices": []any{map[string]string{"ip": "10.10.11.10"}},
		"domain_mode": "only", "domains": []string{"my.chsi.com.cn"},
	})
	if code != 201 || created["id"] == nil {
		t.Fatalf("POST /api/groups = %d %v", code, created)
	}
	id, _ := created["id"].(string)

	code, out = do("GET", "/api/groups", nil)
	list, _ := out["groups"].([]any)
	if code != 200 || len(list) != 1 {
		t.Fatalf("GET after create = %d %v", code, out)
	}
	first, _ := list[0].(map[string]any)
	if first["errors"] == nil {
		t.Error("列表项缺少 errors 字段")
	}
	eff, _ := out["effective"].(map[string]any)
	if eff["domain_mode"] != "only" {
		t.Errorf("effective.domain_mode = %v", eff["domain_mode"])
	}

	code, _ = do("PUT", "/api/groups/"+id, map[string]any{
		"name": "改名", "enabled": false, "rule_ids": []string{"imp-666"},
		"domain_mode": "all", "domains": []string{}, "scripts": []string{}, "devices": []any{},
	})
	if code != 200 {
		t.Fatalf("PUT = %d", code)
	}
	code, _ = do("DELETE", "/api/groups/"+id, nil)
	if code != 200 {
		t.Fatalf("DELETE = %d", code)
	}
	code, out = do("GET", "/api/groups", nil)
	list, _ = out["groups"].([]any)
	if code != 200 || len(list) != 0 {
		t.Fatalf("after DELETE groups = %d %v", code, list)
	}
}
