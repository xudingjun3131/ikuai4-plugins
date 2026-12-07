package main

import (
 "net/http/httptest"
 "os"
 "path/filepath"
 "strings"
 "testing"
)

// [custom-rules v1.0.24] 订阅更新不再覆盖自定义规则: config.rules = custom ++ sub。
func Test_mergeConfig_prepends_custom_rules(t *testing.T) {
 base := "mixed-port: 7890\nrules:\n  - MATCH,PROXY\n"
 sub := map[string]any{
  "proxies": []any{map[string]any{"name": "P1", "type": "ss", "server": "x", "port": 1, "cipher": "aes-128-gcm", "password": "p"}},
  "rules":   []any{"MATCH,PROXY"},
 }
 custom := []string{"DOMAIN-SUFFIX,mine.example,DIRECT", "DOMAIN-KEYWORD,foo,PROXY"}
 out, subRules, counts, err := mergeConfig(base, sub, custom)
 if err != nil { t.Fatal(err) }
 if len(subRules) != 1 || subRules[0] != "MATCH,PROXY" { t.Fatalf("subRules=%v", subRules) }
 if counts["rules"] != 3 { t.Fatalf("rules=%d want 3", counts["rules"]) }
 i := strings.Index(out, "DOMAIN-SUFFIX,mine.example,DIRECT")
 j := strings.Index(out, "MATCH,PROXY")
 if i < 0 || j < 0 || i > j { t.Fatalf("自定义规则未置顶: i=%d j=%d\n%s", i, j, out) }
}

// 迁移 + 自定义块读写 + 重建顺序。
func Test_customRules_baseline_and_rebuild(t *testing.T) {
 dir := t.TempDir()
 cfg := filepath.Join(dir, "config.yaml")
 if err := os.WriteFile(cfg, []byte("mixed-port: 7890\nrules:\n  - MATCH,PROXY\n"), 0o644); err != nil { t.Fatal(err) }
 a := &App{DataDir: dir, Core: &Core{ConfigPath: cfg}}
 sub, err := a.loadSubRules() // 首次触发迁移
 if err != nil { t.Fatal(err) }
 if len(sub) != 1 || sub[0] != "MATCH,PROXY" { t.Fatalf("迁移基线=%v", sub) }
 if _, err := os.Stat(a.subRulesPath()); err != nil { t.Fatal("sub-rules.json 未落盘") }
 custom := []string{"DOMAIN-SUFFIX,a.example,DIRECT"}
 if err := a.saveCustomRules(custom); err != nil { t.Fatal(err) }
 if got := a.loadCustomRules(); len(got) != 1 || got[0] != custom[0] { t.Fatalf("loadCustomRules=%v", got) }
 text, err := a.rebuildRulesText(a.loadCustomRules(), sub)
 if err != nil { t.Fatal(err) }
 i, j := strings.Index(text, "DOMAIN-SUFFIX,a.example,DIRECT"), strings.Index(text, "MATCH,PROXY")
 if i < 0 || j < 0 || i > j { t.Fatalf("重建顺序错:\n%s", text) }
}

// GET /api/rules/custom 只回自定义块 + 订阅基线计数。
func Test_customRulesGet_shape(t *testing.T) {
 dir := t.TempDir()
 cfg := filepath.Join(dir, "config.yaml")
 _ = os.WriteFile(cfg, []byte("rules:\n  - MATCH,DIRECT\n"), 0o644)
 a := &App{DataDir: dir, Core: &Core{ConfigPath: cfg}}
 _ = a.saveCustomRules([]string{"DOMAIN,exact.example,DIRECT"})
 w := httptest.NewRecorder()
 a.hCustomRulesGet(w, httptest.NewRequest("GET", "/api/rules/custom", nil))
 if w.Code != 200 { t.Fatalf("status=%d", w.Code) }
 b := w.Body.String()
 if !strings.Contains(b, "DOMAIN,exact.example,DIRECT") || !strings.Contains(b, `"subCount":1`) || !strings.Contains(b, `"count":1`) {
  t.Fatalf("响应缺字段: %s", b)
 }
 if strings.Contains(b, "MATCH,DIRECT") { t.Fatal("GET 不应回订阅规则整表") }
}
