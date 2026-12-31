package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/GitterBois/runhooks/internal/rules"
)

func Test_Rules_CannotEnableOutsideDemandGroup(t *testing.T) {
	chain, err := rules.NewChain(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := chain.SetActiveRules(nil); err != nil {
		t.Fatal(err)
	}
	mux := NewMux(Deps{Version: "t", Rules: chain})

	post := httptest.NewRecorder()
	mux.ServeHTTP(post, httptest.NewRequest(http.MethodPost, "/api/rules", bytes.NewBufferString(`{"enabled":true,"type":"host_block","match":{"host":"a.test"}}`)))
	if post.Code != http.StatusCreated {
		t.Fatalf("POST %d %s", post.Code, post.Body.String())
	}
	var created rules.Rule
	if err := json.NewDecoder(post.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	if created.Enabled {
		t.Fatal("新建请求 enabled=true 时未默认关闭")
	}

	created.Enabled = true
	body, _ := json.Marshal(created)
	put := httptest.NewRecorder()
	mux.ServeHTTP(put, httptest.NewRequest(http.MethodPut, "/api/rules/"+created.ID, bytes.NewReader(body)))
	if put.Code != http.StatusOK {
		t.Fatalf("PUT %d %s", put.Code, put.Body.String())
	}
	var updated rules.Rule
	if err := json.NewDecoder(put.Body).Decode(&updated); err != nil {
		t.Fatal(err)
	}
	if updated.Enabled {
		t.Fatal("旧客户端 PUT enabled=true 绕过了需求组")
	}

	if err := chain.SetActiveRules([]string{created.ID}); err != nil {
		t.Fatal(err)
	}
	get := httptest.NewRecorder()
	mux.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/rules", nil))
	var list struct {
		Rules []rules.Rule `json:"rules"`
	}
	if err := json.NewDecoder(get.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	for _, r := range list.Rules {
		if r.ID == created.ID && !r.Enabled {
			t.Fatal("被启用需求组选中后，列表仍显示关闭")
		}
	}
}
