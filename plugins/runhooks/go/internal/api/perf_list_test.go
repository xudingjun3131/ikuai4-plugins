package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/GitterBois/runhooks/internal/store"
)

// [perf-defect P1-1] /api/flows 与 SSE 增量流把每条 flow 的 req/resp body
// base64 + bodyDisplay(解压/编码转换) 全量吐出。5000 条 × 2MiB 可达 GB 级
// 响应, 且每个订阅者独立 marshal —— 列表刷新即可打满 CPU/内存。
// 修复后: 列表/增量事件用精简 DTO(不含 body/bodyDisplay/wsFrames),
// 详情端点 /api/flows/<id> 仍返回完整 DTO。

func bigFlow(id string) store.Flow {
	b := []byte(strings.Repeat("Z", 256<<10))
	return store.Flow{
		ID: store.FlowID(id), State: store.StateDone, StartedAt: time.Now(),
		Request:  store.Message{Method: "GET", URL: "https://p1.example/a", Body: b, Size: int64(len(b))},
		Response: store.Message{Status: 200, Body: b, Size: int64(len(b))},
		WSFrames: []store.WSFrame{{Dir: "c2s", Payload: b, Len: int64(len(b))}},
	}
}

func Test_listFlows_does_not_emit_body(t *testing.T) {
	s := store.New(10)
	_, _ = s.Add(bigFlow("1"))
	w := httptest.NewRecorder()
	listFlowsHandler(s)(w, httptest.NewRequest(http.MethodGet, "/api/flows", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "Wlp") { // 'Z' 重复的 base64 前缀
		t.Fatal("列表响应仍含 base64 body")
	}
	if strings.Contains(w.Body.String(), "bodyDisplay") {
		t.Fatal("列表响应仍含 bodyDisplay")
	}
	var got flowsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(got.Flows) != 1 || got.Flows[0].ID != "1" {
		t.Fatalf("flows=%+v", got.Flows)
	}
	// 元数据必须保留: 大小/截断标记/域名/headers 都可用于列表与筛选
	if got.Flows[0].Response.Size == 0 || got.Flows[0].Request.URL == "" {
		t.Fatalf("精简 DTO 丢了元数据: %+v", got.Flows[0])
	}
}

func Test_getFlow_still_returns_full_body(t *testing.T) {
	s := store.New(10)
	_, _ = s.Add(bigFlow("1"))
	w := httptest.NewRecorder()
	getFlowHandler(s)(w, httptest.NewRequest(http.MethodGet, "/api/flows/1", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "Wlp") {
		t.Fatal("详情端点必须保留完整 body(前端按需拉取)")
	}
}

func Test_ssePayload_omits_body(t *testing.T) {
	f := bigFlow("1")
	b, err := ssePayload(store.Event{Type: store.EventFlowAdded, Flow: &f})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "Wlp") || strings.Contains(string(b), "bodyDisplay") {
		t.Fatalf("SSE 事件仍含 body: %s", string(b)[:200])
	}
	var got flowDTO
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.ID != "1" || got.Response.Size == 0 {
		t.Fatalf("SSE 精简 DTO 丢元数据: %+v", got)
	}
}

func Test_listFlows_pagination(t *testing.T) {
	s := store.New(20)
	for i := 0; i < 5; i++ {
		_, _ = s.Add(bigFlow(string(rune('a' + i))))
	}
	w := httptest.NewRecorder()
	listFlowsHandler(s)(w, httptest.NewRequest(http.MethodGet, "/api/flows?limit=2&offset=1", nil))
	var got flowsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Flows) != 2 {
		t.Fatalf("limit=2 返回 %d 条", len(got.Flows))
	}
	if got.Total != 5 {
		t.Fatalf("total=%d want 5", got.Total)
	}
	if got.Flows[0].ID != "b" {
		t.Fatalf("offset=1 首条=%q want b", got.Flows[0].ID)
	}
}
