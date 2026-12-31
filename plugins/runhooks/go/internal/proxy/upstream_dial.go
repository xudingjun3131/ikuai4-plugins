package proxy

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"golang.org/x/net/proxy"
)

// DialContextFunc 与 net.Dialer.DialContext 同形, 用于给透明 bypass 指定出境路径。
type DialContextFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// 透明 bypass(不命中解密白名单/需求组域名的流量)的出境上游。
// 典型组合: 本机 OpenClash/mihomo 的 socks5 入站, 由它按 GeoIP/域名分流
// (国内 DIRECT、国外走代理节点)。历史行为是引擎本机直连, 在「设备出境靠
// OpenClash 接管、而本机 OUTPUT 境外不通」的机器上会导致 bypass 的境外流量
// 全部 tunnel dial timeout。把 bypass 交给 OpenClash 的 socks5 即可复用它的
// 分流与出境能力, 不再依赖「OpenClash 接管本机 OUTPUT」这条反复失败的路线。

// defaultBypassProxy 缺省探测的本机 socks5 地址(OpenClash 默认 socks-port)。
const defaultBypassProxy = "127.0.0.1:7891"

// DiscoverBypassUpstream 决定透明 bypass 的出境拨号器。
// 取值顺序: 环境变量 RUNHOOKS_BYPASS_PROXY(socks5://[user:pass@]host:port,
// 可带认证) → 缺省 socks5://127.0.0.1:7891。显式设为空串 "none"/"direct" 可关闭。
// 仅当上游端口 TCP 可达才启用, 否则返回 nil(bypass 回退引擎直连),
// 避免无代理环境下每条 bypass 都白等一次 socks5 超时。
func DiscoverBypassUpstream(logf func(string, ...any)) DialContextFunc {
	raw := os.Getenv("RUNHOOKS_BYPASS_PROXY")
	if raw == "none" || raw == "direct" {
		return nil
	}
	if raw == "" {
		raw = "socks5://" + defaultBypassProxy
	}
	d, host, err := socks5Dialer(raw)
	if err != nil {
		if logf != nil {
			logf("bypass upstream %q 配置无效: %v, 回退直连", raw, err)
		}
		return nil
	}
	if !tcpReachable(host, 1500*time.Millisecond) {
		if logf != nil {
			logf("bypass upstream %s 不可达, 不启用(bypass 走直连)", host)
		}
		return nil
	}
	if logf != nil {
		logf("bypass upstream 已启用: %s (bypass 流量经此出站)", host)
	}
	return d
}

// socks5Dialer 解析 socks5://[user:pass@]host:port 并返回拨号器与上游地址。
func socks5Dialer(raw string) (DialContextFunc, string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, "", err
	}
	var auth *proxy.Auth
	if u.User != nil {
		auth = &proxy.Auth{User: u.User.Username()}
		auth.Password, _ = u.User.Password()
	}
	base := &net.Dialer{Timeout: 10 * time.Second}
	d, err := proxy.SOCKS5("tcp", u.Host, auth, base)
	if err != nil {
		return nil, "", err
	}
	if cd, ok := d.(proxy.ContextDialer); ok {
		return cd.DialContext, u.Host, nil
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return d.Dial(network, addr)
	}, u.Host, nil
}

func tcpReachable(host string, timeout time.Duration) bool {
	c, err := net.DialTimeout("tcp", host, timeout)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func fakeIPTarget(addr string) bool {
	raw := os.Getenv("RUNHOOKS_FAKEIP_RANGE")
	if raw == "" {
		raw = "198.18.0.0/16"
	}
	_, network, err := net.ParseCIDR(raw)
	if err != nil {
		return false
	}
	host, _, splitErr := net.SplitHostPort(addr)
	if splitErr != nil {
		host = addr
	}
	ip := net.ParseIP(host)
	return ip != nil && network.Contains(ip)
}

// fake-ip 是 mihomo 内部映射标识，不是可路由公网 IP。
// SOCKS 不可用/失败时绝不能回退直连 fake-ip；域名目标仍允许直连解析。
func rejectFakeIPDirect(next DialContextFunc) DialContextFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if fakeIPTarget(addr) {
			return nil, fmt.Errorf("upstream: %s is fake-ip; OpenClash SOCKS required, direct fallback forbidden", addr)
		}
		return next(ctx, network, addr)
	}
}

// NewUpstreamHTTPClient 给订阅主源、remote ref 与二级脚本共用的 HTTP 出口。
// 与 DiscoverBypassUpstream 的启动时一次探测不同，这里按短周期重新探测，
// OpenClash 后启动/重启后会自动恢复 SOCKS，不会永久固定在直连或代理分支。
// SOCKS 失败才回退直连；Proxy=nil 防止环境 HTTP_PROXY 覆盖这条明确链路。
// 使用默认 Transport 的 clone，保留 HTTP/2、连接池与系统 CA 校验。
func NewUpstreamHTTPClient(timeout time.Duration, logf func(string, ...any)) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	raw := os.Getenv("RUNHOOKS_BYPASS_PROXY")
	if raw == "none" || raw == "direct" {
		tr.DialContext = rejectFakeIPDirect(tr.DialContext)
		return &http.Client{Transport: tr, Timeout: timeout}
	}
	if raw == "" {
		raw = "socks5://" + defaultBypassProxy
	}
	d, host, err := socks5Dialer(raw)
	if err != nil {
		if logf != nil {
			logf("subscription upstream %q 配置无效: %v, 使用直连", raw, err)
		}
		return &http.Client{Transport: tr, Timeout: timeout}
	}
	direct := &net.Dialer{Timeout: 10 * time.Second}
	directDial := rejectFakeIPDirect(direct.DialContext)
	var mu sync.Mutex
	var nextProbe time.Time
	var reachable bool
	lastState := 0 // 0=未知, 1=可达, 2=不可达；只在状态变化时记日志
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		now := time.Now()
		if !now.Before(nextProbe) {
			reachable = tcpReachable(host, 350*time.Millisecond)
			nextProbe = now.Add(2 * time.Second)
			state := 2
			if reachable {
				state = 1
			}
			if logf != nil && state != lastState {
				if reachable {
					logf("subscription upstream %s 可达, 订阅请求优先经 OpenClash SOCKS5", host)
				} else {
					logf("subscription upstream %s 暂不可达, 回退直连并持续重探", host)
				}
				lastState = state
			}
		}
		useSOCKS := reachable
		mu.Unlock()
		if useSOCKS {
			conn, err := d(ctx, network, addr)
			if err == nil {
				return conn, nil
			}
			// 立刻使缓存失效，下个请求可重探；当前请求仍给直连一次机会。
			mu.Lock()
			nextProbe = time.Time{}
			mu.Unlock()
			if logf != nil {
				logf("subscription upstream %s 拨号 %s 失败: %v, 回退直连", host, addr, err)
			}
		}
		return directDial(ctx, network, addr)
	}
	return &http.Client{Transport: tr, Timeout: timeout}
}
