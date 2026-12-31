package api

import (
	"encoding/json"
	"testing"

	"gopkg.in/yaml.v3"
)

// [v1.7.2.1] 订阅整包: JSON/YAML 互转无损、字段一致、非对象拒绝。
func TestParseBundleTextRoundTrip(t *testing.T) {
	doc := map[string]any{
		"subscription": map[string]any{"id": "sub-test", "name": "测试订阅", "url": "https://example.com/list"},
		"format":       "quanx",
		"rules": []any{
			map[string]any{"type": "DOMAIN-SUFFIX", "value": "example.com", "policy": "PROXY", "line": 1, "raw": "DOMAIN-SUFFIX,example.com,PROXY"},
		},
		"rewrites":    []any{map[string]any{"pattern": "^https://x", "kind": "response-body", "value": "a.js", "line": 2, "raw": "x"}},
		"scripts":     []any{map[string]any{"name": "a.js", "kind": "response-body", "source": "var a=1;", "line": 3}},
		"mitm_hosts":  []any{"example.com"},
		"remote_refs": []any{},
		"warnings":    []any{},
		"skipped":     0,
	}
	jb, _ := json.MarshalIndent(doc, "", "  ")

	// JSON 进 → 两种文本出
	fromJSON, err := parseBundleText(string(jb), "json")
	if err != nil {
		t.Fatalf("parse json: %v", err)
	}
	cj, cy, err := bundleTextsOf(fromJSON)
	if err != nil {
		t.Fatalf("bundleTextsOf: %v", err)
	}
	if bundleCount(fromJSON) != 4 {
		t.Fatalf("count=%d want 4", bundleCount(fromJSON))
	}

	// YAML 出 → 再解析回来, 字段集合必须与 JSON 一致(不因 yaml 字段名丢 key)
	var yamlBack any
	if err := yaml.Unmarshal([]byte(cy), &yamlBack); err != nil {
		t.Fatalf("yaml output invalid: %v", err)
	}
	fromYAML, err := parseBundleText(cy, "yaml")
	if err != nil {
		t.Fatalf("parse yaml back: %v", err)
	}
	var a, b any
	_ = json.Unmarshal([]byte(cj), &a)
	_ = json.Unmarshal([]byte(cjFrom(fromYAML)), &b)
	ja, _ := json.Marshal(a)
	jb2, _ := json.Marshal(b)
	if string(ja) != string(jb2) {
		t.Fatalf("json/yaml roundtrip mismatch:\n%s\n%s", ja, jb2)
	}
}

// 非对象文档必须拒绝(避免把一条单规则当整包导入)。
func TestParseBundleTextRejectsNonObject(t *testing.T) {
	if _, err := parseBundleText(`[{"type":"DOMAIN"}]`, "json"); err == nil {
		t.Fatal("bare array should be rejected: 要的是整包对象, 不是单条规则")
	}
	if _, err := parseBundleText(``, "auto"); err == nil {
		t.Fatal("empty text should be rejected")
	}
}

func cjFrom(m map[string]any) string {
	b, _ := json.Marshal(m)
	return string(b)
}

func bundleTextsOf(m map[string]any) (string, string, error) {
	j, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", "", err
	}
	y, err := yaml.Marshal(m)
	return string(j), string(y), err
}
