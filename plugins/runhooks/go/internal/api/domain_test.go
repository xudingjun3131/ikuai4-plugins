package api

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/GitterBois/runhooks/internal/store"
)

func Test_FlowDTO_Domain(t *testing.T) {
	f := store.Flow{
		ID:         "d1",
		State:      store.StateDone,
		ClientAddr: "192.168.9.20:50001",
		Request: store.Message{
			Method: "GET",
			URL:    "https://1.2.3.4:443/api/v1",
		},
		Response: store.Message{Status: 200},
		Domain:   "api.example.com",
	}
	dto := flowToDTO(f)
	if dto.Domain != "api.example.com" {
		t.Fatalf("Domain = %q", dto.Domain)
	}
	b, err := json.Marshal(dto)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["domain"] != "api.example.com" {
		t.Fatalf("JSON 缺 domain: %v", m)
	}
	// 无域名时字段应省略, 不破坏既有契约
	dto2 := flowToDTO(store.Flow{ID: "d2", Request: store.Message{URL: "http://1.2.3.4/"}})
	b2, _ := json.Marshal(dto2)
	if string(b2) == "" || m2HasDomain(b2) {
		t.Fatalf("空 Domain 不应出现在 JSON: %s", b2)
	}
}

func m2HasDomain(b []byte) bool {
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	_, ok := m["domain"]
	return ok
}

func Test_ListFlows_DomainInResponse(t *testing.T) {
	s := store.New(10)
	_, _ = s.Add(store.Flow{
		ID: "x1", State: store.StateDone,
		Request: store.Message{Method: "GET", URL: "https://93.184.215.14:443/"},
		Domain:  "example.org",
	})
	r := httptest.NewRecorder()
	listFlowsHandler(s)(r, httptest.NewRequest("GET", "/api/flows", nil))
	var resp struct {
		Flows []struct {
			Domain string `json:"domain"`
		} `json:"flows"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v body=%s", err, r.Body.String())
	}
	if len(resp.Flows) != 1 || resp.Flows[0].Domain != "example.org" {
		t.Fatalf("flows = %+v", resp.Flows)
	}
}

func Test_ListFlows_HostFilterMatchesDomain(t *testing.T) {
	s := store.New(10)
	_, _ = s.Add(store.Flow{
		ID: "y1", State: store.StateDone,
		Request: store.Message{Method: "GET", URL: "https://93.184.215.14:443/"},
		Domain:  "example.org",
	})
	r := httptest.NewRecorder()
	listFlowsHandler(s)(r, httptest.NewRequest("GET", "/api/flows?host=example.org", nil))
	var resp struct {
		Flows []struct {
			ID string `json:"id"`
		} `json:"flows"`
	}
	_ = json.Unmarshal(r.Body.Bytes(), &resp)
	if len(resp.Flows) != 1 {
		t.Fatalf("按域名过滤应命中 1 条: %s", r.Body.String())
	}
}
