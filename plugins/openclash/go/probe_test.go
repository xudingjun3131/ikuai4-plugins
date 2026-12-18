package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// 用伪造的 mihomo 控制面验证拨测: 节点过滤、URL 透传、并发上限、结果排序。
func TestProbeEndToEnd(t *testing.T) {
	var inFlight int32
	var maxInFlight int32
	var gotURLs []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/proxies" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"proxies":{
				"node-fast":{"type":"Vmess"},
				"node-slow":{"type":"Trojan"},
				"node-bad":{"type":"Hysteria2"},
				"节点选择":{"type":"Selector"},
				"DIRECT":{"type":"Direct"},
				"REJECT":{"type":"Reject"}
			}}`))
			return
		case strings.HasPrefix(r.URL.Path, "/proxies/") && strings.HasSuffix(r.URL.Path, "/delay"):
			gotURLs = append(gotURLs, r.URL.Query().Get("url"))
			cur := atomic.AddInt32(&inFlight, 1)
			for {
				old := atomic.LoadInt32(&maxInFlight)
				if cur <= old || atomic.CompareAndSwapInt32(&maxInFlight, old, cur) {
					break
				}
			}
			defer atomic.AddInt32(&inFlight, -1)
			time.Sleep(30 * time.Millisecond)
			name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/proxies/"), "/delay")
			switch name {
			case "node-fast":
				_, _ = w.Write([]byte(`{"delay":88}`))
			case "node-slow":
				_, _ = w.Write([]byte(`{"delay":640}`))
			default:
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"message":"timeout"}`))
			}
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	a := &App{Core: &Core{CtrlAddr: strings.TrimPrefix(srv.URL, "http://")}}
	body := strings.NewReader(`{"url":"https://example.com/health","timeout":2000,"concurrency":2}`)
	req := httptest.NewRequest(http.MethodPost, "/api/probe", body)
	rec := httptest.NewRecorder()
	a.hProbe(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("hProbe status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Total   int `json:"total"`
		Success int `json:"success"`
		Failed  int `json:"failed"`
		Results []struct {
			Name  string `json:"name"`
			Delay int    `json:"delay"`
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是 JSON: %v", err)
	}
	if out.Total != 3 || out.Success != 2 || out.Failed != 1 {
		t.Fatalf("汇总错误: total=%d success=%d failed=%d", out.Total, out.Success, out.Failed)
	}
	if len(out.Results) != 3 {
		t.Fatalf("结果条数错误: %d", len(out.Results))
	}
	if out.Results[0].Name != "node-fast" || out.Results[0].Delay != 88 || !out.Results[0].OK {
		t.Fatalf("排序错误(第一应为 node-fast): %+v", out.Results[0])
	}
	if out.Results[1].Name != "node-slow" || out.Results[1].Delay != 640 {
		t.Fatalf("排序错误(第二应为 node-slow): %+v", out.Results[1])
	}
	if out.Results[2].OK || out.Results[2].Name != "node-bad" || out.Results[2].Error == "" {
		t.Fatalf("失败节点应排最后且带原因: %+v", out.Results[2])
	}
	for _, u := range gotURLs {
		if u != "https://example.com/health" {
			t.Fatalf("自定义拨测地址未透传给内核: %q", u)
		}
	}
	if got := atomic.LoadInt32(&maxInFlight); got > 2 {
		t.Fatalf("并发超过上限: %d", got)
	}
}

func TestProbeNormalize(t *testing.T) {
	in := probeReq{}
	probeNormalize(&in)
	if in.URL == "" || in.TimeoutMs != 5000 || in.Concurrency != 6 {
		t.Fatalf("默认值错误: %+v", in)
	}
	in2 := probeReq{TimeoutMs: 1, Concurrency: 99}
	probeNormalize(&in2)
	if in2.TimeoutMs != 500 || in2.Concurrency != 16 {
		t.Fatalf("边界收敛错误: %+v", in2)
	}
}
