package main

// v1.0.17 · 借 OpenWrt OpenClash 的机制修 MetaCubeXD 三个真机 bug。
//
// OpenWrt 版 OpenClash 不能整包抄：LuCI/UCI/procd/dnsmasq/nftset/ipset 全绑死
// OpenWrt，本机是裁剪的 iKuai OS V4（无 dnsmasq、无 nftables，只有 iptables-legacy
// + uClibc .so）。能抄的是四条机制：
//   1. DNS 增强模式是一等配置项，切换要重写整份 config.yaml 并重载内核；
//   2. LAN 53 端口重定向到内核 DNS 监听（OpenWrt 的 enable_redirect_dns）；
//   3. REDIRECT(TCP) + TPROXY(UDP) + ip rule/route，且绕过保留地址；
//   4. TUN 与 iptables 透明规则互斥，stack/auto-detect-interface/dns-hijack 要明确。
//
// 真机证据（192.168.9.1，订阅 1 份 / 100905 条规则）：
//   /api/transparent rules_active=0、/clash/connections 为空 → 没有流量进内核，
//   面板切 rule/global/direct 改变不了实际路径（国内走固件原生转发能通、国外被挡）；
//   GLOBAL 组选着 DIRECT → 全局模式全直连；
//   开 TUN 后 auto-route 抢默认路由 + auto-detect-interface 选错出口 + 与 iptables
//   叠加 → 全网断；
//   mihomo 的 GET /configs 不回显 dns/tun/save-only 键，MetaCubeXD 的 DNS 表单
//   永远落到内置默认 fake-ip，切了 redir-host 也看不到生效。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// ---------------------------------------------------------------- 读配置

func readConfigMap(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := yaml.Unmarshal(b, &m); err != nil || m == nil {
		return nil, fmt.Errorf("config.yaml 不是合法 YAML map")
	}
	return m, nil
}

// ---------------------------------------------------------------- GET /configs 增强
// MetaCubeXD 的「配置」页把 GET /configs 的返回值直接喂给 DNS/TUN 表单。
// mihomo 只回运行时可变键，dns/tun/sniffer/profile 这些「只在文件里」的键不回，
// 表单就落到内置默认值（enhancedMode=fake-ip、tun.stack=Mips）。把落盘值并回去，
// 面板才能显示并切换 redir-host；这是「DNS 只有 fake-ip」的直接根因。

var configOnlyKeys = []string{"dns", "tun", "sniffer", "profile"}

func (a *App) hGetConfigs(w http.ResponseWriter, r *http.Request) {
	b, code, err := a.Core.clashReq("GET", "/configs", nil, 8*time.Second)
	if err != nil {
		fail(w, http.StatusBadGateway, "内核 API 不可达: "+err.Error())
		return
	}
	if code < 200 || code >= 300 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write(b)
		return
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil || m == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write(b)
		return
	}
	cm, err := readConfigMap(a.Core.ConfigPath)
	if err == nil {
		for _, k := range configOnlyKeys {
			if v, ok := cm[k]; ok {
				m[k] = v
			}
		}
	}
	// mihomo 运行时 tun.stack 可能是无意义的 "Mips"；对外统一成合法值。
	if t, ok := m["tun"].(map[string]any); ok {
		sanitizeTunMap(t)
	}
	out, _ := json.Marshal(m)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = w.Write(out)
}

// ---------------------------------------------------------------- TUN 消毒（bug 2）

var validTunStacks = map[string]bool{"gvisor": true, "system": true, "mixed": true}

func sanitizeTunMap(t map[string]any) {
	if s, ok := t["stack"].(string); !ok || !validTunStacks[strings.ToLower(s)] {
		t["stack"] = "gvisor"
	}
	// 多网口路由器上 auto-detect-interface 会按默认路由挑错出口，固定显式管理路由。
	t["auto-detect-interface"] = false
	t["auto-route"] = true
	// 劫持 DNS 到内核 DNS；否则 TUN 抢了默认路由后域名解析走固件 DNS 直接黑洞。
	t["dns-hijack"] = []any{"0.0.0.0:53"}
	// LAN/保留网段不走 TUN，保证管理面与内网访问不因 auto-route 断掉。
	if _, ok := t["route-exclude-address"]; !ok {
		t["route-exclude-address"] = []any{
			"0.0.0.0/8", "10.0.0.0/8", "127.0.0.0/8", "169.254.0.0/16",
			"172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/4", "240.0.0.0/4",
		}
	}
}

// ---------------------------------------------------------------- DNS 消毒（bug 3）
// 抄 OpenWrt：dns 是整块替换，切 redir-host 时必须保留代理节点域名解析能力
// （default-nameserver / proxy-server-nameserver），fake-ip 时要带 fake-ip-filter。

