package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

	oldGeo := probeGeoBase
	probeGeoBase = "http://127.0.0.1:0" // 单测不外呼真实 GeoIP
	defer func() { probeGeoBase = oldGeo }()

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

// v1.0.34.7: 目标域名 DNS 解析(系统+内核) + 节点对端位置(server IP + GeoIP)。
func TestProbeResolveTargetCoreDNS(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/dns/query" {
			if r.URL.Query().Get("name") != "unit.test" || r.URL.Query().Get("type") != "A" {
				t.Fatalf("dns/query 参数错误: %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"Answer":[{"name":"unit.test","type":1,"TTL":60,"data":"203.0.113.50"}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	a := &App{Core: &Core{CtrlAddr: strings.TrimPrefix(srv.URL, "http://")}}
	out := a.probeResolveTarget("unit.test") // 系统 DNS 对测试域失败, 内核 DNS 走伪造控制面
	if len(out.CoreIPs) != 1 || out.CoreIPs[0] != "203.0.113.50" {
		t.Fatalf("内核 DNS 解析错误: %+v", out)
	}
	if out.CoreError != "" {
		t.Fatalf("不应有 core_error: %+v", out)
	}
}

func TestProbeWithGeoAndNodeLocation(t *testing.T) {
	// 伪造 GeoIP 服务
	geoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/batch" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`[
			{"status":"success","country":"美国","regionName":"加州","city":"洛杉矶","org":"TestOrg","query":"203.0.113.10"},
			{"status":"success","country":"日本","regionName":"东京","city":"东京","org":"TestISP","query":"203.0.113.1"}
		]`))
	}))
	defer geoSrv.Close()
	oldGeo := probeGeoBase
	probeGeoBase = geoSrv.URL
	defer func() { probeGeoBase = oldGeo }()

	// 伪造 mihomo: 节点 + 延迟
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/proxies" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"proxies":{"node-a":{"type":"Vmess"},"node-b":{"type":"Trojan"},"节点选择":{"type":"Selector"}}}`))
			return
		case strings.HasPrefix(r.URL.Path, "/proxies/") && strings.HasSuffix(r.URL.Path, "/delay"):
			_, _ = w.Write([]byte(`{"delay":120}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer core.Close()

	// 临时 config.yaml 提供节点服务器地址(对端)。
	dir := t.TempDir()
	cfg := "proxies:\n  - name: node-a\n    server: 203.0.113.10\n  - name: node-b\n    server: 198.51.100.20\n"
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &App{Core: &Core{CtrlAddr: strings.TrimPrefix(core.URL, "http://"), DataDir: dir, ConfigPath: filepath.Join(dir, "config.yaml")}}

	// 目标用 IP 字面量, 避免测试环境依赖公网 DNS。
	req := httptest.NewRequest(http.MethodPost, "/api/probe", strings.NewReader(`{"url":"https://203.0.113.1/health","timeout":2000}`))
	rec := httptest.NewRecorder()
	a.hProbe(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Host         string `json:"host"`
		TargetGeo    []struct {
			IP       string `json:"ip"`
			Location string `json:"location"`
		} `json:"target_geo"`
		Results []struct {
			Name     string `json:"name"`
			Server   string `json:"server"`
			ServerIP string `json:"server_ip"`
			Location string `json:"location"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Host != "203.0.113.1" {
		t.Fatalf("host 解析错误: %q", out.Host)
	}
	if len(out.TargetGeo) != 1 || out.TargetGeo[0].IP != "203.0.113.1" || !strings.Contains(out.TargetGeo[0].Location, "日本") {
		t.Fatalf("目标对端位置错误: %+v", out.TargetGeo)
	}
	for _, r := range out.Results {
		if r.Name == "node-a" {
			if r.ServerIP != "203.0.113.10" || !strings.Contains(r.Location, "美国") || !strings.Contains(r.Location, "TestOrg") {
				t.Fatalf("node-a 对端位置错误: %+v", r)
			}
		}
		if r.Name == "node-b" && r.Server != "198.51.100.20" {
			t.Fatalf("node-b server 未填充: %+v", r)
		}
	}
}
