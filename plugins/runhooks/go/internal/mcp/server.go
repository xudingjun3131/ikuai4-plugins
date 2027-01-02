package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/GitterBois/runhooks/internal/capture"
	"github.com/GitterBois/runhooks/internal/gitsync"
	"github.com/GitterBois/runhooks/internal/groups"
	"github.com/GitterBois/runhooks/internal/protocol"
	"github.com/GitterBois/runhooks/internal/rest"
	"github.com/GitterBois/runhooks/internal/rules"
	"github.com/GitterBois/runhooks/internal/script"
	"github.com/GitterBois/runhooks/internal/store"
	"github.com/GitterBois/runhooks/internal/subscription"
)

// Deps wires capture store, optional REST client, and rules for MCP tools.
type Deps struct {
	Store   *store.Store
	REST    *rest.Service
	Rules   *rules.Chain
	Capture *capture.Policy
	Subs    *subscription.Manager
	Scripts *script.Gallery
	// [v1.7.2.31] Groups 需求组存储: capture_policy.domains / groups 的唯一
	// 写入口(经 groups.Store 合并启用组后统一下发)。
	Groups *groups.Store
	// [v1.7.2.32] GitSync 需求组 Git 仓库同步服务(配置读写 + 立即同步)。
	GitSync *gitsync.Service
	Protocol *protocol.Manager
	// OnRulesChange / OnScriptChange notify the engine of out-of-band rule /
	// script changes made via MCP (reverse proxy listeners, script reload).
	OnRulesChange  func()
	OnScriptChange func()
	Version        string
}

// Server is the Model Context Protocol server for proxying (local only).
type Server struct {
	deps   Deps
	mcp    *mcp.Server
	httpH  http.Handler
	legacy *legacyHTTP // simple REST-style /api/mcp/* kept for UI
}

// New builds an MCP server with tools over the official Go SDK.
func New(deps Deps) *Server {
	s := &Server{
		deps:   deps,
		legacy: &legacyHTTP{sink: deps.Store},
	}
	version := deps.Version
	if version == "" {
		version = "1.0.0"
	}
	ms := mcp.NewServer(&mcp.Implementation{
		Name:    "netloom",
		Version: version,
	}, nil)
	registerTools(ms, deps)
	s.mcp = ms
	s.httpH = mcp.NewStreamableHTTPHandler(func(_ *http.Request) *mcp.Server {
		return ms
	}, nil)
	return s
}

// HTTPHandler is the Streamable HTTP MCP endpoint (mount at /mcp).
func (s *Server) HTTPHandler() http.Handler {
	if s == nil || s.httpH == nil {
		return http.NotFoundHandler()
	}
	return s.httpH
}

// LegacyHandler keeps GET /api/mcp/tools + POST /api/mcp/call for the web UI.
func (s *Server) LegacyHandler() http.HandlerFunc {
	if s == nil || s.legacy == nil {
		return func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "mcp unavailable", http.StatusServiceUnavailable)
		}
	}
	return s.legacy.Handler()
}

// RunStdio serves MCP over stdin/stdout until the client disconnects.
func (s *Server) RunStdio(ctx context.Context) error {
	if s == nil || s.mcp == nil {
		return fmt.Errorf("mcp: nil server")
	}
	return s.mcp.Run(ctx, &mcp.StdioTransport{})
}

// MCP returns the underlying SDK server (tests).
func (s *Server) MCP() *mcp.Server { return s.mcp }

