package mcp_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/GitterBois/runhooks/internal/groups"
	"github.com/GitterBois/runhooks/internal/mcp"
	"github.com/GitterBois/runhooks/internal/rules"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// [v1.7.2.31] 需求组 MCP 工具: 建组 → 加域名 → 生效 → 删组 全链路。
func TestStreamableMCPGroupTools(t *testing.T) {
	dir := t.TempDir()
	chain, err := rules.NewChain(dir)
	if err != nil {
		t.Fatal(err)
	}
	store, err := groups.NewStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := mcp.New(mcp.Deps{Version: "test", Rules: chain, Groups: store})
	httpServer := httptest.NewServer(s.HTTPHandler())
	defer httpServer.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client := sdk.NewClient(&sdk.Implementation{Name: "groups-test", Version: "1"}, nil)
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
		"list_groups", "get_group", "create_group", "update_group", "delete_group",
		"set_group_enabled", "add_group_domains", "remove_group_domains",
	} {
		if !names[name] {
			t.Fatalf("tools/list missing %s: %v", name, names)
		}
	}

	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.IsError {
			t.Fatalf("%s tool error: %s", name, textOf(t, res))
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(textOf(t, res)), &out); err != nil {
			t.Fatalf("%s: decode result: %v", name, err)
		}
		return out
	}

	// 1) 建组: 只给 name + domains, 期望 enabled=true、domain_mode 自动 only。
	created := call("create_group", map[string]any{
		"name":    "AI 建的单",
		"domains": []any{"API.Example.com", "*.foo.com"},
	})
	if created["ok"] != true {
		t.Fatalf("create_group not ok: %v", created)
	}
	g := created["group"].(map[string]any)
	id, _ := g["id"].(string)
	if id == "" {
		t.Fatalf("create_group returned empty id: %v", g)
	}
	if g["enabled"] != true || g["domain_mode"] != "only" {
		t.Fatalf("create defaults wrong: enabled=%v domain_mode=%v", g["enabled"], g["domain_mode"])
	}
	domains := g["domains"].([]any)
	if len(domains) != 2 || domains[0] != "api.example.com" || domains[1] != "*.foo.com" {
		t.Fatalf("domains not normalized: %v", domains)
	}
	eff := created["effective"].(map[string]any)
	if eff["domain_mode"] != "only" {
		t.Fatalf("effective domain_mode=%v, want only", eff["domain_mode"])
	}
	if got := eff["domains"].([]any); len(got) != 2 {
		t.Fatalf("effective domains=%v", got)
	}

	// 2) 追加域名: 已存在的跳过, 新的入库并立即可见。
	addedOut := call("add_group_domains", map[string]any{
		"id":      id,
		"domains": []any{"api.example.com", "new.example.com"},
	})
	if a := addedOut["added"].([]any); len(a) != 1 || a[0] != "new.example.com" {
		t.Fatalf("added=%v", addedOut["added"])
	}
	if sk := addedOut["skipped"].([]any); len(sk) != 1 || sk[0] != "api.example.com" {
		t.Fatalf("skipped=%v", addedOut["skipped"])
	}
	eff = addedOut["effective"].(map[string]any)
	if got := eff["domains"].([]any); len(got) != 3 {
		t.Fatalf("effective domains after add=%v", got)
	}

	// 3) 局部更新: 只改 name/enabled, 其余字段保持不变。
	upd := call("update_group", map[string]any{"id": id, "name": "改名", "enabled": false})
	ug := upd["group"].(map[string]any)
	if ug["name"] != "改名" || ug["enabled"] != false {
		t.Fatalf("update_group name/enabled wrong: %v", ug)
	}
	if len(ug["domains"].([]any)) != 3 || ug["domain_mode"] != "only" {
		t.Fatalf("update_group clobbered domains: %v", ug)
	}
	if eff := upd["effective"].(map[string]any); eff["enabled"] != false {
		t.Fatalf("disabled group still effective: %v", eff["enabled"])
	}

	// 4) 启停工具。
	on := call("set_group_enabled", map[string]any{"id": id, "enabled": true})
	if on["group"].(map[string]any)["enabled"] != true {
		t.Fatalf("set_group_enabled failed: %v", on)
	}

	// 5) 移除域名。
	rm := call("remove_group_domains", map[string]any{"id": id, "domains": []any{"*.FOO.COM"}})
	if r := rm["removed"].([]any); len(r) != 1 || r[0] != "*.foo.com" {
		t.Fatalf("removed=%v", rm["removed"])
	}
	if got := rm["group"].(map[string]any)["domains"].([]any); len(got) != 2 {
		t.Fatalf("domains after remove=%v", got)
	}

	// 6) 列表包含该组。
	list := call("list_groups", map[string]any{})
	if c := int(list["count"].(float64)); c != 1 {
		t.Fatalf("list_groups count=%d", c)
	}

	// 7) 非法 domain_mode 被拒。
	if res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "update_group", Arguments: map[string]any{"id": id, "domain_mode": "bogus"}}); err != nil || !res.IsError {
		t.Fatalf("invalid domain_mode should fail: err=%v res=%v", err, res)
	}

	// 8) 删组后 get_group 报错。
	del := call("delete_group", map[string]any{"id": id})
	if del["ok"] != true {
		t.Fatalf("delete_group: %v", del)
	}
	res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "get_group", Arguments: map[string]any{"id": id}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatalf("get_group after delete should fail: %s", textOf(t, res))
	}
}
