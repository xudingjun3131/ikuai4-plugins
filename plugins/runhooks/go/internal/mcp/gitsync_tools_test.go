package mcp_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/GitterBois/runhooks/internal/gitsync"
	"github.com/GitterBois/runhooks/internal/groups"
	"github.com/GitterBois/runhooks/internal/mcp"
	"github.com/GitterBois/runhooks/internal/script"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// [v1.7.2.32] 需求组 Git 同步 MCP 工具: 工具暴露 → 配置读写(密钥不回显) → 失败回执。
func TestStreamableMCPGitSyncTools(t *testing.T) {
	dir := t.TempDir()
	gs, err := groups.NewStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	gallery := script.NewGallery(filepath.Join(dir, "scripts"))
	svc, err := gitsync.NewService(dir, gs, gallery, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := mcp.New(mcp.Deps{Version: "test", Groups: gs, GitSync: svc})
	httpServer := httptest.NewServer(s.HTTPHandler())
	defer httpServer.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client := sdk.NewClient(&sdk.Implementation{Name: "gitsync-test", Version: "1"}, nil)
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
	for _, name := range []string{"get_group_git_sync", "set_group_git_sync", "run_group_git_sync"} {
		if !names[name] {
			t.Fatalf("tools/list missing %s: %v", name, names)
		}
	}

	call := func(name string, args map[string]any) (*sdk.CallToolResult, map[string]any) {
		t.Helper()
		res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.IsError {
			return res, nil
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(textOf(t, res)), &out); err != nil {
			t.Fatalf("%s: decode result: %v", name, err)
		}
		return res, out
	}

	// 初始配置: 默认 none/main
	_, got := call("get_group_git_sync", map[string]any{})
	cfg := got["config"].(map[string]any)
	if cfg["auth_type"] != "none" || cfg["branch"] != "main" || cfg["has_password"] != false {
		t.Fatalf("unexpected initial config: %v", cfg)
	}

	// 配置用户名密码: 密钥不回显
	_, set := call("set_group_git_sync", map[string]any{
		"url": "https://127.0.0.1:1/nope.git", "auth_type": "basic",
		"username": "alice", "password": "mcp-secret-pw",
	})
	if set["ok"] != true {
		t.Fatalf("set_group_git_sync not ok: %v", set)
	}
	rawSet, _ := json.Marshal(set)
	if strings.Contains(string(rawSet), "mcp-secret-pw") {
		t.Fatalf("set response leaks password: %s", rawSet)
	}
	_, got = call("get_group_git_sync", map[string]any{})
	cfg = got["config"].(map[string]any)
	if cfg["has_password"] != true || cfg["username"] != "alice" {
		t.Fatalf("config after set wrong: %v", cfg)
	}
	rawGet, _ := json.Marshal(got)
	if strings.Contains(string(rawGet), "mcp-secret-pw") {
		t.Fatalf("get response leaks password: %s", rawGet)
	}

	// 部分更新: 只改分支, 密钥保持
	_, set = call("set_group_git_sync", map[string]any{"branch": "dev"})
	if set["ok"] != true {
		t.Fatalf("partial set not ok: %v", set)
	}
	cfg = set["config"].(map[string]any)
	if cfg["branch"] != "dev" || cfg["has_password"] != true || cfg["username"] != "alice" {
		t.Fatalf("partial update lost fields: %v", cfg)
	}

	// 非法配置: 直接工具报错
	res, _ := call("set_group_git_sync", map[string]any{"auth_type": "ssh"})
	if !res.IsError {
		t.Fatalf("expected tool error for ssh without key")
	}

	// 执行同步: 关闭端口连接失败 → 工具报错
	res, _ = call("run_group_git_sync", map[string]any{})
	if !res.IsError {
		t.Fatalf("expected run error against closed port")
	}
	if strings.Contains(textOf(t, res), "mcp-secret-pw") {
		t.Fatalf("run error leaks password: %s", textOf(t, res))
	}
}