func sanitizeDNSMap(d map[string]any, cfg map[string]any) {
	if _, ok := d["enable"]; !ok {
		d["enable"] = true
	}
	mode, _ := d["enhanced-mode"].(string)
	if mode == "" {
		mode = "fake-ip"
		d["enhanced-mode"] = mode
	}
	if _, ok := d["listen"]; !ok {
		listen := "0.0.0.0:7874"
		if ns, ok := cfg["dns"].(map[string]any); ok {
			if v, ok := ns["listen"].(string); ok && v != "" {
				listen = v
			}
		}
		d["listen"] = listen
	}
	// 默认/节点 DNS：OpenWrt 用 default-nameserver + proxy-server-nameserver 保证
	// 订阅里域名形式的节点服务器不经过 fake-ip 池，否则节点全部连不上（国外不通）。
	base := []any{"223.5.5.5", "119.29.29.29"}
	if ns, ok := cfg["dns"].(map[string]any); ok {
		if v, ok := ns["default-nameserver"].([]any); ok && len(v) > 0 {
			base = v
		}
	}
	for _, k := range []string{"default-nameserver", "proxy-server-nameserver"} {
		if _, ok := d[k]; !ok {
			d[k] = base
		}
	}
	if mode == "fake-ip" {
		if _, ok := d["fake-ip-range"]; !ok {
			d["fake-ip-range"] = "198.18.0.1/16"
		}
		if _, ok := d["fake-ip-filter"]; !ok {
			d["fake-ip-filter"] = []any{
				"*.lan", "*.local", "localhost", "127.0.0.1", "::1",
				"*.router", "*.ikuai8.com", "time.*.com", "ntp.*.com",
				"+.msftconnecttest.com", "+.msftncsi.com",
			}
		}
	}
}

// ---------------------------------------------------------------- 模式切换（bug 1）
// 全局模式把所有连接交给 GLOBAL 组；该组选 DIRECT 时「全局」等于全直连，
// 国内能通、国外全挡。切到 global 时自动把 GLOBAL 指向当前主代理组的选择。

func (a *App) ensureGlobalProxy() {
	if !a.Core.Running() {
		return
	}
	b, code, err := a.Core.clashReq("GET", "/proxies/GLOBAL", nil, 5*time.Second)
	if err != nil || code < 200 || code >= 300 {
		return
	}
	var cur struct {
		Now string `json:"now"`
	}
	if json.Unmarshal(b, &cur) != nil {
		return
	}
	if cur.Now != "" && cur.Now != "DIRECT" && cur.Now != "REJECT" {
		return
	}
	// 优先用「🚀 节点选择」当前选中的策略，再退到任一存活节点。
	candidate := ""
	gb, gc, ge := a.Core.clashReq("GET", "/proxies/"+url.PathEscape("🚀 节点选择"), nil, 5*time.Second)
	if ge == nil && gc >= 200 && gc < 300 {
		var g struct {
			Now string `json:"now"`
		}
		if json.Unmarshal(gb, &g) == nil && g.Now != "" && g.Now != "DIRECT" {
			candidate = g.Now
		}
	}
	if candidate == "" {
		if pb, pc, pe := a.Core.clashReq("GET", "/proxies", nil, 5*time.Second); pe == nil && pc >= 200 && pc < 300 {
			var all struct {
				Proxies map[string]struct {
					Type  string `json:"type"`
					Alive bool   `json:"alive"`
				} `json:"proxies"`
			}
			if json.Unmarshal(pb, &all) == nil {
				for name, v := range all.Proxies {
					if v.Alive && v.Type != "Direct" && v.Type != "Reject" && v.Type != "Selector" && v.Type != "URLTest" {
						candidate = name
						break
					}
				}
			}
		}
	}
	if candidate == "" {
		return
	}
	payload, _ := json.Marshal(map[string]string{"name": candidate})
	_, _, _ = a.Core.clashReq("PUT", "/proxies/GLOBAL", bytes.NewReader(payload), 5*time.Second)
	if a.Log != nil {
		a.Log.Printf("global-mode: GLOBAL was %q, switched to %q", cur.Now, candidate)
	}
}

// ---------------------------------------------------------------- 引流层（bug 1/2）
// OpenWrt OpenClash 启动即下发防火墙规则；本插件此前只在页面「流量接管」里手动点，
// 真机 rules_active=0 → 切模式毫无效果。订阅导入成功且 TUN 关闭时自动应用。
// TUN 开启时反过来撤掉 iptables 透明规则，避免两套接管叠加把默认路由打黑洞。

