package mcp

import (
	"context"
	"fmt"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/GitterBois/runhooks/internal/gitsync"
)

// [v1.7.2.32] 需求组 Git 仓库同步的 MCP 工具。
// 仓库约定「一个需求组一个顶层文件夹」: 文件夹名 = 需求组名, group.json 为组
// 元数据, 文件夹内 *.js 为该组绑定脚本。支持 用户名密码(basic) / SSH 私钥(ssh)
// 两种认证; 密钥字段只写不读(get 只返回 has_password / has_private_key 标记)。

func registerGitSyncTools(ms *sdk.Server, deps Deps) {
	// ---- get_group_git_sync ------------------------------------------
	sdk.AddTool(ms, &sdk.Tool{
		Name:        "get_group_git_sync",
		Description: "Get NetLoom 需求组 Git 仓库同步配置与最近一次同步结果(密钥不回传, 只给 has_password / has_private_key / has_passphrase 标记)",
	}, func(_ context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
		if deps.GitSync == nil {
			return nil, nil, fmt.Errorf("git sync not configured")
		}
		return captureResult(map[string]any{"config": deps.GitSync.View()})
	})

	// ---- set_group_git_sync ------------------------------------------
	type setGitSyncIn struct {
		URL        *string `json:"url,omitempty" jsonschema:"Git 仓库地址, 支持 https:// / http:// / ssh:// / git@host:path; 省略保持原值"`
		Branch     *string `json:"branch,omitempty" jsonschema:"分支名, 省略保持原值(默认 main)"`
		AuthType   *string `json:"auth_type,omitempty" jsonschema:"认证方式: none(无认证) / basic(用户名密码) / ssh(SSH 私钥); 省略保持原值"`
		Username   *string `json:"username,omitempty" jsonschema:"basic 的用户名, 或 ssh 的用户名(地址没带 user 时补进去); 省略保持原值"`
		Password   *string `json:"password,omitempty" jsonschema:"basic 的密码或访问令牌; 省略或空串保持已保存值不变"`
		PrivateKey *string `json:"private_key,omitempty" jsonschema:"ssh 的私钥(PEM/OpenSSH 格式); 省略或空串保持已保存值不变"`
		Passphrase *string `json:"passphrase,omitempty" jsonschema:"ssh 私钥口令(私钥未加密则留空); 省略或空串保持已保存值不变"`
	}
	sdk.AddTool(ms, &sdk.Tool{
		Name:        "set_group_git_sync",
		Description: "Update NetLoom 需求组 Git 仓库同步配置(局部更新: 省略字段保持原值, 密钥字段只写不读); 保存后调用 run_group_git_sync 执行同步",
	}, func(_ context.Context, _ *sdk.CallToolRequest, in setGitSyncIn) (*sdk.CallToolResult, any, error) {
		if deps.GitSync == nil {
			return nil, nil, fmt.Errorf("git sync not configured")
		}
		cur := deps.GitSync.View()
		req := gitsync.Input{
			URL: cur.URL, Branch: cur.Branch, AuthType: cur.AuthType, Username: cur.Username,
		}
		if in.URL != nil {
			req.URL = *in.URL
		}
		if in.Branch != nil {
			req.Branch = *in.Branch
		}
		if in.AuthType != nil {
			req.AuthType = *in.AuthType
		}
		if in.Username != nil {
			req.Username = *in.Username
		}
		if in.Password != nil {
			req.Password = *in.Password
		}
		if in.PrivateKey != nil {
			req.PrivateKey = *in.PrivateKey
		}
		if in.Passphrase != nil {
			req.Passphrase = *in.Passphrase
		}
		v, err := deps.GitSync.SetConfig(req)
		if err != nil {
			return nil, nil, err
		}
		return captureResult(map[string]any{"ok": true, "config": v})
	})

	// ---- run_group_git_sync ------------------------------------------
	sdk.AddTool(ms, &sdk.Tool{
		Name:        "run_group_git_sync",
		Description: "Pull the configured Git repo and sync 需求组 + scripts into NetLoom (repo: one top-level folder per 需求组, folder name = group name, group.json metadata, *.js bound scripts). Returns added/updated/removed groups, scripts written/removed and warnings",
	}, func(ctx context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
		if deps.GitSync == nil {
			return nil, nil, fmt.Errorf("git sync not configured")
		}
		res, err := deps.GitSync.Sync(ctx)
		if err != nil {
			return nil, nil, err
		}
		return captureResult(map[string]any{"ok": true, "result": res, "config": deps.GitSync.View()})
	})
}
