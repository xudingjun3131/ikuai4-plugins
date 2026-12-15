package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GitterBois/runhooks/internal/rules"
)

func TestBundleRoundTrip(t *testing.T) {
	dir := t.TempDir()
	chain, err := rules.NewChain(dir)
	if err != nil {
		t.Fatal(err)
	}
	list := []rules.Rule{
		{ID: "imp-a", Enabled: true, Type: "body_replace", Description: "测试规则"},
		{ID: "imp-b", Enabled: true, Type: "header"},
	}
	if err := chain.Save(list); err != nil {
		t.Fatal(err)
	}
	h := bundleHandler(chain)

	// GET: 两种整包文本都在, 且含全部规则
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/rules/bundle", nil))
	var got struct {
		JSON  string `json:"json"`
		YAML  string `json:"yaml"`
		Count int    `json:"count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Count != 2 || !strings.Contains(got.JSON, "imp-a") || !strings.Contains(got.YAML, "imp-b") {
		t.Fatalf("GET bundle 不完整: count=%d json=%q yaml=%q", got.Count, got.JSON[:80], got.YAML[:80])
	}
	if !strings.Contains(got.JSON, `"rules"`) {
		t.Fatal("JSON 缺整包包装")
	}

	// POST: YAML 文本转成 JSON 文本, 不落盘
	post := httptest.NewRecorder()
	body, _ := json.Marshal(map[string]string{"format": "yaml", "text": got.YAML})
	req := httptest.NewRequest(http.MethodPost, "/api/rules/bundle", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(post, req)
	var got2 struct {
		JSON  string `json:"json"`
		Count int    `json:"count"`
	}
	if err := json.Unmarshal(post.Body.Bytes(), &got2); err != nil {
		t.Fatal(err, post.Body.String())
	}
	if got2.Count != 2 || !strings.Contains(got2.JSON, "imp-a") {
		t.Fatalf("YAML->JSON 转换失败: count=%d %s", got2.Count, post.Body.String()[:200])
	}
	if len(chain.List()) != 2 {
		t.Fatal("POST bundle 不应写盘")
	}
}
