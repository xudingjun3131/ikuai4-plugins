package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 节点拨测: 对全部代理节点按指定网站测延迟。
// 内核(mihomo)本身支持单节点自定义 URL 的 delay 测试, 这里补齐「枚举所有
// 真实节点 + 有界并发 + 结果排序汇总」的编排, 供面板一键拨测。

type probeReq struct {
	URL         string `json:"url"`
	TimeoutMs   int    `json:"timeout"`
	Concurrency int    `json:"concurrency"`
}

type probeNodeResult struct {
	Name  string `json:"name"`
	Delay int    `json:"delay"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// 非真实出站节点的条目类型: 策略组/内置出站不参与拨测。
var probeSkipTypes = map[string]bool{
	"Selector": true, "URLTest": true, "Fallback": true, "LoadBalance": true,
	"Direct": true, "Reject": true, "RejectDrop": true, "Pass": true, "Global": true,
}

func probeNormalize(in *probeReq) {
	if strings.TrimSpace(in.URL) == "" {
		in.URL = "http://www.gstatic.com/generate_204"
	}
	in.URL = strings.TrimSpace(in.URL)
	if in.TimeoutMs <= 0 {
		in.TimeoutMs = 5000
	}
	if in.TimeoutMs < 500 {
		in.TimeoutMs = 500
	}
	if in.TimeoutMs > 20000 {
		in.TimeoutMs = 20000
	}
	if in.Concurrency <= 0 {
		in.Concurrency = 6
	}
	if in.Concurrency > 16 {
		in.Concurrency = 16
	}
}

func (a *App) probeListNodes() ([]string, error) {
	body, code, err := a.Core.clashReq("GET", "/proxies", nil, 6*time.Second)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("内核 /proxies 返回 HTTP %d", code)
	}
	var parsed struct {
		Proxies map[string]struct {
			Type string `json:"type"`
		} `json:"proxies"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("解析节点列表失败: %v", err)
	}
	names := make([]string, 0, len(parsed.Proxies))
	for name, p := range parsed.Proxies {
		if probeSkipTypes[p.Type] {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

func (a *App) probeOne(name, testURL string, timeoutMs int) probeNodeResult {
	path := "/proxies/" + url.PathEscape(name) + "/delay?url=" + url.QueryEscape(testURL) +
		"&timeout=" + strconv.Itoa(timeoutMs)
	body, code, err := a.Core.clashReq("GET", path, nil, time.Duration(timeoutMs+4000)*time.Millisecond)
	if err != nil {
		return probeNodeResult{Name: name, OK: false, Error: err.Error()}
	}
	if code != http.StatusOK {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &e)
		if e.Message != "" {
			return probeNodeResult{Name: name, OK: false, Error: e.Message}
		}
		return probeNodeResult{Name: name, OK: false, Error: fmt.Sprintf("HTTP %d", code)}
	}
	var d struct {
		Delay int `json:"delay"`
	}
	if err := json.Unmarshal(body, &d); err != nil || d.Delay <= 0 {
		return probeNodeResult{Name: name, OK: false, Error: "未返回有效延迟"}
	}
	return probeNodeResult{Name: name, Delay: d.Delay, OK: true}
}

func sortProbeResults(rs []probeNodeResult) {
	sort.SliceStable(rs, func(i, j int) bool {
		if rs[i].OK != rs[j].OK {
			return rs[i].OK
		}
		if rs[i].OK && rs[i].Delay != rs[j].Delay {
			return rs[i].Delay < rs[j].Delay
		}
		return rs[i].Name < rs[j].Name
	})
}

func (a *App) hProbe(w http.ResponseWriter, r *http.Request) {
	var in probeReq
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&in) // 空 body 也允许, 全走默认值
	}
	probeNormalize(&in)
	if !strings.HasPrefix(in.URL, "http://") && !strings.HasPrefix(in.URL, "https://") {
		fail(w, 400, "拨测地址需以 http:// 或 https:// 开头")
		return
	}
	names, err := a.probeListNodes()
	if err != nil {
		fail(w, 502, "获取节点列表失败: "+err.Error())
		return
	}
	if len(names) == 0 {
		writeJSON(w, map[string]any{"ok": true, "url": in.URL, "total": 0, "success": 0, "failed": 0, "results": []probeNodeResult{}})
		return
	}
	started := time.Now()
	sem := make(chan struct{}, in.Concurrency)
	var wg sync.WaitGroup
	results := make([]probeNodeResult, len(names))
	for i, name := range names {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = a.probeOne(name, in.URL, in.TimeoutMs)
		}(i, name)
	}
	wg.Wait()
	sortProbeResults(results)
	success := 0
	for _, r := range results {
		if r.OK {
			success++
		}
	}
	writeJSON(w, map[string]any{
		"ok": true, "url": in.URL, "total": len(results),
		"success": success, "failed": len(results) - success,
		"elapsed_ms": time.Since(started).Milliseconds(),
		"results":    results,
	})
}
