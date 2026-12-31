package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// [v1.0.32] 设备自身流量代理（B 方案）的 Go 侧护栏。
// shell 侧 self_proxy.sh 负责 fail-closed 下发/撤除；这里负责两件运行时的事：
//  1) apply 返回 pending 后，从「引擎进程」(即设备自身) 发起一次直连 HTTPS 自检，
//     通不过就自动 self-remove 恢复直连（回环风暴/断网时也必然通不过）；
//  2) watchdog 每 tick 检查：规则处于激活态但 mihomo 失联连续 3 次 -> 自动撤除，
//     避免「openclash 一挂，设备自身外联全断」。
// 自检 URL 可由 OC_SELF_CHECK_URL 指定（测试环境指向可达地址）；OC_SELF_CHECK_SKIP=1
// 仅供测试环境调试，绝不在产线设置。

const selfStateName = "transparent.self.state"
const selfDisabledName = "self-proxy.disabled"
const selfEnabledName = "self-proxy.enabled"

func selfStatePath(a *App) string    { return filepath.Join(a.DataDir, selfStateName) }
func selfDisabledPath(a *App) string { return filepath.Join(a.DataDir, selfDisabledName) }
func selfEnabledPath(a *App) string  { return filepath.Join(a.DataDir, selfEnabledName) }

// 设备自身代理默认关闭，必须由用户明确授权。1.0.34.x 曾默认开启，可能在升级
// 时改变 DDNS 出口，属于不可接受的隐式网络变更；只有 enabled 文件才可自动恢复。
func selfProxyEnabled(a *App) bool {
	_, err := os.Stat(selfEnabledPath(a))
	return err == nil
}

func setSelfProxyEnabled(a *App, enabled bool) error {
	if enabled {
		if err := os.WriteFile(selfEnabledPath(a), []byte("enabled by user\n"), 0o600); err != nil {
			return err
		}
		if err := os.Remove(selfDisabledPath(a)); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.Remove(selfEnabledPath(a)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.WriteFile(selfDisabledPath(a), []byte("disabled by user\n"), 0o600)
}

// ensureSelfProxy 在引擎/内核启动后自动恢复自身代理。每次都重下发而不是只看
// state 文件：state 在数据盘会跨重启保留，但 iptables 会随设备重启丢失。
func (a *App) ensureSelfProxy() {
	a.selfMu.Lock()
	defer a.selfMu.Unlock()
	if !selfProxyEnabled(a) || a.Core == nil || !a.Core.Running() {
		return
	}
	// 周期 reconcile 与启动共用：真实跳链还在就不重复热载/重下发；
	// state 残留但跳链丢失时 self-status.active=0，会继续恢复。
	if st, err := a.runTransparent("self-status"); err == nil && st["active"] == 1 {
		return
	}
	m, err := a.runSelfApplyLocked("")
	if err == nil && m["ok"] != true {
		err = fmt.Errorf("self-apply 未生效: %v", m["error"])
	}
	if err != nil {
		if a.Log != nil {
			a.Log.Printf("[self-proxy] 启动自动启用失败: %v", err)
		}
		return
	}
	if a.Log != nil {
		a.Log.Printf("[self-proxy] 启动自动启用成功: mode=%v fakeip=%v", m["mode"], m["fakeip_range"])
	}
}

func (a *App) removeSelfProxyRuntime() (map[string]any, error) {
	a.selfMu.Lock()
	defer a.selfMu.Unlock()
	return a.runTransparent("self-remove")
}

// selfCommitted 为 true 表示 state 存在且已通过自检（非 pending）。
func selfCommitted(a *App) bool {
	b, err := os.ReadFile(selfStatePath(a))
	if err != nil {
		return false
	}
	return !strings.Contains(string(b), "pending=1")
}

// resolveSelfCheckURL 优先级: API 请求参数 > OC_SELF_CHECK_URL 环境变量 > 默认。
// [v1.0.32.1] 修 QA 台 FAIL 暴露的「自检 URL 硬编码不可覆写」: 1.0.32.0 的
// selfCheckURL 只读引擎进程环境变量, POST /api/transparent 里的 check_url/url
// 被 hTransparentPost 直接丢弃, 测试侧 4 次覆写尝试全部无效, 排查换不了目标。
func resolveSelfCheckURL(reqURL string) string {
	if reqURL != "" {
		return reqURL
	}
	if v := os.Getenv("OC_SELF_CHECK_URL"); v != "" {
		return v
	}
	// [v1.0.33.0] 默认自检目标对齐 admin 的业务目标「设备自身能访问 google」。
	// 旧默认 www.baidu.com 命中 DIRECT, 在全量 OUTPUT REDIRECT 架构下会把 mihomo
	// 的 DIRECT 出站劫回自身而 EOF(三轮真机 FAIL 的根因); 本版改为目标选择性
	// REDIRECT, DIRECT 目标根本不进链, 故自检目标本身不再制造回环。
	return "https://www.google.com/generate_204"
}

func selfCheckURL() string { return resolveSelfCheckURL("") }

// validateSelfCheckURL 显式校验而非静默忽略, 杜绝「传了参数却没生效」的假绿。
func validateSelfCheckURL(raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("check_url 非法(需 http/https 绝对地址): %q", raw)
	}
	return nil
}

// classifySelfCheckError 把空泛 EOF/timeout 归类, 便于真机定位。
func classifySelfCheckError(err error) string {
	if err == nil {
		return "none"
	}
	s := err.Error()
	switch {
	case strings.Contains(s, "EOF"):
		return "eof_peer_closed"
	case strings.Contains(s, "TLS") || strings.Contains(s, "handshake") || strings.Contains(s, "certificate"):
		return "tls"
	case strings.Contains(s, "timeout") || strings.Contains(s, "deadline exceeded") || strings.Contains(s, "i/o timeout"):
		return "timeout"
	case strings.Contains(s, "no such host") || strings.Contains(s, "lookup ") || strings.Contains(s, "DNS"):
		return "dns"
	case strings.Contains(s, "connection refused"):
		return "refused"
	case strings.Contains(s, "HTTP "):
		return "http_status"
	default:
		return "other"
	}
}

// selfConnectivityCheck 强制 Proxy=nil，让流量真正走 nat OUTPUT -> REDIRECT 路径。
// 它验证的是「设备自身外联没有被打破」，不验证是否真的走了代理节点（后者由测试侧
// 用境外 URL 单独验收）。回环时连接必然超时，因此这也是回环探针。
func selfConnectivityCheck() error { return selfConnectivityCheckURL(selfCheckURL()) }

func selfConnectivityCheckURL(target string) error {
	tr := &http.Transport{
		Proxy:               nil,
		DialContext:         (&net.Dialer{Timeout: 6 * time.Second}).DialContext,
		TLSHandshakeTimeout: 6 * time.Second,
		DisableKeepAlives:   true,
	}
	cli := &http.Client{Transport: tr, Timeout: 10 * time.Second}
	var last error
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			cancel()
			return err
		}
		resp, err := cli.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 512))
			_ = resp.Body.Close()
			cancel()
			if resp.StatusCode >= 200 && resp.StatusCode < 400 {
				return nil
			}
			last = fmt.Errorf("HTTP %d", resp.StatusCode)
		} else {
			last = err
			cancel()
		}
		time.Sleep(1 * time.Second)
	}
	return last // 前缀由 runSelfApply 统一包装, 避免重复
}

