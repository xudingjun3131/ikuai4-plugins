package mcp

import (
	"context"
	"encoding/json"
	"fmt"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/GitterBois/runhooks/internal/capture"
	"github.com/GitterBois/runhooks/internal/subscription"
)

func captureResult(v any) (*sdk.CallToolResult, any, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return textResult(string(b)), v, nil
}

func registerCaptureTools(ms *sdk.Server, deps Deps) {
	sdk.AddTool(ms, &sdk.Tool{
		Name:        "get_capture_policy",
		Description: "Get NetLoom conditional capture config and known LAN devices. Dimensions are ANDed; values within one dimension are ORed; empty dimensions match any.",
	}, func(_ context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
		if deps.Capture == nil {
			return nil, nil, fmt.Errorf("capture policy not configured")
		}
		return captureResult(map[string]any{
			"config": deps.Capture.Get(), "known_devices": deps.Capture.KnownDevices(),
			"filtering": "record-only; forwarding is not blocked",
		})
	})

	type setPolicyIn struct {
		Enabled         *bool            `json:"enabled,omitempty" jsonschema:"enable conditional capture; false still records attribution without filtering"`
		Devices         []capture.Device `json:"devices,omitempty" jsonschema:"device selectors ip/mac/name; [] clears device filter"`
		RuleIDs         []string         `json:"rule_ids,omitempty" jsonschema:"rule IDs to include; [] clears rule filter"`
		SubscriptionIDs []string         `json:"subscription_ids,omitempty" jsonschema:"subscription IDs to include; [] clears subscription filter"`
	}
	sdk.AddTool(ms, &sdk.Tool{
		Name:        "set_capture_policy",
		Description: "Persist NetLoom conditional capture. Omitted fields are preserved; explicit [] clears that dimension. Device AND rule AND subscription across dimensions.",
	}, func(_ context.Context, _ *sdk.CallToolRequest, in setPolicyIn) (*sdk.CallToolResult, any, error) {
		if deps.Capture == nil {
			return nil, nil, fmt.Errorf("capture policy not configured")
		}
		cfg := deps.Capture.Get()
		if in.Enabled != nil {
			cfg.Enabled = *in.Enabled
		}
		if in.Devices != nil {
			cfg.Devices = in.Devices
		}
		if in.RuleIDs != nil {
			cfg.RuleIDs = in.RuleIDs
		}
		if in.SubscriptionIDs != nil {
			cfg.SubscriptionIDs = in.SubscriptionIDs
		}
		out, err := deps.Capture.Set(cfg)
		if err != nil {
			return nil, nil, err
		}
		return captureResult(map[string]any{"ok": true, "config": out})
	})

	sdk.AddTool(ms, &sdk.Tool{
		Name: "list_devices", Description: "List known NetLoom LAN device identities available for conditional capture",
	}, func(_ context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
		if deps.Capture == nil {
			return nil, nil, fmt.Errorf("capture policy not configured")
		}
		list := deps.Capture.KnownDevices()
		return captureResult(map[string]any{"devices": list, "count": len(list)})
	})

	sdk.AddTool(ms, &sdk.Tool{
		Name: "list_subscriptions", Description: "List NetLoom subscriptions with status, rules/scripts counts and last error",
	}, func(_ context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
		if deps.Subs == nil {
			return nil, nil, fmt.Errorf("subscriptions not configured")
		}
		list := deps.Subs.List()
		if list == nil {
			list = []subscription.Sub{}
		}
		patch, rulesN, scriptsN := deps.Subs.Effective()
		return captureResult(map[string]any{"subs": list, "count": len(list), "effective": map[string]any{
			"domains": patch.Domains, "dst_ips": patch.DstIPs, "countries": patch.Countries,
			"paths": patch.Paths, "user_agents": patch.UserAgents, "rules": rulesN, "scripts": scriptsN,
		}})
	})

	type addSubIn struct {
		URL         string              `json:"url" jsonschema:"http(s) subscription URL"`
		Name        string              `json:"name,omitempty"`
		Format      subscription.Format `json:"format,omitempty" jsonschema:"auto|quanx|surge|list|stoverride|index"`
		IntervalMin int                 `json:"interval_min,omitempty" jsonschema:"automatic update interval minutes; 0=manual"`
	}
	sdk.AddTool(ms, &sdk.Tool{
		Name: "add_subscription", Description: "Add a NetLoom subscription and immediately fetch/apply it (may take up to 120s)",
	}, func(_ context.Context, _ *sdk.CallToolRequest, in addSubIn) (*sdk.CallToolResult, any, error) {
		if deps.Subs == nil {
			return nil, nil, fmt.Errorf("subscriptions not configured")
		}
		sub, err := deps.Subs.Add(in.URL, in.Name, in.Format, in.IntervalMin)
		if err != nil {
			return nil, nil, err
		}
		return captureResult(map[string]any{"ok": true, "subscription": sub})
	})

	type setSubIn struct {
		ID          string  `json:"id" jsonschema:"subscription ID"`
		Enabled     *bool   `json:"enabled,omitempty"`
		Name        *string `json:"name,omitempty"`
		IntervalMin *int    `json:"interval_min,omitempty"`
	}
	sdk.AddTool(ms, &sdk.Tool{
		Name: "set_subscription", Description: "Update NetLoom subscription enabled state, name or interval; omitted fields are preserved",
	}, func(_ context.Context, _ *sdk.CallToolRequest, in setSubIn) (*sdk.CallToolResult, any, error) {
		if deps.Subs == nil {
			return nil, nil, fmt.Errorf("subscriptions not configured")
		}
		if in.Enabled != nil {
			if err := deps.Subs.SetEnabled(in.ID, *in.Enabled); err != nil {
				return nil, nil, err
			}
		}
		if in.Name != nil || in.IntervalMin != nil {
			name, interval := "", -1
			if in.Name != nil {
				name = *in.Name
			}
			if in.IntervalMin != nil {
				interval = *in.IntervalMin
			}
			if err := deps.Subs.SetMeta(in.ID, name, interval); err != nil {
				return nil, nil, err
			}
		}
		sub, ok := deps.Subs.Get(in.ID)
		if !ok {
			return nil, nil, fmt.Errorf("subscription %q not found", in.ID)
		}
		return captureResult(map[string]any{"ok": true, "subscription": sub})
	})

	type subIDIn struct {
		ID string `json:"id" jsonschema:"subscription ID"`
	}
	sdk.AddTool(ms, &sdk.Tool{
		Name: "update_subscription", Description: "Immediately fetch and reapply one NetLoom subscription",
	}, func(_ context.Context, _ *sdk.CallToolRequest, in subIDIn) (*sdk.CallToolResult, any, error) {
		if deps.Subs == nil {
			return nil, nil, fmt.Errorf("subscriptions not configured")
		}
		if err := deps.Subs.Update(in.ID); err != nil {
			return nil, nil, err
		}
		sub, _ := deps.Subs.Get(in.ID)
		return captureResult(map[string]any{"ok": true, "subscription": sub})
	})

	sdk.AddTool(ms, &sdk.Tool{
		Name: "remove_subscription", Description: "Remove a NetLoom subscription and its generated rules/scope/scripts",
	}, func(_ context.Context, _ *sdk.CallToolRequest, in subIDIn) (*sdk.CallToolResult, any, error) {
		if deps.Subs == nil {
			return nil, nil, fmt.Errorf("subscriptions not configured")
		}
		if err := deps.Subs.Remove(in.ID); err != nil {
			return nil, nil, err
		}
		return captureResult(map[string]any{"ok": true, "removed": in.ID})
	})
}
