package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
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
	// 对端位置: 该拨测节点(代理服务器)的地址与地理位置。
	Server   string `json:"server,omitempty"`
	ServerIP string `json:"server_ip,omitempty"`
	Location string `json:"location,omitempty"`
}

// 目标域名的 DNS 解析结果(系统 DNS + 内核 DNS 两路)。
type probeTargetResolve struct {
	SystemIPs []string `json:"system_ips"`
	CoreIPs   []string `json:"core_ips"`
	CoreError string   `json:"core_error,omitempty"`
}

type probeGeoEntry struct {
	IP       string `json:"ip"`
	Location string `json:"location"`
}

// GeoIP 服务地址做成包级变量, 单测可指向伪造服务。
var probeGeoBase = "http://ip-api.com"

// probeResolveTarget 解析拨测目标域名: 系统 DNS(路由器本机) + 内核 DNS(mihomo)。
func (a *App) probeResolveTarget(host string) probeTargetResolve {
	out := probeTargetResolve{SystemIPs: []string{}, CoreIPs: []string{}}
	if host == "" || net.ParseIP(host) != nil {
		if net.ParseIP(host) != nil {
			out.SystemIPs = []string{host}
			out.CoreIPs = []string{host}
		}
		return out
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err == nil {
		for _, ip := range ips {
			out.SystemIPs = append(out.SystemIPs, ip.String())
		}
	}
	// 内核 DNS: mihomo /dns/query, 不支持/失败时只记原因不影响拨测。
	body, code, err := a.Core.clashReq("GET", "/dns/query?name="+url.QueryEscape(host)+"&type=A", nil, 4*time.Second)
	if err != nil || code != http.StatusOK {
		out.CoreError = fmt.Sprintf("内核 DNS 不可用(%v/HTTP %d)", err, code)
		return out
	}
	var dq struct {
		Answer []struct {
			Type int    `json:"type"`
			Data string `json:"data"`
		} `json:"Answer"`
	}
	if json.Unmarshal(body, &dq) == nil {
		for _, ans := range dq.Answer {
			if (ans.Type == 1 || ans.Type == 28) && net.ParseIP(ans.Data) != nil {
				out.CoreIPs = append(out.CoreIPs, ans.Data)
			}
		}
	}
	return out
}

// probeNodeServers 从当前 mihomo 配置取每个节点的服务器地址(name→server)。
func (a *App) probeNodeServers() map[string]string {
	out := map[string]string{}
	path := a.Core.ConfigPath
	if path == "" && a.Core.DataDir != "" {
		path = a.Core.DataDir + "/config.yaml"
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	var cfg struct {
		Proxies []struct {
			Name   string `yaml:"name"`
			Server string `yaml:"server"`
		} `yaml:"proxies"`
	}
	if yaml.Unmarshal(b, &cfg) != nil {
		return out
	}
	for _, p := range cfg.Proxies {
		if p.Name != "" && p.Server != "" {
			out[p.Name] = p.Server
		}
	}
	return out
}

// probeGeoLocate 批量查 IP 地理位置(ip-api.com/batch), 失败降级为空, 不阻塞拨测。
func probeGeoLocate(ips []string) map[string]string {
	out := map[string]string{}
	if len(ips) == 0 {
		return out
	}
	uniq := make([]string, 0, len(ips))
	seen := map[string]bool{}
	for _, ip := range ips {
		if ip == "" || seen[ip] {
			continue
		}
		seen[ip] = true
		uniq = append(uniq, ip)
	}
	for start := 0; start < len(uniq); start += 100 {
		end := start + 100
		if end > len(uniq) {
			end = len(uniq)
		}
		arr, _ := json.Marshal(uniq[start:end])
		req, err := http.NewRequest(http.MethodPost, probeGeoBase+"/batch?fields=status,country,regionName,city,org,query", bytes.NewReader(arr))
		if err != nil {
			return out
		}
		req.Header.Set("Content-Type", "application/json")
		cl := &http.Client{Timeout: 5 * time.Second}
		resp, err := cl.Do(req)
		if err != nil {
			continue
		}
		var rows []struct {
			Status     string `json:"status"`
			Country    string `json:"country"`
			RegionName string `json:"regionName"`
			City       string `json:"city"`
			Org        string `json:"org"`
			Query      string `json:"query"`
		}
		err = json.NewDecoder(resp.Body).Decode(&rows)
		resp.Body.Close()
		if err != nil {
			continue
		}
		for _, row := range rows {
			if row.Status != "success" || row.Query == "" {
				continue
			}
			loc := strings.TrimSpace(strings.Join([]string{row.Country, row.RegionName, row.City}, " "))
			if row.Org != "" {
				loc += " · " + row.Org
			}
			out[row.Query] = strings.TrimSpace(loc)
		}
	}
	return out
}

// probeResolveIP 服务器地址可能是域名也可能是 IP, 统一解析成 IP。
func probeResolveIP(host string) string {
	if host == "" {
		return ""
	}
	if net.ParseIP(host) != nil {
		return host
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", host)
	if err != nil || len(ips) == 0 {
		return ""
	}
	return ips[0].String()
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

	// 目标域名 DNS 解析 + 对端(节点服务器)定位, 与拨测结果合并。
	host := ""
	if u, err := url.Parse(in.URL); err == nil {
		host = u.Hostname()
	}
	resolve := a.probeResolveTarget(host)
	servers := a.probeNodeServers()
	geoIPs := append([]string{}, resolve.SystemIPs...)
	geoIPs = append(geoIPs, resolve.CoreIPs...)
	for i := range results {
		srv := servers[results[i].Name]
		if srv == "" {
			continue
		}
		results[i].Server = srv
		ip := probeResolveIP(srv)
		results[i].ServerIP = ip
		if ip != "" {
			geoIPs = append(geoIPs, ip)
		}
	}
	geo := probeGeoLocate(geoIPs)
	targetGeo := make([]probeGeoEntry, 0)
	seenT := map[string]bool{}
	for _, ip := range append(append([]string{}, resolve.SystemIPs...), resolve.CoreIPs...) {
		if seenT[ip] {
			continue
		}
		seenT[ip] = true
		targetGeo = append(targetGeo, probeGeoEntry{IP: ip, Location: geo[ip]})
	}
	for i := range results {
		if results[i].ServerIP != "" {
			results[i].Location = geo[results[i].ServerIP]
		}
	}

	sortProbeResults(results)
	success := 0
	for _, r := range results {
		if r.OK {
			success++
		}
	}
	writeJSON(w, map[string]any{
		"ok": true, "url": in.URL, "host": host, "total": len(results),
		"success": success, "failed": len(results) - success,
		"elapsed_ms":     time.Since(started).Milliseconds(),
		"target_resolve": resolve,
		"target_geo":     targetGeo,
		"results":        results,
	})
}