// runSelfApply 下发规则并做自检；任一环节不通过都撤除并恢复直连。
func (a *App) runSelfApply(checkURL string) (map[string]any, error) {
	a.selfMu.Lock()
	defer a.selfMu.Unlock()
	return a.runSelfApplyLocked(checkURL)
}

func (a *App) runSelfApplyLocked(checkURL string) (map[string]any, error) {
	target := resolveSelfCheckURL(checkURL)
	if a.Core == nil || !a.Core.Running() {
		return nil, fmt.Errorf("mihomo 未运行，无法启用设备自身代理")
	}
	if err := a.ensureSelfProxyDNS(); err != nil {
		_ = a.restoreSelfProxyDNS()
		return nil, err
	}
	m, err := a.runTransparent("self-apply")
	if err != nil {
		// 下发本身失败也兜底撤一次，防止半截规则
		_, _ = a.runTransparent("self-remove")
		_ = a.restoreSelfProxyDNS()
		return nil, err
	}
	if m["ok"] != true {
		_ = a.restoreSelfProxyDNS()
		return m, nil // shell 已 fail-closed 拒发，原样返回
	}
	if os.Getenv("OC_SELF_CHECK_SKIP") == "1" {
		if _, e := a.runTransparent("self-commit"); e != nil {
			return nil, e
		}
		m["pending"] = false
		m["self_check"] = "skipped(OC_SELF_CHECK_SKIP=1, 仅测试环境)"
		m["self_check_url"] = target
		return m, nil
	}
	if err := selfConnectivityCheckURL(target); err != nil {
		// 对照探测只读、走回环被排除, 不改变 fail-closed 结果, 只把 EOF 升级为可判定证据。
		diag := a.probeDirectDelay(target)
		_, _ = a.runTransparent("self-remove")
		_ = a.restoreSelfProxyDNS()
		if a.Log != nil {
			a.Log.Printf("[self-proxy] 自检失败(url=%s class=%s direct_delay=%s), 已自动撤除 OUTPUT 规则: %v",
				target, classifySelfCheckError(err), diag, err)
		}
		return nil, fmt.Errorf("设备自身连通性自检失败(%s): %v [class=%s; DIRECT对照=%s; 链路=%s]; 已自动撤除设备自身代理规则并恢复直连",
			target, err, classifySelfCheckError(err), diag, selfExcludeSummary(m))
	}
	if _, err := a.runTransparent("self-commit"); err != nil {
		_, _ = a.runTransparent("self-remove")
		return nil, err
	}
	m["pending"] = false
	m["self_check"] = "ok"
	m["self_check_url"] = target
	return m, nil
}

