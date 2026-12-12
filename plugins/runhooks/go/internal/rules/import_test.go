package rules_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/GitterBois/runhooks/internal/httpx"
	"github.com/GitterBois/runhooks/internal/proxy"
	"github.com/GitterBois/runhooks/internal/rules"
)

// [rules-import v1.2.1.0] admin 实贴格式: Reqable 类工具规则导出包。
const appExportSample = `{
  "created_at": 1796581017201,
  "name": "666",
  "updated_at": 1796976484773.8152,
  "mitm": 1,
  "locked": 0,
  "enabled": true,
  "paths": [
    {
      "path": "",
      "query": "",
      "host": "my.chsi.com.cn",
      "schema": "ALL",
      "rules": [
        {"type":"response","mode":"regular","regularExpression":1,
         "matchKey":"\"yxmc\":\"[^\"]*\"","modifyValue":"\"yxmc\":\"上海大学\"",
         "regularAction":"modifyBody","headerAction":"add","mockType":"local","redirectCode":"code302"},
        {"type":"response","mode":"regular","regularExpression":1,
         "matchKey":"\"byrq\":\"(?:\\\\\\\\u[0-9a-fA-F]{4}\\\\\\\\u[0-9a-fA-F]{4}){11}\"",
         "modifyValue":"\"byrq\":\"2030年06月30日\"","regularAction":"modifyBody"}
      ],
      "pathMode": 1,
      "port": "",
      "method": "ALL",
      "regrexPath": "^https?://.*\\.chsi\\.com\\.cn/.*"
    }
  ]
}`

func TestImportAppExportSample(t *testing.T) {
	out, err := rules.ImportRuleText(appExportSample, "auto")
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("want 2 rules, got %d: %+v", len(out), out)
	}
	r0 := out[0]
	if r0.ID != "imp-666" {
		t.Fatalf("id = %q", r0.ID)
	}
	if r0.Type != rules.TypeBodyReplace || r0.BodyReplace == nil {
		t.Fatalf("type = %v", r0.Type)
	}
	if r0.Match.Host != "my.chsi.com.cn" || r0.Match.Path != "" || len(r0.Match.Methods) != 0 {
		t.Fatalf("match = %+v (regrexPath 带 scheme 应映射为不限路径)", r0.Match)
	}
	if !r0.BodyReplace.Regex || r0.BodyReplace.Phase != "response" {
		t.Fatalf("body_replace = %+v", r0.BodyReplace)
	}
	if r0.BodyReplace.From != `"yxmc":"[^"]*"` || r0.BodyReplace.To != `"yxmc":"上海大学"` {
		t.Fatalf("from/to = %q / %q", r0.BodyReplace.From, r0.BodyReplace.To)
	}
	// 第二条: \\u 双反斜杠形式原样保留(admin 原文如此), regex=true。
	if out[1].BodyReplace.From != `"byrq":"(?:\\\\u[0-9a-fA-F]{4}\\\\u[0-9a-fA-F]{4}){11}"` {
		t.Fatalf("raw matchKey lost: %q", out[1].BodyReplace.From)
	}
	if !out[1].BodyReplace.Regex {
		t.Fatal("mode=regular 应映射 regex=true")
	}
}

func TestImportAppExportDisabled(t *testing.T) {
	in := `{"name":"x","enabled":false,"paths":[{"host":"a.com","rules":[{"type":"response","regularAction":"modifyBody","mode":"regular","matchKey":"a","modifyValue":"b"}]}]}`
	out, err := rules.ImportRuleText(in, "auto")
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out[0].Enabled {
		t.Fatalf("enabled 未继承: %+v", out)
	}
}

func TestImportRuleTextJSONAndYAML(t *testing.T) {
	// YAML 单条。
	yamlText := "id: y-r1\ntype: host_block\nmatch:\n  host: ads.example.com"
	out, err := rules.ImportRuleText(yamlText, "")
	if err != nil || len(out) != 1 || out[0].Type != "host_block" || out[0].ID != "y-r1" {
		t.Fatalf("yaml import: %v %+v", err, out)
	}
	if !out[0].Enabled {
		t.Fatal("缺 enabled 应默认 true")
	}
	// rules.json 包装形态(JSON)。
	wrapped := `{"rules":[{"id":"j1","type":"header","match":{"host":"a"},"header":{"phase":"response","set":{"x":"1"}}}]}`
	out, err = rules.ImportRuleText(wrapped, "")
	if err != nil || len(out) != 1 || out[0].ID != "j1" || out[0].Header == nil {
		t.Fatalf("wrapped: %v %+v", err, out)
	}
	// sub-* 拒绝。
	if _, err := rules.ImportRuleText(`{"id":"sub-x","type":"host_block"}`, ""); err == nil {
		t.Fatal("sub-* 应拒绝")
	}
}

