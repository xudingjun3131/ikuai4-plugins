package mcp

import (
	"context"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 协议平台 MCP 工具：把全功能解密改写能力暴露给 AI 客户端与自动化流程。
func registerProtocolTools(ms *mcp.Server, deps Deps) {
	pm := deps.Protocol

	resp := func(v any) (*mcp.CallToolResult, any, error) {
		b, _ := json.MarshalIndent(v, "", "  ")
		return textResult(string(b)), v, nil
	}
	unavailable := func() (*mcp.CallToolResult, any, error) {
		return resp(map[string]any{"ok": false, "error": "protocol manager not configured"})
	}

	mcp.AddTool(ms, &mcp.Tool{
		Name:        "protocol_overview",
		Description: "Get protocol decryption platform overview: handlers, quotas, keys, streams, dataplane, QUIC, extensions, capabilities",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		if pm == nil { return unavailable() }
		return resp(map[string]any{
			"ok": true, "handlers": pm.Reg.Stats(), "streams": pm.Streams.Stats(),
			"keys": pm.Keys.List(), "quicHandlers": pm.QUIC.Stats(),
			"dataplane": pm.DataPlane.Stats(), "extensions": pm.Extensions.List(),
			"capabilities": []string{"rsa512", "aes", "sm4", "3des", "rc4", "xor", "hmac", "dsl", "tcp", "udp", "quic-plugin", "keys-backup"},
		})
	})

	type handlerIn struct {
		Name        string `json:"name"`
		Enabled     *bool  `json:"enabled,omitempty"`
		MaxRPS      *int   `json:"maxRps,omitempty"`
		MaxInFlight *int   `json:"maxInFlight,omitempty"`
		ResetStats  bool   `json:"resetStats,omitempty"`
	}
	mcp.AddTool(ms, &mcp.Tool{
		Name:        "protocol_handler",
		Description: "Enable/disable a native protocol handler, set rate limits, or reset its stats",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in handlerIn) (*mcp.CallToolResult, any, error) {
		if pm == nil { return unavailable() }
		out := map[string]any{"ok": false, "name": in.Name}
		if in.Enabled != nil { out["enabled"] = pm.Reg.SetEnabled(in.Name, *in.Enabled) }
		if in.MaxRPS != nil || in.MaxInFlight != nil {
			rps, inflight := 0, 0
			if in.MaxRPS != nil { rps = *in.MaxRPS }
			if in.MaxInFlight != nil { inflight = *in.MaxInFlight }
			out["limits"] = pm.Reg.SetLimits(in.Name, rps, inflight)
		}
		if in.ResetStats { pm.Reg.ResetStats(in.Name); out["reset"] = true }
		out["ok"] = true
		return resp(out)
	})

	type keyIn struct {
		Scope   string `json:"scope,omitempty"`
		Name    string `json:"name"`
		Value   string `json:"value,omitempty"`
		TTLSec  int    `json:"ttlSec,omitempty"`
		Delete  bool   `json:"delete,omitempty"`
		ExportWith string `json:"exportWith,omitempty"`
		ImportWith string `json:"importWith,omitempty"`
		Backup  string `json:"backup,omitempty"`
	}
	mcp.AddTool(ms, &mcp.Tool{
		Name:        "protocol_key",
		Description: "Manage session keys (put/get/delete/encrypted backup export/import) in the protocol KeyStore",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in keyIn) (*mcp.CallToolResult, any, error) {
		if pm == nil { return unavailable() }
		if in.ExportWith != "" {
			blob, err := pm.Keys.ExportEncrypted(in.ExportWith)
			if err != nil { return resp(map[string]any{"ok": false, "error": err.Error()}) }
			return resp(map[string]any{"ok": true, "backup": blob})
		}
		if in.ImportWith != "" {
			err := pm.Keys.ImportEncrypted(in.ImportWith, in.Backup)
			if err != nil { return resp(map[string]any{"ok": false, "error": err.Error()}) }
			return resp(map[string]any{"ok": true})
		}
		if in.Delete {
			pm.Keys.Delete(in.Scope, in.Name)
			return resp(map[string]any{"ok": true, "deleted": in.Name})
		}
		if in.Value != "" {
			e := pm.Keys.Set(in.Scope, in.Name, in.Value, 0)
			return resp(map[string]any{"ok": true, "entry": e})
		}
		return resp(map[string]any{"ok": true, "keys": pm.Keys.List()})
	})

	type specIn struct {
		Spec map[string]any `json:"spec" jsonschema:"protocol spec JSON: name/match/decode/mutate/encode/resign/signer/scriptHook/extractKey"`
	}
	mcp.AddTool(ms, &mcp.Tool{
		Name:        "protocol_spec",
		Description: "Create or update a configuration-driven protocol spec (decode/mutate/re-encode/resign/hook)",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in specIn) (*mcp.CallToolResult, any, error) {
		if pm == nil { return unavailable() }
		raw, err := json.Marshal(in.Spec)
		if err != nil { return resp(map[string]any{"ok": false, "error": err.Error()}) }
		req, err := http.NewRequestWithContext(ctx, "POST", "http://local/api/protocol/specs", bytes.NewReader(raw))
		if err != nil { return resp(map[string]any{"ok": false, "error": err.Error()}) }
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		pm.HandleSpecs(w, req)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return resp(out)
	})

	type dataPlaneIn struct {
		Enabled   *bool  `json:"enabled,omitempty"`
		TCPListen string `json:"tcpListen,omitempty"`
		UDPListen string `json:"udpListen,omitempty"`
		QUIC      map[string]any `json:"quic,omitempty"`
	}
	mcp.AddTool(ms, &mcp.Tool{
		Name:        "protocol_dataplane",
		Description: "Configure TCP/UDP transparent dataplane and QUIC policy (disabled by default)",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in dataPlaneIn) (*mcp.CallToolResult, any, error) {
		if pm == nil || pm.DataPlane == nil { return unavailable() }
		cfg := pm.DataPlane.Config()
		if in.Enabled != nil { cfg.Enabled = *in.Enabled }
		if in.TCPListen != "" { cfg.TCPListen = in.TCPListen }
		if in.UDPListen != "" { cfg.UDPListen = in.UDPListen }
		if in.QUIC != nil {
			raw, _ := json.Marshal(in.QUIC)
			_ = json.Unmarshal(raw, &cfg.QUIC)
		}
		if err := pm.DataPlane.SetConfig(cfg); err != nil {
			return resp(map[string]any{"ok": false, "error": err.Error()})
		}
		return resp(map[string]any{"ok": true, "config": pm.DataPlane.Config(), "stats": pm.DataPlane.Stats()})
	})

	mcp.AddTool(ms, &mcp.Tool{
		Name:        "protocol_crypto",
		Description: "Run pure-computation crypto diagnostics (hash/hmac/encrypt/decrypt/rsa)",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in map[string]any) (*mcp.CallToolResult, any, error) {
		if pm == nil { return unavailable() }
		raw, _ := json.Marshal(in)
		req, _ := http.NewRequestWithContext(ctx, "POST", "http://local/api/protocol/crypto", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		pm.HandleCrypto(w, req)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return resp(out)
	})
}