// probeDirectDelay 用 mihomo external-controller 的 /proxies/DIRECT/delay 做对照:
// 该请求目的 127.0.0.1:CorePort, 被 self_proxy.sh 的 -o lo RETURN 排除, 不进
// nat OUTPUT REDIRECT, 测的是「mihomo 内核 -> 外网」是否可达。对照成功而
// Proxy=nil 自检 EOF 时用于区分「外网不通」与「链路未通」, 仅丰富诊断。
// [v1.0.33.0] 目标选择性 REDIRECT 架构下不再依赖 emark/routing-mark 排除,
// 该对照只作诊断, 不绕过护栏、不改判据、不作独立 PASS 依据。
func (a *App) probeDirectDelay(target string) string {
	if a.Core == nil {
		return "unavailable(no core)"
	}
	path := "/proxies/DIRECT/delay?url=" + url.QueryEscape(target) + "&timeout=5000"
	b, code, err := a.Core.clashReq("GET", path, nil, 6*time.Second)
	return describeDirectDelay(code, b, err)
}

// describeDirectDelay 把 mihomo DIRECT delay 的原始响应转成可读诊断。
// [v1.0.32.2] QA 台 500 体里是 code=503 body={"message":"An error occurred in
// the delay test"}，1.0.32.1 只把它原样贴出，测试明确要求补可读原因。
// 关键口径: 503 是「DIRECT delay 探测自身失败」，既不是外网不通证据，也不与
// Proxy=nil 自检 EOF 独立（该探测同样走 mihomo DIRECT 出站，会被同一回环影响），
// 因此绝不把它当「对照 200」或 PASS 依据；只作诊断丰富，不改 fail-closed 判据。
func describeDirectDelay(code int, b []byte, err error) string {
	if err != nil {
		return fmt.Sprintf("unavailable(%v)", err)
	}
	body := strings.TrimSpace(string(b))
	if code == 200 {
		return fmt.Sprintf("code=200 body=%s", body)
	}
	reason := body
	var j struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(b, &j) == nil && j.Message != "" {
		reason = j.Message
	}
	return fmt.Sprintf("code=%d reason=%q (DIRECT/delay 探测自身失败, 非外网不通证据; 该请求同样经 mihomo DIRECT 出站, 与 Proxy=nil 自检 EOF 可能同源, 不作独立对照/PASS 依据)", code, reason)
}

// selfExcludeSummary 把 shell 回传的链路状态压进自检失败诊断，真机一次读全：
// 目标选择性模式 / fake-ip 段 / DNS 端口 / 上游 DNS 排除数。避免只给空泛 EOF。
// [v1.0.33.0] 兼容新旧两种回包：新版 mode/fakeip_range/dns_port，旧版 backends。
func selfExcludeSummary(m map[string]any) string {
	if m == nil {
		return "unknown"
	}
	if mode, _ := m["mode"].(string); mode != "" {
		return fmt.Sprintf("mode=%s fakeip=%v dns=%v upstream_excluded=%v", mode,
			m["fakeip_range"], m["dns_port"], m["upstream_dns_excluded"])
	}
	backends, _ := m["backends"].(string)
	if backends == "" {
		backends, _ = m["backend"].(string)
	}
	attached := m["process_attached"]
	if backends == "" {
		return fmt.Sprintf("backends=unknown attached=%v", attached)
	}
	return fmt.Sprintf("backends=%s attached=%v", backends, attached)
}

// selfProxyGuard 由 watchdog ticker 周期调用。返回 true 表示本次触发了自动撤除。
func (a *App) selfProxyGuard(consecutiveFailures *int) bool {
	if a.Core == nil {
		return false
	}
	if !selfCommitted(a) {
		*consecutiveFailures = 0
		return false
	}
	if a.Core.Running() {
		*consecutiveFailures = 0
		return false
	}
	*consecutiveFailures++
	if *consecutiveFailures < 3 {
		return false
	}
	if _, err := a.removeSelfProxyRuntime(); err == nil {
		if a.Log != nil {
			a.Log.Printf("[self-proxy] mihomo 连续失联 3 tick，已自动撤除设备自身 OUTPUT 规则，恢复直连")
		}
	}
	*consecutiveFailures = 0
	return true
}
