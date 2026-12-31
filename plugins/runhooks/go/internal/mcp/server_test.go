package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/GitterBois/runhooks/internal/capture"
	"github.com/GitterBois/runhooks/internal/mcp"
	"github.com/GitterBois/runhooks/internal/store"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestLegacyToolsList(t *testing.T) {
	sink := store.New(10)
	s := mcp.New(mcp.Deps{Store: sink})
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/mcp/tools", nil)
	s.LegacyHandler().ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("status %d %s", rr.Code, rr.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	tools, _ := body["tools"].([]any)
	if len(tools) < 3 {
		t.Fatalf("tools=%v", body)
	}
	raw, _ := json.Marshal(tools)
	for _, name := range []string{"get_capture_policy", "set_capture_policy", "list_devices", "list_subscriptions", "add_subscription", "update_subscription"} {
		if !strings.Contains(string(raw), name) {
			t.Fatalf("missing MCP tool %s in %v", name, body)
		}
	}
}

func TestLegacyListFlows(t *testing.T) {
	sink := store.New(10)
	sink.Add(store.Flow{
		State:     store.StateDone,
		StartedAt: time.Now(),
		Request:   store.Message{Method: "GET", URL: "http://example.com/"},
		Response:  store.Message{Status: 200},
	})
	s := mcp.New(mcp.Deps{Store: sink})
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/mcp/call", strings.NewReader(`{"name":"list_flows","arguments":{}}`))
	s.LegacyHandler().ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
}

func TestHTTPHandlerNotNil(t *testing.T) {
	s := mcp.New(mcp.Deps{Store: store.New(5)})
	if s.HTTPHandler() == nil {
		t.Fatal("nil http handler")
	}
	// Streamable endpoint should accept something (may 400 without session — not nil crash)
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	s.HTTPHandler().ServeHTTP(rr, req)
	_ = context.Background()
	if rr.Code == 0 {
		t.Fatal("no response")
	}
}

func TestStreamableMCPConditionalCaptureTools(t *testing.T) {
	policy, err := capture.NewPolicy(t.TempDir(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	s := mcp.New(mcp.Deps{Store: store.New(5), Capture: policy, Version: "test"})
	httpServer := httptest.NewServer(s.HTTPHandler())
	defer httpServer.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := sdk.NewClient(&sdk.Implementation{Name: "integration-test", Version: "1"}, nil)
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
	for _, name := range []string{"list_flows", "get_capture_policy", "set_capture_policy", "list_devices", "list_subscriptions"} {
		if !names[name] {
			t.Fatalf("tools/list missing %s: %v", name, names)
		}
	}
	result, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "set_capture_policy", Arguments: map[string]any{
		"enabled": true, "devices": []map[string]string{{"ip": "192.168.9.100", "name": "phone"}},
		"rule_ids": []string{"r1"}, "subscription_ids": []string{"s1"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("set_capture_policy failed: %+v", result)
	}
	got := policy.Get()
	if !got.Enabled || len(got.Devices) != 1 || got.Devices[0].Name != "phone" || got.RuleIDs[0] != "r1" || got.SubscriptionIDs[0] != "s1" {
		t.Fatalf("policy not applied through MCP: %+v", got)
	}
	result, err = session.CallTool(ctx, &sdk.CallToolParams{Name: "get_capture_policy", Arguments: map[string]any{}})
	if err != nil || result.IsError {
		t.Fatalf("get_capture_policy err=%v result=%+v", err, result)
	}
}