func registerTools(ms *mcp.Server, deps Deps) {
	type listIn struct {
		Host           string `json:"host,omitempty" jsonschema:"filter by host substring"`
		Method         string `json:"method,omitempty" jsonschema:"HTTP method filter"`
		Status         int    `json:"status,omitempty" jsonschema:"response status code filter"`
		Q              string `json:"q,omitempty" jsonschema:"free-text query"`
		Device         string `json:"device,omitempty" jsonschema:"LAN device IP, MAC or name"`
		RuleID         string `json:"rule_id,omitempty" jsonschema:"matched rewrite rule ID"`
		SubscriptionID string `json:"subscription_id,omitempty" jsonschema:"matched subscription ID"`
		Limit          int    `json:"limit,omitempty" jsonschema:"max flows to return (default 50)"`
	}
	mcp.AddTool(ms, &mcp.Tool{
		Name:        "list_flows",
		Description: "List captured HTTP(S) flows from the MITM proxy buffer",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, any, error) {
		// structuredContent MUST be a JSON object (OpenCode wrapper rejects bare arrays).
		type brief struct {
			ID          string                `json:"id"`
			Method      string                `json:"method"`
			URL         string                `json:"url"`
			Status      int                   `json:"status"`
			Scheme      string                `json:"scheme,omitempty"`
			Attribution store.FlowAttribution `json:"attribution"`
		}
		type listOut struct {
			Flows []brief `json:"flows"`
			Count int     `json:"count"`
		}
		out := listOut{Flows: []brief{}}
		if deps.Store != nil {
			list := deps.Store.List(store.Filter{
				Host: in.Host, Method: in.Method, Status: in.Status, Q: in.Q,
				Device: in.Device, RuleID: in.RuleID, SubscriptionID: in.SubscriptionID,
			})
			limit := in.Limit
			if limit <= 0 {
				limit = 50
			}
			if len(list) > limit {
				list = list[:limit]
			}
			for _, f := range list {
				out.Flows = append(out.Flows, brief{
					ID: string(f.ID), Method: f.Request.Method, URL: f.Request.URL,
					Status: f.Response.Status, Scheme: f.Scheme, Attribution: f.Attribution,
				})
			}
		}
		out.Count = len(out.Flows)
		b, _ := json.MarshalIndent(out, "", "  ")
		return textResult(string(b)), out, nil
	})

	type idIn struct {
		ID string `json:"id" jsonschema:"flow id from list_flows"`
	}
	mcp.AddTool(ms, &mcp.Tool{
		Name:        "get_flow",
		Description: "Get one captured flow by id (headers, bodies, timing metadata)",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in idIn) (*mcp.CallToolResult, any, error) {
		if deps.Store == nil || in.ID == "" {
			return nil, nil, fmt.Errorf("id required")
		}
		f, ok := deps.Store.Get(store.FlowID(in.ID))
		if !ok {
			return nil, nil, fmt.Errorf("flow %q not found", in.ID)
		}
		b, _ := json.MarshalIndent(f, "", "  ")
		return textResult(string(b)), f, nil
	})

	mcp.AddTool(ms, &mcp.Tool{
		Name:        "clear_flows",
		Description: "Clear the in-memory capture buffer",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		if deps.Store != nil {
			deps.Store.Clear()
		}
		return textResult(`{"ok":true}`), map[string]any{"ok": true}, nil
	})

	type pauseIn struct {
		Paused bool `json:"paused" jsonschema:"true to pause capture, false to resume"`
	}
	mcp.AddTool(ms, &mcp.Tool{
		Name:        "set_capture_paused",
		Description: "Pause or resume MITM capture (paused skips adding new flows)",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in pauseIn) (*mcp.CallToolResult, any, error) {
		if deps.Store != nil {
			deps.Store.SetCapturePaused(in.Paused)
		}
		out := map[string]any{"paused": in.Paused}
		b, _ := json.Marshal(out)
		return textResult(string(b)), out, nil
	})

	type sendIn struct {
		Method  string            `json:"method,omitempty" jsonschema:"HTTP method (default GET)"`
		URL     string            `json:"url" jsonschema:"absolute http(s) URL"`
		Headers map[string]string `json:"headers,omitempty"`
		Body    string            `json:"body,omitempty"`
	}
	mcp.AddTool(ms, &mcp.Tool{
		Name:        "rest_send",
		Description: "Send an HTTP(S) request via the local REST client (http/https only). Returns status/headers/body; network errors and non-2xx are still returned as data (not tool failure).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in sendIn) (*mcp.CallToolResult, any, error) {
		if deps.REST == nil {
			return nil, nil, fmt.Errorf("rest client not configured")
		}
		// Cap wait so OpenCode MCP timeout is not hit on slow/down targets.
		cctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		out, err := deps.REST.Send(cctx, rest.SendRequest{
			Method:  in.Method,
			URL:     in.URL,
			Headers: in.Headers,
			Body:    in.Body,
		})
		if err != nil {
			// still object for wrapper
			fail := map[string]any{"ok": false, "error": err.Error(), "url": in.URL}
			b, _ := json.MarshalIndent(fail, "", "  ")
			return textResult(string(b)), fail, nil
		}
		// shrink huge bodies for MCP transport
		body := out.Body
		if len(body) > 8000 {
			body = body[:8000] + "\n…(truncated)"
			out.Body = body
			out.Truncated = true
		}
		payload := map[string]any{
			"ok":        out.Error == "" && out.Status > 0,
			"status":    out.Status,
			"timingMs":  out.TimingMs,
			"headers":   out.Headers,
			"body":      out.Body,
			"error":     out.Error,
			"truncated": out.Truncated,
			"url":       in.URL,
		}
		b, _ := json.MarshalIndent(payload, "", "  ")
		return textResult(string(b)), payload, nil
	})

	type listRulesIn struct {
		Group string `json:"group,omitempty" jsonschema:"需求组 id; 省略时只返回公共规则(各组自定义规则不在公共列表)"`
	}
	mcp.AddTool(ms, &mcp.Tool{
		Name:        "list_rules",
		Description: "List public MITM rewrite/block/map rules (demand-group custom rules excluded; pass group id to include that group's)",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listRulesIn) (*mcp.CallToolResult, any, error) {
		type rulesOut struct {
			Rules any `json:"rules"`
			Count int `json:"count"`
		}
		var list any = []any{}
		n := 0
		if deps.Rules != nil {
			rl := deps.Rules.List()
			if deps.Groups != nil {
				owned := groups.OwnedRuleIDs(deps.Groups.List())
				var mine map[string]bool
				if qg := strings.TrimSpace(in.Group); qg != "" {
					gg, ok := deps.Groups.Get(qg)
					if !ok {
						return nil, nil, fmt.Errorf("group %q not found", qg)
					}
					mine = map[string]bool{}
					for _, id := range gg.CustomRuleIDs {
						mine[id] = true
					}
					for _, id := range gg.RuleIDs {
						if strings.HasPrefix(id, "grp-") {
							mine[id] = true
						}
					}
				}
				scoped := make([]rules.Rule, 0, len(rl))
				for _, rr := range rl {
					if owned[rr.ID] {
						if mine != nil && mine[rr.ID] {
							scoped = append(scoped, rr)
						}
						continue
					}
					scoped = append(scoped, rr)
				}
				rl = scoped
			}
			list = rl
			n = len(rl)
		}
		out := rulesOut{Rules: list, Count: n}
		b, _ := json.MarshalIndent(out, "", "  ")
		return textResult(string(b)), out, nil
	})

	type ruleIn struct {
		ID      string `json:"id,omitempty"`
		Enabled bool   `json:"enabled"`
		Type    string `json:"type" jsonschema:"host_block|host_allow|header|body_replace|map_local|..."`
		Host    string `json:"host,omitempty" jsonschema:"match host (wildcards ok)"`
		Path    string `json:"path,omitempty" jsonschema:"match path regex"`
	}
	mcp.AddTool(ms, &mcp.Tool{
		Name:        "add_host_block_rule",
		Description: "Add a host_block rule (403 for matching hosts)",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in ruleIn) (*mcp.CallToolResult, any, error) {
		if deps.Rules == nil {
			return nil, nil, fmt.Errorf("rules not configured")
		}
		if in.Host == "" {
			return nil, nil, fmt.Errorf("host required")
		}
		id := in.ID
		if id == "" {
			id = fmt.Sprintf("mcp-%d", len(deps.Rules.List())+1)
		}
		list := deps.Rules.List()
		list = append(list, rules.Rule{
			ID:      id,
			Enabled: true,
			Type:    rules.TypeHostBlock,
			Match:   rules.Match{Host: in.Host, Path: in.Path},
		})
		if err := deps.Rules.Save(list); err != nil {
			return nil, nil, err
		}
		out := map[string]any{"ok": true, "id": id, "host": in.Host}
		b, _ := json.Marshal(out)
		return textResult(string(b)), out, nil
	})

	type fromFlowIn struct {
		ID   string `json:"id" jsonschema:"captured flow id"`
		Send bool   `json:"send,omitempty" jsonschema:"if true, execute the request immediately"`
	}
	mcp.AddTool(ms, &mcp.Tool{
		Name:        "rest_from_flow",
		Description: "Build a REST request from a captured flow; optionally send it",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in fromFlowIn) (*mcp.CallToolResult, any, error) {
		if deps.Store == nil || in.ID == "" {
			return nil, nil, fmt.Errorf("id required")
		}
		f, ok := deps.Store.Get(store.FlowID(in.ID))
		if !ok {
			return nil, nil, fmt.Errorf("flow not found")
		}
		req := rest.FromFlow(f)
		if !in.Send || deps.REST == nil {
			b, _ := json.MarshalIndent(req, "", "  ")
			return textResult(string(b)), req, nil
		}
		out, err := deps.REST.Send(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		payload := map[string]any{"request": req, "response": out}
		b, _ := json.MarshalIndent(payload, "", "  ")
		return textResult(string(b)), payload, nil
	})

	registerCaptureTools(ms, deps)
	registerMaintenanceTools(ms, deps)
	registerGroupTools(ms, deps)
	registerGitSyncTools(ms, deps)
	registerProtocolTools(ms, deps)
	_ = strings.Builder{} // keep import if needed
}

// registerMaintenanceTools exposes full rule CRUD + script maintenance so an
// AI client can operate the engine backend (v1.1.49.9). Rules follow the
// /api/rules object shape; scripts are the engine's .js hook files.
func registerMaintenanceTools(ms *mcp.Server, deps Deps) {
	// ---- rules -------------------------------------------------------
	type upsertIn struct {
		Rule map[string]any `json:"rule" jsonschema:"full rule object, same shape as POST/PUT /api/rules (id/type/match/header/body_replace/...)"`
	}
	mcp.AddTool(ms, &mcp.Tool{
		Name:        "upsert_rule",
		Description: "Create or replace a MITM rule by id (full rule object, same JSON as POST /api/rules). Subscription-owned ids (sub-*) are rejected.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in upsertIn) (*mcp.CallToolResult, any, error) {
		if deps.Rules == nil {
			return nil, nil, fmt.Errorf("rules not configured")
		}
		if in.Rule == nil {
			return nil, nil, fmt.Errorf("rule required")
		}
		raw, err := json.Marshal(in.Rule)
		if err != nil {
			return nil, nil, err
		}
		var rule rules.Rule
		if err := json.Unmarshal(raw, &rule); err != nil {
			return nil, nil, fmt.Errorf("invalid rule: %w", err)
		}
		if rule.Type == "" {
			return nil, nil, fmt.Errorf("rule.type required")
		}
		if strings.HasPrefix(rule.ID, rules.SubRulePrefix) {
			return nil, nil, fmt.Errorf("sub-* rules are managed by subscriptions; pick another id")
		}
		if rule.ID == "" {
			rule.ID = fmt.Sprintf("mcp-%d", time.Now().UnixMilli())
		}
		list := deps.Rules.List()
		replaced := false
		for i := range list {
			if list[i].ID == rule.ID {
				list[i] = rule
				replaced = true
				break
			}
		}
		if !replaced {
			list = append(list, rule)
		}
		if err := deps.Rules.Save(list); err != nil {
			return nil, nil, err
		}
		if deps.OnRulesChange != nil {
			deps.OnRulesChange()
		}
		out := map[string]any{"ok": true, "id": rule.ID, "type": string(rule.Type), "replaced": replaced}
		b, _ := json.MarshalIndent(out, "", "  ")
		return textResult(string(b)), out, nil
	})

	type ruleIDIn struct {
		ID string `json:"id" jsonschema:"rule id (sub-* rules are subscription-managed and rejected)"`
	}
	mcp.AddTool(ms, &mcp.Tool{
		Name:        "delete_rule",
		Description: "Delete a user rule by id",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in ruleIDIn) (*mcp.CallToolResult, any, error) {
		if deps.Rules == nil {
			return nil, nil, fmt.Errorf("rules not configured")
		}
		if in.ID == "" {
			return nil, nil, fmt.Errorf("id required")
		}
		if strings.HasPrefix(in.ID, rules.SubRulePrefix) {
			return nil, nil, fmt.Errorf("sub-* rules are managed by subscriptions")
		}
		list := deps.Rules.List()
		out := list[:0]
		found := false
		for _, r := range list {
			if r.ID == in.ID {
				found = true
				continue
			}
			out = append(out, r)
		}
		if !found {
			return nil, nil, fmt.Errorf("rule %q not found", in.ID)
		}
		if err := deps.Rules.Save(out); err != nil {
			return nil, nil, err
		}
		if deps.OnRulesChange != nil {
			deps.OnRulesChange()
		}
		outm := map[string]any{"ok": true, "id": in.ID}
		b, _ := json.Marshal(outm)
		return textResult(string(b)), outm, nil
	})

	type setEnabledIn struct {
		ID      string `json:"id" jsonschema:"rule id (sub-* rules are subscription-managed)"`
		Enabled bool   `json:"enabled" jsonschema:"true to enable, false to disable"`
	}
	mcp.AddTool(ms, &mcp.Tool{
		Name:        "set_rule_enabled",
		Description: "Enable or disable a rule by id",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in setEnabledIn) (*mcp.CallToolResult, any, error) {
		if deps.Rules == nil {
			return nil, nil, fmt.Errorf("rules not configured")
		}
		if in.ID == "" {
			return nil, nil, fmt.Errorf("id required")
		}
		if strings.HasPrefix(in.ID, rules.SubRulePrefix) {
			return nil, nil, fmt.Errorf("sub-* rules are managed by subscriptions")
		}
		list := deps.Rules.List()
		found := false
		for i := range list {
			if list[i].ID == in.ID {
				list[i].Enabled = in.Enabled
				found = true
				break
			}
		}
		if !found {
			return nil, nil, fmt.Errorf("rule %q not found", in.ID)
		}
		if err := deps.Rules.Save(list); err != nil {
			return nil, nil, err
		}
		if deps.OnRulesChange != nil {
			deps.OnRulesChange()
		}
		out := map[string]any{"ok": true, "id": in.ID, "enabled": in.Enabled}
		b, _ := json.Marshal(out)
		return textResult(string(b)), out, nil
	})

	// [rules-import v1.2.1.0] 粘贴导入: JSON/YAML 规则文本 → upsert。
	type importIn struct {
		Text   string `json:"text" jsonschema:"rule text: JSON or YAML; single rule, bare array, or {\"rules\":[...]}; keys follow the rules.json schema"`
		Format string `json:"format,omitempty" jsonschema:"auto (default: sniff by leading {/[) | json | yaml"`
	}
	mcp.AddTool(ms, &mcp.Tool{
		Name:        "import_rules",
		Description: "Create/replace rules from pasted JSON or YAML text (single rule, array, or {\"rules\":[...]}); missing enabled defaults true, missing id gets imp-<rand>",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in importIn) (*mcp.CallToolResult, any, error) {
		if deps.Rules == nil {
			return nil, nil, fmt.Errorf("rules not configured")
		}
		parsed, err := rules.ImportRuleText(in.Text, in.Format)
		if err != nil {
			return nil, nil, err
		}
		replaced, appended, err := deps.Rules.UpsertRules(parsed)
		if err != nil {
			return nil, nil, err
		}
		if deps.OnRulesChange != nil {
			deps.OnRulesChange()
		}
		ids := make([]string, 0, len(parsed))
		for _, r := range parsed {
			ids = append(ids, r.ID)
		}
		out := map[string]any{"ok": true, "imported": len(parsed), "replaced": replaced, "appended": appended, "ids": ids}
		b, _ := json.MarshalIndent(out, "", "  ")
		return textResult(string(b)), out, nil
	})

	if deps.Scripts != nil {
		type templatesOut struct {
			Templates []map[string]any `json:"templates"`
			Count     int              `json:"count"`
		}
		mcp.AddTool(ms, &mcp.Tool{
			Name:        "list_script_templates",
			Description: "List bundled script templates (id/name/description; apply with apply_script_template)",
		}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			out := templatesOut{}
			if deps.Scripts != nil {
				for _, t := range deps.Scripts.List() {
					out.Templates = append(out.Templates, map[string]any{
						"id": t.ID, "name": t.Name, "description": t.Description,
					})
				}
			}
			out.Count = len(out.Templates)
			b, _ := json.MarshalIndent(out, "", "  ")
			return textResult(string(b)), out, nil
		})

		type applyTplIn struct {
			ID   string `json:"id" jsonschema:"template id from list_script_templates"`
			Name string `json:"name,omitempty" jsonschema:"target .js file name (defaults to <id>.js)"`
		}
		mcp.AddTool(ms, &mcp.Tool{
			Name:        "apply_script_template",
			Description: "Materialize a bundled script template into the engine scripts dir (hot-reloads)",
		}, func(ctx context.Context, _ *mcp.CallToolRequest, in applyTplIn) (*mcp.CallToolResult, any, error) {
			if deps.Scripts == nil {
				return nil, nil, fmt.Errorf("scripts not configured")
			}
			name, err := deps.Scripts.Apply(in.ID, in.Name)
			if err != nil {
				return nil, nil, err
			}
			if deps.OnScriptChange != nil {
				deps.OnScriptChange()
			}
			out := map[string]any{"ok": true, "file": name}
			b, _ := json.MarshalIndent(out, "", "  ")
			return textResult(string(b)), out, nil
		})

		type scriptIn struct {
			Name    string `json:"name" jsonschema:"script file name (.js appended if missing)"`
			Content string `json:"content" jsonschema:"script source; define function onRequest(flow) and/or onResponse(flow) and mutate the flow object"`
			Group   string `json:"group,omitempty" jsonschema:"需求组 ID; 传入则写入该组私有脚本目录 .groups/<groupID>/，组私有脚本必须带此参数"`
		}
		mcp.AddTool(ms, &mcp.Tool{
			Name:        "add_script",
			Description: "Write a custom JS hook script. Pass group=<groupID> for group-private scripts (recommended); public scripts cannot override a group-private script name.",
		}, func(ctx context.Context, _ *mcp.CallToolRequest, in scriptIn) (*mcp.CallToolResult, any, error) {
			if deps.Scripts == nil {
				return nil, nil, fmt.Errorf("scripts not configured")
			}
			if strings.TrimSpace(in.Content) == "" {
				return nil, nil, fmt.Errorf("content required")
			}
			var (
				name string
				err  error
			)
			if gid := strings.TrimSpace(in.Group); gid != "" {
				name, err = deps.Scripts.AddGroup(gid, in.Name, in.Content)
			} else {
				if owner := deps.Scripts.PrivateOwner(in.Name); owner != "" {
					return nil, nil, fmt.Errorf("script %q belongs to group %q; pass group=%q to update it", in.Name, owner, owner)
				}
				if deps.Groups != nil {
					for _, grp := range deps.Groups.List() {
						for _, owned := range grp.CustomScripts {
							if strings.EqualFold(mcpScriptName(owned), mcpScriptName(in.Name)) {
								return nil, nil, fmt.Errorf("script %q belongs to group %q; pass group=%q to update it", in.Name, grp.ID, grp.ID)
							}
						}
					}
				}
				name, err = deps.Scripts.Add(in.Name, in.Content)
			}
			if err != nil {
				return nil, nil, err
			}
			if deps.OnScriptChange != nil {
				deps.OnScriptChange()
			}
			out := map[string]any{"ok": true, "file": name, "group": strings.TrimSpace(in.Group)}
			b, _ := json.MarshalIndent(out, "", "  ")
			return textResult(string(b)), out, nil
		})

		mcp.AddTool(ms, &mcp.Tool{
			Name:        "list_scripts",
			Description: "List installed engine scripts (.js files)",
		}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			if deps.Scripts == nil {
				return nil, nil, fmt.Errorf("scripts not configured")
			}
			scripts := deps.Scripts.ListInstalled()
			if scripts == nil {
				scripts = []string{}
			}
			out := map[string]any{"scripts": scripts}
			b, _ := json.MarshalIndent(out, "", "  ")
			return textResult(string(b)), out, nil
		})

		type nameIn struct {
			Name  string `json:"name" jsonschema:"script file name"`
			Group string `json:"group,omitempty" jsonschema:"需求组 ID; 组私有脚本删除时必须带归属组 ID"`
		}
		mcp.AddTool(ms, &mcp.Tool{
			Name:        "get_script",
			Description: "Read the source of an installed script",
		}, func(ctx context.Context, _ *mcp.CallToolRequest, in nameIn) (*mcp.CallToolResult, any, error) {
			if deps.Scripts == nil || in.Name == "" {
				return nil, nil, fmt.Errorf("name required")
			}
			src, err := deps.Scripts.ReadAny(in.Name)
			if err != nil {
				return nil, nil, err
			}
			out := map[string]any{"name": in.Name, "content": src}
			b, _ := json.MarshalIndent(out, "", "  ")
			return textResult(string(b)), out, nil
		})

		mcp.AddTool(ms, &mcp.Tool{
			Name:        "remove_script",
			Description: "Delete an installed script file",
		}, func(ctx context.Context, _ *mcp.CallToolRequest, in nameIn) (*mcp.CallToolResult, any, error) {
			if deps.Scripts == nil {
				return nil, nil, fmt.Errorf("scripts not configured")
			}
			if owner := deps.Scripts.PrivateOwner(in.Name); owner != "" {
				if strings.TrimSpace(in.Group) != owner {
					return nil, nil, fmt.Errorf("script %q is private to group %q; pass group=%q", in.Name, owner, owner)
				}
			}
			if err := deps.Scripts.RemoveAny(in.Name); err != nil {
				return nil, nil, err
			}
			if deps.OnScriptChange != nil {
				deps.OnScriptChange()
			}
			out := map[string]any{"ok": true, "removed": in.Name}
			b, _ := json.Marshal(out)
			return textResult(string(b)), out, nil
		})
	}
}

func textResult(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: s},
		},
	}
}

func mcpScriptName(name string) string {
	name = strings.TrimSpace(name)
	if !strings.HasSuffix(strings.ToLower(name), ".js") {
		name += ".js"
	}
	return strings.ToLower(name)
}
