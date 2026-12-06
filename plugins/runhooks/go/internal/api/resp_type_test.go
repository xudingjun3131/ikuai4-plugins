package api

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GitterBois/runhooks/internal/store"
)

func Test_ParseFlowFilter_RespType(t *testing.T) {
	r := httptest.NewRequest("GET", "/api/flows?resp_type=JSON&host=x", nil)
	f, err := parseFlowFilter(r)
	if err != nil {
		t.Fatalf("大写 JSON 应被归一化接受: %v", err)
	}
	if f.RespType != store.RespTypeJSON {
		t.Fatalf("RespType = %q, want json", f.RespType)
	}
	if f.Host != "x" {
		t.Fatalf("其它字段被破坏: %+v", f)
	}
	r2 := httptest.NewRequest("GET", "/api/flows?resp_type=bogus", nil)
	if _, err := parseFlowFilter(r2); err == nil || !strings.Contains(err.Error(), "invalid resp_type") {
		t.Fatalf("非法 resp_type 应 400: err=%v", err)
	}
	r3 := httptest.NewRequest("GET", "/api/flows", nil)
	f3, err := parseFlowFilter(r3)
	if err != nil || f3.RespType != "" {
		t.Fatalf("无参时不应带 RespType: %+v err=%v", f3, err)
	}
}