func TestRegexBodyReplaceHook(t *testing.T) {
	dir := t.TempDir()
	c, err := rules.NewChain(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Save([]rules.Rule{{
		ID: "re1", Enabled: true, Type: rules.TypeBodyReplace,
		Match:       rules.Match{Host: "ex.com"},
		BodyReplace: &rules.BodyReplace{Phase: "response", From: `"v":"[^"]*"`, To: `"v":"fixed"`, Regex: true},
	}}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "http://ex.com/", nil)
	resp := &http.Response{
		StatusCode: 200,
		Header:     make(http.Header),
		Body:       io.NopCloser(bytes.NewReader([]byte(`{"v":"old","k":1}`))),
		Request:    req,
	}
	out, act := c.OnResponse(resp)
	if act != proxy.ResponseContinue {
		t.Fatal(act)
	}
	b, _ := io.ReadAll(out.Body)
	if !strings.Contains(string(b), `"v":"fixed"`) || strings.Contains(string(b), `"old"`) {
		t.Fatalf("regex replace failed: %s", b)
	}
}

func TestLiteralBodyReplaceUnaffected(t *testing.T) {
	c, err := rules.NewChain(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Save([]rules.Rule{{
		ID: "lit", Enabled: true, Type: rules.TypeBodyReplace,
		BodyReplace: &rules.BodyReplace{Phase: "response", From: "a.c", To: "b.c"},
	}}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "http://ex.com/", nil)
	// 字面量模式: a.c 不应被当正则(任意字符)命中 "abc"。
	resp := &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader([]byte("abc xyz"))), Request: req}
	out, _ := c.OnResponse(resp)
	b, _ := io.ReadAll(out.Body)
	if string(b) != "abc xyz" {
		t.Fatalf("literal mode should not regex-match: %s", b)
	}
}

func TestCompilePseudoRETranslateUnicodeEscapes(t *testing.T) {
	re, err := httpx.CompilePseudoRE(`"byrq":"(?:\u[0-9a-fA-F]{4}\u[0-9a-fA-F]{4}){11}"`)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	// 22 个 \uXXXX 转义(模式每组 2 个转义 × {11} 次, 模拟被转义的中文日期串)。
	body := `"byrq":"` + strings.Repeat(`\u4e2d`, 22) + `"`
	if !re.MatchString(body) {
		t.Fatalf("pattern should match escaped unicode body: %s", body)
	}
}

// [v1.4.1] admin 原文是双反斜杠形式 \\u(解码后已是合法 RE2), 原样编译必须通过,
// 不能被 \u→\\u 翻译再损坏。
func TestCompilePseudoREDoubleEscapedAsIs(t *testing.T) {
	pattern := `"byrq":"(?:\\u[0-9a-fA-F]{4}\\u[0-9a-fA-F]{4}){11}"` // 实际含 \\u(双反斜杠)
	if _, err := regexp.Compile(pattern); err != nil {
		t.Fatalf("precondition: double-escaped should already be valid RE2: %v", err)
	}
	re, err := httpx.CompilePseudoRE(pattern)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	body := `"byrq":"` + strings.Repeat(`\u4e2d`, 22) + `"`
	if !re.MatchString(body) {
		t.Fatalf("double-escaped pattern should match escaped unicode body: %s", body)
	}
}

func TestUpsertRulesReplacesInPlace(t *testing.T) {
	c, err := rules.NewChain(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Save([]rules.Rule{{ID: "keep", Enabled: true, Type: rules.TypeHighlight, Highlight: &rules.Highlight{Color: "#fff"}}}); err != nil {
		t.Fatal(err)
	}
	repl, app, err := c.UpsertRules([]rules.Rule{{ID: "keep", Enabled: false, Type: rules.TypeHighlight, Highlight: &rules.Highlight{Color: "#000"}}})
	if err != nil || repl != 1 || app != 0 {
		t.Fatalf("upsert#1 repl=%d app=%d err=%v", repl, app, err)
	}
	repl, app, err = c.UpsertRules([]rules.Rule{{ID: "new2", Enabled: true, Type: rules.TypeHostBlock, Match: rules.Match{Host: "x.com"}}})
	if err != nil || repl != 0 || app != 1 {
		t.Fatalf("upsert#2: %d/%d %v", repl, app, err)
	}
	if got := c.List(); len(got) != 2 {
		t.Fatalf("list=%d", len(got))
	}
	_ = json.Marshal
}
