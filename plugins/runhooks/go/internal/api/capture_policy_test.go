package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/GitterBois/runhooks/internal/capture"
	"github.com/GitterBois/runhooks/internal/store"
)

func TestCapturePolicyAPIAndAttributionFilters(t *testing.T) {
	p, err := capture.NewPolicy(t.TempDir(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	sink := store.New(10)
	mux := NewMux(Deps{Capture: p, Store: sink, Version: "test"})

	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/capture/policy", nil))
	if rr.Code != 200 {
		t.Fatalf("GET policy=%d %s", rr.Code, rr.Body.String())
	}
	body := []byte(`{"enabled":true,"devices":[{"ip":"192.168.9.100","name":"phone"}],"rule_ids":["r1"],"subscription_ids":["s1"]}`)
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodPut, "/api/capture/policy", bytes.NewReader(body)))
	if rr.Code != 200 {
		t.Fatalf("PUT policy=%d %s", rr.Code, rr.Body.String())
	}
	if got := p.Get(); !got.Enabled || len(got.Devices) != 1 || got.RuleIDs[0] != "r1" {
		t.Fatalf("cfg=%+v", got)
	}
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodPut, "/api/capture/policy", bytes.NewReader([]byte(`{"devices":[{"ip":"bad"}]}`))))
	if rr.Code != 400 {
		t.Fatalf("invalid policy=%d", rr.Code)
	}

	id, ok := sink.Add(store.Flow{ClientAddr: "192.168.9.100:1234",
		Attribution: store.FlowAttribution{Device: store.DeviceAttribution{IP: "192.168.9.100", Name: "phone"}, RuleIDs: []string{"r1"}, SubscriptionIDs: []string{"s1"}},
		Request:     store.Message{Method: "GET", URL: "http://example.com/"}})
	if !ok {
		t.Fatal("add")
	}
	sink.Add(store.Flow{ClientAddr: "192.168.9.101:1234", Request: store.Message{Method: "GET", URL: "http://other/"}})
	req := httptest.NewRequest(http.MethodGet, "/api/flows?device=phone&rule_id=r1&subscription_id=s1", nil)
	filter, err := parseFlowFilter(req)
	if err != nil {
		t.Fatal(err)
	}
	list := sink.ListMeta(filter)
	if len(list) != 1 || list[0].ID != id {
		t.Fatalf("filtered=%+v", list)
	}
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("flows=%d", rr.Code)
	}
	var decoded map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
}
