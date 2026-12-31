package mcp_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/GitterBois/runhooks/internal/mcp"
	"github.com/GitterBois/runhooks/internal/rules"
	"github.com/GitterBois/runhooks/internal/script"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func textOf(t *testing.T, res *sdk.CallToolResult) string {
	t.Helper()
	if len(res.Content) == 0 {
		t.Fatal("no content")
	}
	tc, ok := res.Content[0].(*sdk.TextContent)
	if !ok {
		t.Fatalf("content type %T", res.Content[0])
	}
	return tc.Text
}

// [apikey v1.1.49.9] maintenance tools: full rule CRUD + script maintenance
// over the official MCP SDK — AI 后台维护规则/脚本的能力面。
func TestStreamableMCPMaintenanceTools(t *testing.T) {
	dir := t.TempDir()
	chain, err := rules.NewChain(dir)
	if err != nil {
		t.Fatal(err)
	}
	gallery := script.NewGallery(filepath.Join(dir, "scripts"))
	rulesChanged, scriptReloads := 0, 0
	s := mcp.New(mcp.Deps{
		Version:        "test",
		Rules:          chain,
		Scripts:        gallery,
		OnRulesChange:  func() { rulesChanged++ },
		OnScriptChange: func() { scriptReloads++ },
	})
	httpServer := httptest.NewServer(s.HTTPHandler())
	defer httpServer.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client := sdk.NewClient(&sdk.Implementation{Name: "maint-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &sdk.StreamableClientTransport{Endpoint: httpServer.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range tools.Tools {
		names[tool.Name] = true
	}
	for _, name := range []string{
		"upsert_rule", "delete_rule", "set_rule_enabled",
		"list_script_templates", "apply_script_template",
		"add_script", "list_scripts", "get_script", "remove_script",
	} {
		if !names[name] {
			t.Fatalf("tools/list missing %s: %v", name, names)
		}
	}

	// upsert_rule creates; second call replaces in place.
	res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "upsert_rule", Arguments: map[string]any{
		"rule": map[string]any{"id": "ai-r1", "enabled": true, "type": "host_block", "match": map[string]any{"host": "ads.example.com"}},
	}})
	if err != nil || res.IsError {
		t.Fatalf("upsert err=%v res=%+v", err, res)
	}
	var up1 struct {
		Replaced bool `json:"replaced"`
	}
	if err := json.Unmarshal([]byte(textOf(t, res)), &up1); err != nil {
		t.Fatal(err)
	}
	if up1.Replaced {
		t.Fatal("first upsert reported replaced")
	}
	res, err = session.CallTool(ctx, &sdk.CallToolParams{Name: "upsert_rule", Arguments: map[string]any{
		"rule": map[string]any{"id": "ai-r1", "enabled": true, "type": "host_block", "match": map[string]any{"host": "x.example.com"}},
	}})
	if err != nil || res.IsError {
		t.Fatalf("upsert#2 err=%v res=%+v", err, res)
	}
	var up2 struct {
		Replaced bool `json:"replaced"`
	}
	_ = json.Unmarshal([]byte(textOf(t, res)), &up2)
	if !up2.Replaced {
		t.Fatal("second upsert should replace")
	}
	list := chain.List()
	found := 0
	for _, r := range list {
		if r.ID == "ai-r1" {
			found++
			if r.Match.Host != "x.example.com" {
				t.Fatalf("replace not applied: %+v", r)
			}
		}
	}
	if found != 1 {
		t.Fatalf("rule count for ai-r1 = %d", found)
	}
	if rulesChanged == 0 {
		t.Fatal("OnRulesChange not fired")
	}

	// Subscription-managed ids rejected.
	res, err = session.CallTool(ctx, &sdk.CallToolParams{Name: "upsert_rule", Arguments: map[string]any{
		"rule": map[string]any{"id": "sub-evil", "type": "host_block"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("sub-* id accepted")
	}

	// set_rule_enabled toggles.
	res, err = session.CallTool(ctx, &sdk.CallToolParams{Name: "set_rule_enabled", Arguments: map[string]any{"id": "ai-r1", "enabled": false}})
	if err != nil || res.IsError {
		t.Fatalf("set_rule_enabled err=%v res=%+v", err, res)
	}
	for _, r := range chain.List() {
		if r.ID == "ai-r1" && r.Enabled {
			t.Fatal("disable not applied")
		}
	}

	// delete_rule removes; second delete fails.
	res, err = session.CallTool(ctx, &sdk.CallToolParams{Name: "delete_rule", Arguments: map[string]any{"id": "ai-r1"}})
	if err != nil || res.IsError {
		t.Fatalf("delete_rule err=%v res=%+v", err, res)
	}
	for _, r := range chain.List() {
		if r.ID == "ai-r1" {
			t.Fatal("rule not deleted")
		}
	}
	if res, err = session.CallTool(ctx, &sdk.CallToolParams{Name: "delete_rule", Arguments: map[string]any{"id": "ai-r1"}}); err == nil && !res.IsError {
		t.Fatal("deleting missing rule should fail")
	}

	// Scripts: templates list → apply → custom add → read → remove.
	res, err = session.CallTool(ctx, &sdk.CallToolParams{Name: "list_script_templates", Arguments: map[string]any{}})
	if err != nil || res.IsError {
		t.Fatalf("templates err=%v res=%+v", err, res)
	}
	var tpl struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal([]byte(textOf(t, res)), &tpl); err != nil {
		t.Fatal(err)
	}
	if tpl.Count < 1 {
		t.Fatalf("no templates: %s", textOf(t, res))
	}
	var tplList struct {
		Templates []struct {
			ID string `json:"id"`
		} `json:"templates"`
	}
	_ = json.Unmarshal([]byte(textOf(t, res)), &tplList)
	res, err = session.CallTool(ctx, &sdk.CallToolParams{Name: "apply_script_template", Arguments: map[string]any{
		"id": tplList.Templates[0].ID, "name": "ai-applied.js",
	}})
	if err != nil || res.IsError {
		t.Fatalf("apply err=%v res=%+v", err, res)
	}
	if _, err := os.Stat(filepath.Join(dir, "scripts", "ai-applied.js")); err != nil {
		t.Fatalf("applied file missing: %v", err)
	}

	customJS := "function onResponse(flow){ flow.response.headers.set('x-ai','1'); }"
	res, err = session.CallTool(ctx, &sdk.CallToolParams{Name: "add_script", Arguments: map[string]any{"name": "ai-custom", "content": customJS}})
	if err != nil || res.IsError {
		t.Fatalf("add_script err=%v res=%+v", err, res)
	}
	res, err = session.CallTool(ctx, &sdk.CallToolParams{Name: "get_script", Arguments: map[string]any{"name": "ai-custom.js"}})
	if err != nil || res.IsError {
		t.Fatalf("get_script err=%v res=%+v", err, res)
	}
	if !strings.Contains(textOf(t, res), "x-ai") {
		t.Fatalf("script content lost: %s", textOf(t, res))
	}
	res, err = session.CallTool(ctx, &sdk.CallToolParams{Name: "list_scripts", Arguments: map[string]any{}})
	if err != nil || res.IsError || !strings.Contains(textOf(t, res), "ai-custom.js") {
		t.Fatalf("list_scripts err=%v res=%+v", err, res)
	}
	res, err = session.CallTool(ctx, &sdk.CallToolParams{Name: "remove_script", Arguments: map[string]any{"name": "ai-custom.js"}})
	if err != nil || res.IsError {
		t.Fatalf("remove_script err=%v res=%+v", err, res)
	}
	if _, err := os.Stat(filepath.Join(dir, "scripts", "ai-custom.js")); !os.IsNotExist(err) {
		t.Fatalf("script still present: %v", err)
	}
	if scriptReloads < 3 {
		t.Fatalf("script reload callbacks=%d", scriptReloads)
	}
}
