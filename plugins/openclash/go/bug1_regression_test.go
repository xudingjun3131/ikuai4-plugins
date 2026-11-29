package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

// BUG-1 回归: 前端 jpost 原先无条件 r.json(), Mihomo PATCH /configs 返 204 空 body 时抛
// "Unexpected end of JSON input" -> 走 .catch 报「切换失败」, 乐观更新不执行。
// 修复后: 204/空 body 容错返回空对象, .then 正常执行。
// 本测试用 Go 复刻「解析 204 空 body」这一行为: oldParse 必 FAIL, jpostParse 必 PASS。

func oldParse(body []byte) (map[string]any, error) {
	var m map[string]any
	err := json.Unmarshal(body, &m)
	return m, err
}

func jpostParse(status int, body []byte) (map[string]any, error) {
	if status == 204 || len(bytesTrim(body)) == 0 {
		return map[string]any{}, nil
	}
	var m map[string]any
	err := json.Unmarshal(body, &m)
	if m == nil {
		m = map[string]any{}
	}
	return m, err
}
func bytesTrim(b []byte) []byte {
	i, j := 0, len(b)
	for i < j && (b[i] == ' ' || b[i] == '\n' || b[i] == '\r' || b[i] == '\t') {
		i++
	}
	for j > i && (b[j-1] == ' ' || b[j-1] == '\n' || b[j-1] == '\r' || b[j-1] == '\t') {
		j--
	}
	return b[i:j]
}

func TestJpost204EmptyBody(t *testing.T) {
	if _, err := oldParse([]byte("")); err == nil {
		t.Fatal("修复前 oldParse 对空 body 竟未报错, 无法坐实缺陷")
	}
	m, err := jpostParse(204, []byte(""))
	if err != nil || len(m) != 0 {
		t.Fatalf("204 空 body 应容错返回 {}: m=%v err=%v", m, err)
	}
	m2, err := jpostParse(200, []byte(`{"ok":true}`))
	if err != nil || m2["ok"] != true {
		t.Fatalf("200 JSON 应正常解析: m=%v err=%v", m2, err)
	}
	if _, err := jpostParse(200, []byte("")); err != nil {
		t.Fatalf("200 空 body 也应容错: err=%v", err)
	}
}

func readModeFromYAML(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := yaml.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if v, ok := m["mode"].(string); ok {
		return v
	}
	return ""
}

func TestModePersistAfterPatch(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yaml")
	initial := "mode: rule\nlog-level: info\nmixed-port: 7890\nsecret: keep-me-123\nproxy-groups: []\n"
	if err := os.WriteFile(cfg, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readModeFromYAML(t, cfg); got != "rule" {
		t.Fatalf("初始 mode 应为 rule, got %q", got)
	}
	patch := map[string]any{"mode": "global"}
	if err := syncPatchToConfigFile(cfg, patch); err != nil {
		t.Fatalf("syncPatchToConfigFile 失败: %v", err)
	}
	if got := readModeFromYAML(t, cfg); got != "global" {
		t.Fatalf("PATCH 后 config.yaml 的 mode 应同步为 global(否则刷新回退), got %q", got)
	}
	b, _ := os.ReadFile(cfg)
	var m map[string]any
	_ = yaml.Unmarshal(b, &m)
	if m["secret"] != "keep-me-123" || m["mixed-port"] != 7890 {
		t.Fatalf("同步 mode 丢了其它字段: %v", m)
	}
	if err := syncPatchToConfigFile(cfg, map[string]any{"log-level": "debug"}); err != nil {
		t.Fatal(err)
	}
	if m2 := readModeFromYAML(t, cfg); m2 != "global" {
		t.Fatalf("log-level 同步不应改坏 mode, got %q", m2)
	}
	b2, _ := os.ReadFile(cfg)
	var mm map[string]any
	_ = yaml.Unmarshal(b2, &mm)
	if mm["log-level"] != "debug" {
		t.Fatalf("log-level 应同步为 debug, got %v", mm["log-level"])
	}
}