func (a *App) syncTrafficTakeover(tunEnabled bool) {
	if !a.Core.Running() {
		return
	}
	action := "apply"
	if tunEnabled {
		action = "remove"
	}
	res, err := a.runTransparent(action)
	a.noteTrafficTakeoverResult(tunEnabled, err)
	if err != nil {
		if a.Log != nil {
			a.Log.Printf("traffic-takeover %s failed: %v（将在后台重试）", action, err)
		}
		return
	}
	if a.Log != nil {
		a.Log.Printf("traffic-takeover %s: %v", action, res)
	}
}

// noteTrafficTakeoverResult 只让「期望自动接管但失败」进入重试。
// TUN 模式、成功下发都清除；人工 remove 另有 clearTrafficTakeoverRetry，
// 因此周期任务不会把用户主动关闭的接管重新打开。
func (a *App) noteTrafficTakeoverResult(tunEnabled bool, err error) {
	a.takeoverMu.Lock()
	a.takeoverRetry = !tunEnabled && err != nil
	a.takeoverMu.Unlock()
}

func (a *App) clearTrafficTakeoverRetry() {
	a.takeoverMu.Lock()
	a.takeoverRetry = false
	a.takeoverMu.Unlock()
}

func (a *App) trafficTakeoverRetryPending() bool {
	a.takeoverMu.Lock()
	defer a.takeoverMu.Unlock()
	return a.takeoverRetry
}

func (a *App) retryTrafficTakeover() {
	if a.trafficTakeoverRetryPending() && a.Core != nil && a.Core.Running() {
		a.syncTrafficTakeover(false)
	}
}

// tunPatchEnabled 判断 PATCH 里的 tun 是否把开关打开；没带 tun 键时读落盘配置。
func tunPatchEnabled(patch map[string]any, cfg map[string]any) bool {
	if t, ok := patch["tun"].(map[string]any); ok {
		if v, ok := t["enable"].(bool); ok {
			return v
		}
	}
	if t, ok := cfg["tun"].(map[string]any); ok {
		if v, ok := t["enable"].(bool); ok {
			return v
		}
	}
	return false
}

// tunEnabledFromConfig 读落盘 config.yaml 的 tun.enable，供开机重建引流用。
func tunEnabledFromConfig(dataDir string) bool {
	cfg, err := readConfigMap(filepath.Join(dataDir, "config.yaml"))
	if err != nil {
		return false
	}
	return tunPatchEnabled(nil, cfg)
}

// ensureDNSDefaults 是升级迁移：老版本生成的 config.yaml 没有 dns.listen /
// default-nameserver / proxy-server-nameserver，补上后 DNS 重定向与 redir-host
// 才能工作；同时把历史面板写进来的非法 tun 配置（stack=Mips、auto-detect-interface）
// 消毒。只在缺键/非法值时写，不覆盖用户已有合法值。
// [v1.0.34.13] ensureDNSDefaults 返回「配置是否真的被改过」。
// 之前是无条件返回 + 主流程无条件 Reload: mihomo 刚用这份 6MB/10 万条规则的
// 配置起来, 2 秒后又被整体加载一遍 —— 启动期最大的一次内存尖峰。
// 现在: 文本扫描确认默认项已就位就不解析不重写; 真改了才回 true 让调用方 Reload。
func (a *App) ensureDNSDefaults() bool {
	// 快路径: 文本扫描即可判定默认项是否已就位(见 dnsDefaultsSatisfied)。
	// [v1.0.34.18] 同时要求监听地址已绑 lan1 IP, 否则走整份解析收敛。
	if b, err := os.ReadFile(a.Core.ConfigPath); err == nil && dnsDefaultsSatisfied(b) && lanBindSatisfied(b, lanBindIP()) {
		return false
	}
	cfg, err := readConfigMap(a.Core.ConfigPath)
	if err != nil {
		return false
	}
	d, ok := cfg["dns"].(map[string]any)
	if !ok || d == nil {
		d = map[string]any{}
		cfg["dns"] = d
	}
	dnsBefore, _ := yaml.Marshal(d)
	sanitizeDNSMap(d, cfg)
	dnsAfter, _ := yaml.Marshal(d)
	changed := string(dnsBefore) != string(dnsAfter)
	if t, ok := cfg["tun"].(map[string]any); ok {
		before, _ := yaml.Marshal(t)
		sanitizeTunMap(t)
		after, _ := yaml.Marshal(t)
		if string(before) != string(after) {
			changed = true
		}
	}
	// [v1.0.34.18] dns 消毒补进来的 listen 可能仍是 0.0.0.0:7874 → 强制收敛到 lan1 IP。
	if enforceLanBindYAML(cfg, lanBindIP()) {
		changed = true
	}
	if !changed {
		return false
	}
	if a.Log != nil {
		a.Log.Printf("dns/tun 默认项需补齐, 整份重写配置 (%s)", memWatermark())
	}
	out, err := yaml.Marshal(cfg)
	if err != nil {
		return false
	}
	_ = writeConfigAtomic(a.Core.ConfigPath, out)
	return true
}
