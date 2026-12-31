package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/GitterBois/runhooks/internal/groups"
	"github.com/GitterBois/runhooks/internal/rules"
)

// [v1.7.2.36] 规则库分离回归: /api/rules 默认只返回公共规则;
// ?group=<gid> 额外带该组自定义规则; 组自定义规则的单条 GET/PUT/DELETE
// 必须带正确 ?group=<gid>, 否则一律 404(其它需求组不可见)。
func TestRulesAPI_GroupScopedVisibility(t *testing.T) {
	chain, err := rules.NewChain(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := chain.Save([]rules.Rule{
		{ID: "pub-1", Type: "header"},
		{ID: "cus-1", Type: "header"},
		{ID: "grp-abc123-cus2", Type: "host_block"},
	}); err != nil {
		t.Fatalf("chain.Save: %v", err)
	}
	gs, err := groups.NewStore(t.TempDir(), testGroupSources{})
	if err != nil {
		t.Fatalf("groups store: %v", err)
	}
	if _, err := gs.Create(groups.Group{
		ID: "grp-abc123", Name: "组X", Enabled: true,
		RuleIDs:       []string{"pub-1", "grp-abc123-cus2"},
		CustomRuleIDs: []string{"cus-1"},
	}); err != nil {
		t.Fatalf("create group: %v", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/rules", rulesCollection(gs, chain, nil))
	mux.HandleFunc("/api/rules/", rulesItem(gs, chain, nil))

	getList := func(query string) map[string]bool {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/rules"+query, nil))
		if w.Code != 200 {
			t.Fatalf("GET /api/rules%s = %d %s", query, w.Code, w.Body.String())
		}
		var out struct {
			Rules []rules.Rule `json:"rules"`
		}
		if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		set := map[string]bool{}
		for _, r := range out.Rules {
			set[r.ID] = true
		}
		return set
	}

	if got := getList(""); !got["pub-1"] || got["cus-1"] || got["grp-abc123-cus2"] {
		t.Fatalf("public list = %v, want only pub-1", got)
	}
	if got := getList("?group=grp-abc123"); !got["pub-1"] || !got["cus-1"] || !got["grp-abc123-cus2"] {
		t.Fatalf("group-scoped list = %v, want pub-1+cus-1+grp-abc123-cus2", got)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/rules?group=grp-missing", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown group should 404, got %d", w.Code)
	}

	doItem := func(method, query string) int {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/api/rules/cus-1"+query, nil))
		return w.Code
	}
	if code := doItem(http.MethodGet, ""); code != http.StatusNotFound {
		t.Fatalf("GET owned rule without group = %d, want 404", code)
	}
	if code := doItem(http.MethodGet, "?group=grp-other999"); code != http.StatusNotFound {
		t.Fatalf("GET owned rule with wrong group = %d, want 404", code)
	}
	if code := doItem(http.MethodGet, "?group=grp-abc123"); code != http.StatusOK {
		t.Fatalf("GET owned rule with owner group = %d, want 200", code)
	}
	if code := doItem(http.MethodDelete, ""); code != http.StatusNotFound {
		t.Fatalf("DELETE owned rule without group = %d, want 404", code)
	}
	if code := doItem(http.MethodDelete, "?group=grp-abc123"); code != http.StatusNoContent {
		t.Fatalf("DELETE owned rule with owner group = %d, want 204", code)
	}
	// 删除后该组 scoped 列表不再包含 cus-1
	if got := getList("?group=grp-abc123"); got["cus-1"] {
		t.Fatalf("cus-1 should be gone after delete, got %v", got)
	}
}
