package api

// [egress-camo 1.7.4.3] 出口伪装联动：NetLoom 作为统一控制面，协调
// FakeHTTP(TCP 握手伪装) 与 FakeSIP(UDP SIP 伪装)。三者组合场景：
//  1) 全协议出口伪装：TCP->FakeHTTP，UDP->FakeSIP
//  2) NetLoom 解密改写 + FakeHTTP 回源伪装
//  3) QUIC 两条腿分流：FakeSIP exclude_ports=[443]，UDP/443 交 NetLoom QUIC 降级
//  4) 观测验证闭环：/api/egress-camo/verify 汇总插件状态+nft 规则+注入计数
//  5) 分设备编排：沿用 OpenClash 单一 NAT 归属 + NetLoom devices.json
//
// 端口安全：本功能不新增任何监听端口。控制面完全复用既有 NetLoom HTTP API
// （新固件只绑 127.0.0.1，经 OpenResty /plugin_proxy/runhooks 同源代理且校验
// sess_key）；对 fakehttp/fakesip 的控制只调用本机 /usr/ikuai/function/plugin_*
// 与 127.0.0.1 回环 API，绝不绑定 WAN 口、不改动 WAN NAT。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/GitterBois/runhooks/internal/protocol"
)

const (
	fakehttpFnDefault = "/usr/ikuai/function/plugin_fakehttp"
	fakesipFnDefault  = "/usr/ikuai/function/plugin_fakesip"
)

type CamoRunner interface {
	Run(ctx context.Context, name string, args ...string) (string, error)
}

type execCamoRunner struct{}

func (execCamoRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	c, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(c, name, args...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// CamoService 持有可注入依赖（测试用 Fake runner/HTTP client，生产走默认实现）。
type CamoService struct {
	Runner    CamoRunner
	HTTP      *http.Client
	RouteFile string
	Fakehttp  string
	Fakesip   string
	APIBase   func(port int) string
}

func NewCamoService() *CamoService {
	return &CamoService{
		Runner:    execCamoRunner{},
		HTTP:      &http.Client{Timeout: 4 * time.Second},
		RouteFile: "/proc/net/route",
		Fakehttp:  fakehttpFnDefault,
		Fakesip:   fakesipFnDefault,
	}
}

func (c *CamoService) runner() CamoRunner {
	if c != nil && c.Runner != nil {
		return c.Runner
	}
	return execCamoRunner{}
}

func (c *CamoService) httpClient() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 4 * time.Second}
}

func (c *CamoService) apiBase(port int) string {
	if c != nil && c.APIBase != nil {
		return c.APIBase(port)
	}
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

func (c *CamoService) fakehttpFn() string {
	if c != nil && c.Fakehttp != "" {
		return c.Fakehttp
	}
	return fakehttpFnDefault
}

func (c *CamoService) fakesipFn() string {
	if c != nil && c.Fakesip != "" {
		return c.Fakesip
	}
	return fakesipFnDefault
}

type CamoMode struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Desc string `json:"desc"`
}

type CamoPreset struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Desc        string `json:"desc"`
	Host        string `json:"host"`
	IPv4        string `json:"ipv4"`
	IPv6        string `json:"ipv6"`
	Inbound     string `json:"inbound"`
	Outbound    string `json:"outbound"`
	UseIptables string `json:"use_iptables"`
}

// fallbackPresets 与 fakehttp 1.0.0.3 内置预设保持一致；旧版 fakehttp 不含 presets 字段时兜底。
var fallbackPresets = []CamoPreset{
	{ID: "cn_common", Name: "国内通用（推荐）", Desc: "家宽/国内线路通用伪装，握手表现为访问百度 HTTPS，IPv4 入站+出站", Host: "www.baidu.com", IPv4: "1", IPv6: "0", Inbound: "1", Outbound: "1", UseIptables: "0"},
	{ID: "cn_outbound", Name: "国内仅出站", Desc: "只处理本机/内网主动发起的出站连接，不处理外网入站，副作用最小", Host: "www.qq.com", IPv4: "1", IPv6: "0", Inbound: "0", Outbound: "1", UseIptables: "0"},
	{ID: "cn_ipv6", Name: "国内 IPv4+IPv6", Desc: "宽带已开 IPv6 时双栈同时伪装，适合 IPv6 线路限速或识别场景", Host: "www.baidu.com", IPv4: "1", IPv6: "1", Inbound: "1", Outbound: "1", UseIptables: "0"},
	{ID: "intl_common", Name: "海外/国际通用", Desc: "国际出口/海外线路常用 HTTPS 伪装域名，仅出站", Host: "www.microsoft.com", IPv4: "1", IPv6: "0", Inbound: "0", Outbound: "1", UseIptables: "0"},
	{ID: "intl_ipv6", Name: "海外 IPv4+IPv6", Desc: "海外双栈线路，仅出站并同时处理 IPv6", Host: "www.microsoft.com", IPv4: "1", IPv6: "1", Inbound: "0", Outbound: "1", UseIptables: "0"},
	{ID: "proxy_tunnel", Name: "代理/隧道伴随", Desc: "配合 OpenVPN-TCP/SSH/Trojan 等 TCP 代理或隧道的出站握手伪装", Host: "www.cloudflare.com", IPv4: "1", IPv6: "0", Inbound: "0", Outbound: "1", UseIptables: "0"},
	{ID: "download_pt", Name: "下载/PT", Desc: "BT/PT/大文件下载场景，伪装成国内云厂商 HTTPS，入站+出站", Host: "www.aliyun.com", IPv4: "1", IPv6: "0", Inbound: "1", Outbound: "1", UseIptables: "0"},
	{ID: "game_console", Name: "游戏/主机联机", Desc: "游戏主机/联机出站连接，仅出站，减少入站额外握手处理", Host: "www.qq.com", IPv4: "1", IPv6: "0", Inbound: "0", Outbound: "1", UseIptables: "0"},
}

func defaultCamoModes() []CamoMode {
	return []CamoMode{
		{ID: "full", Name: "全协议出口伪装", Desc: "TCP 走 FakeHTTP（HTTP/HTTPS 握手伪装），UDP 走 FakeSIP（SIP 伪装）"},
		{ID: "tcp", Name: "仅 TCP（NetLoom 回源）", Desc: "FakeHTTP 伪装 TCP 回源/代理/隧道握手；适用于 NetLoom 解密改写场景"},
		{ID: "udp", Name: "仅 UDP（SIP 伪装）", Desc: "FakeSIP 伪装 UDP 为 SIP/VoIP；适用于 QUIC/游戏/语音等 UDP 业务"},
		{ID: "off", Name: "关闭联动", Desc: "停止 FakeHTTP 与 FakeSIP，不改变其余配置"},
	}
}

type fakesipConfig struct {
	Enabled      bool     `json:"enabled"`
	Interfaces   []string `json:"interfaces"`
	Direction    string   `json:"direction"`
	IPv4         bool     `json:"ipv4"`
	IPv6         bool     `json:"ipv6"`
	TTL          int      `json:"ttl"`
	Repeat       int      `json:"repeat"`
	MaxPackets   int      `json:"max_packets"`
	SIPURI       string   `json:"sip_uri"`
	PayloadFile  string   `json:"payload_file"`
	LogLevel     string   `json:"log_level"`
	ExcludePorts []int    `json:"exclude_ports"`
}

func defaultFakesipConfig() fakesipConfig {
	return fakesipConfig{Enabled: false, Interfaces: []string{"all"}, Direction: "both", IPv4: true, IPv6: true,
		TTL: 3, Repeat: 2, MaxPackets: 5, LogLevel: "info", ExcludePorts: []int{}}
}

func (c *CamoService) wanInterface() string {
	path := "/proc/net/route"
	if c != nil && c.RouteFile != "" {
		path = c.RouteFile
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(string(b), "\n")
	bestIface := ""
	bestMetric := int64(1<<62 - 1)
	for _, line := range lines[1:] {
		f := strings.Fields(line)
		if len(f) < 8 {
			continue
		}
		if f[1] != "00000000" {
			continue
		}
		flags, err := strconv.ParseInt(f[3], 16, 64)
		if err != nil || flags&0x2 == 0 {
			continue
		}
		metric, err := strconv.ParseInt(f[6], 10, 64)
		if err != nil {
			continue
		}
		if metric < bestMetric {
			bestMetric = metric
			bestIface = f[0]
		}
	}
	return bestIface
}

func parseJSONMap(out string) (map[string]any, error) {
	trimmed := strings.TrimSpace(out)
	if trimmed == "" {
		return nil, fmt.Errorf("插件返回为空")
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(trimmed), &m); err != nil {
		return nil, fmt.Errorf("JSON 解析失败: %w (%.120s)", err, trimmed)
	}
	return m, nil
}

func (c *CamoService) pluginShow(ctx context.Context, fn string) (map[string]any, error) {
	out, err := c.runner().Run(ctx, fn, "show")
	if err != nil {
		detail := strings.TrimSpace(out)
		if detail != "" {
			return nil, fmt.Errorf("%v: %.160s", err, detail)
		}
		return nil, err
	}
	return parseJSONMap(out)
}

func presetsFromFakehttp(show map[string]any) []CamoPreset {
	if show != nil {
		if raw, ok := show["presets"]; ok && raw != nil {
			b, err := json.Marshal(raw)
			if err == nil {
				var ps []CamoPreset
				if json.Unmarshal(b, &ps) == nil && len(ps) > 0 {
					return ps
				}
			}
		}
	}
	return fallbackPresets
}

func findPreset(ps []CamoPreset, id string) (CamoPreset, bool) {
	for _, p := range ps {
		if p.ID == id {
			return p, true
		}
	}
	return CamoPreset{}, false
}

func fakesipPort(show map[string]any) int {
	if show != nil {
		if v, ok := show["apiPort"].(float64); ok && v > 0 && v < 65536 {
			return int(v)
		}
	}
	return 19092
}

func (c *CamoService) fakesipRequest(ctx context.Context, port int, method, path string, body any) ([]byte, int, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.apiBase(port)+path, rdr)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return data, resp.StatusCode, fmt.Errorf("HTTP %d: %.160s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return data, resp.StatusCode, nil
}

func (c *CamoService) fakesipConfig(ctx context.Context, port int) (fakesipConfig, error) {
	cfg := defaultFakesipConfig()
	data, _, err := c.fakesipRequest(ctx, port, http.MethodGet, "/api/config", nil)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, err
	}
	if cfg.ExcludePorts == nil {
		cfg.ExcludePorts = []int{}
	}
	return cfg, nil
}

func protocolQuicInfo(p *protocol.Manager) map[string]any {
	if p == nil || p.DataPlane == nil {
		return nil
	}
	cfg := p.DataPlane.Config()
	return map[string]any{
		"config":           cfg.QUIC,
		"dataplaneEnabled": cfg.Enabled,
		"udpListen":        cfg.UDPListen,
		"stats":            p.DataPlane.Stats(),
	}
}

type camoStatus struct {
	OK           bool           `json:"ok"`
	WANInterface string         `json:"wanIface"`
	Modes        []CamoMode     `json:"modes"`
	Presets      []CamoPreset   `json:"presets"`
	Fakehttp     map[string]any `json:"fakehttp"`
	Fakesip      map[string]any `json:"fakesip"`
	FakesipCfg   *fakesipConfig `json:"fakesipConfig,omitempty"`
	Quic         map[string]any `json:"quic,omitempty"`
	Warnings     []string       `json:"warnings"`
	Exposure     string         `json:"exposure"`
}

func (c *CamoService) buildStatus(ctx context.Context, proto *protocol.Manager) camoStatus {
	st := camoStatus{OK: true, Modes: defaultCamoModes(), Warnings: []string{},
		Exposure: "本联动不新增监听端口：控制面复用 NetLoom 既有 API（新固件 127.0.0.1 经 /plugin_proxy/runhooks 同源代理），对 FakeHTTP/FakeSIP 仅调用本机 plugin_* 函数与 127.0.0.1 回环 API，不影响 WAN 口与 NAT"}
	st.WANInterface = c.wanInterface()
	if st.WANInterface == "" {
		st.Warnings = append(st.Warnings, "未解析到默认路由 WAN 接口，FakeSIP 将保持原有 interfaces 配置")
	}
	if show, err := c.pluginShow(ctx, c.fakehttpFn()); err != nil {
		st.Warnings = append(st.Warnings, "fakehttp 插件不可用: "+err.Error())
		st.Fakehttp = map[string]any{"available": false, "error": err.Error()}
	} else {
		show["available"] = true
		st.Fakehttp = show
		if iface, _ := show["iface"].(string); iface != "" && st.WANInterface != "" && iface != st.WANInterface {
			st.Warnings = append(st.Warnings, fmt.Sprintf("FakeHTTP 接口 %s 与 WAN 默认路由接口 %s 不一致", iface, st.WANInterface))
		}
	}
	st.Presets = presetsFromFakehttp(st.Fakehttp)
	if show, err := c.pluginShow(ctx, c.fakesipFn()); err != nil {
		st.Warnings = append(st.Warnings, "fakesip 插件不可用: "+err.Error())
		st.Fakesip = map[string]any{"available": false, "error": err.Error()}
	} else {
		show["available"] = true
		st.Fakesip = show
		if statusNum, _ := show["status"].(float64); statusNum == 1 {
			if cfg, err := c.fakesipConfig(ctx, fakesipPort(show)); err == nil {
				st.FakesipCfg = &cfg
				hasAll := false
				hasWan := false
				for _, it := range cfg.Interfaces {
					if it == "all" {
						hasAll = true
					}
					if it == st.WANInterface {
						hasWan = true
					}
				}
				if st.WANInterface != "" && !hasWan && !hasAll {
					st.Warnings = append(st.Warnings, fmt.Sprintf("FakeSIP interfaces=%v 不含 WAN 接口 %s（all 或指定 WAN 才会生效于 WAN 出口）", cfg.Interfaces, st.WANInterface))
				}
			} else {
				st.Warnings = append(st.Warnings, "FakeSIP 引擎 API 读取配置失败: "+err.Error())
			}
		}
	}
	if q := protocolQuicInfo(proto); q != nil {
		st.Quic = q
	}
	return st
}

type camoApplyReq struct {
	Mode         string `json:"mode"`
	Preset       string `json:"preset"`
	ExcludePorts []int  `json:"exclude_ports"`
	QuicSplit    bool   `json:"quic_split"`
	Autostart    *bool  `json:"autostart"`
	Iface        string `json:"iface"`
}

type camoApplyResp struct {
	OK           bool        `json:"ok"`
	Mode         string      `json:"mode"`
	Preset       string      `json:"preset"`
	WANInterface string      `json:"wanIface"`
	Steps        []string    `json:"steps"`
	Warnings     []string    `json:"warnings"`
	Error        string      `json:"error,omitempty"`
	Status       *camoStatus `json:"status,omitempty"`
}

var (
	camoPresetRe = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)
	camoIfaceRe  = regexp.MustCompile(`^[A-Za-z0-9_.:@-]{1,32}$`)
)

func uniqueSortedPorts(ports []int) []int {
	seen := map[int]bool{}
	out := []int{}
	for _, p := range ports {
		if p < 1 || p > 65535 {
			continue
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Ints(out)
	return out
}

func (c *CamoService) apply(ctx context.Context, req camoApplyReq, proto *protocol.Manager) (camoApplyResp, int) {
	resp := camoApplyResp{OK: false, Mode: req.Mode, Preset: req.Preset, Steps: []string{}, Warnings: []string{}}
	switch req.Mode {
	case "full", "tcp", "udp", "off":
	default:
		resp.Error = "mode 必须是 full/tcp/udp/off"
		return resp, http.StatusBadRequest
	}
	if req.Preset == "" {
		req.Preset = "cn_common"
	}
	if !camoPresetRe.MatchString(req.Preset) {
		resp.Error = "preset 非法"
		return resp, http.StatusBadRequest
	}
	for _, p := range req.ExcludePorts {
		if p < 1 || p > 65535 {
			resp.Error = fmt.Sprintf("exclude_ports 端口非法: %d", p)
			return resp, http.StatusBadRequest
		}
	}
	if req.Iface != "" && !camoIfaceRe.MatchString(req.Iface) {
		resp.Error = "iface 非法"
		return resp, http.StatusBadRequest
	}

	// 先读取 fakehttp 状态以获得预设与可用性
	fhShow, fhErr := c.pluginShow(ctx, c.fakehttpFn())
	presets := presetsFromFakehttp(fhShow)
	preset, okPreset := findPreset(presets, req.Preset)
	if !okPreset {
		resp.Error = "未知预设: " + req.Preset
		return resp, http.StatusBadRequest
	}
	wan := req.Iface
	if wan == "" {
		wan = c.wanInterface()
	}
	resp.WANInterface = wan

	fail := func(code int, format string, args ...any) (camoApplyResp, int) {
		resp.Error = fmt.Sprintf(format, args...)
		if st := c.buildStatus(ctx, proto); true {
			resp.Status = &st
		}
		return resp, code
	}
	run := func(fn string, args ...string) (string, error) {
		out, err := c.runner().Run(ctx, fn, args...)
		return out, err
	}

	tcpOn := req.Mode == "full" || req.Mode == "tcp"
	udpOn := req.Mode == "full" || req.Mode == "udp"

	// ---- TCP 腿：FakeHTTP ----
	if tcpOn {
		if fhErr != nil && fhShow == nil {
			return fail(http.StatusBadGateway, "fakehttp 插件不可用: %v", fhErr)
		}
		out, err := run(c.fakehttpFn(), "apply_preset", "preset="+preset.ID, "launch=1")
		if err != nil || strings.Contains(out, "unknown command") {
			// 兼容旧版 fakehttp（无 apply_preset）：退回 set_config + start
			args := []string{"set_config",
				"FAKEHTTP_HOST=" + preset.Host,
				"FAKEHTTP_IPV4=" + preset.IPv4,
				"FAKEHTTP_IPV6=" + preset.IPv6,
				"FAKEHTTP_INBOUND=" + preset.Inbound,
				"FAKEHTTP_OUTBOUND=" + preset.Outbound,
				"FAKEHTTP_USE_IPTABLES=" + preset.UseIptables}
			if o2, e2 := run(c.fakehttpFn(), args...); e2 != nil {
				return fail(http.StatusBadGateway, "FakeHTTP 保存预设失败: %v: %s", e2, strings.TrimSpace(o2))
			}
			if o2, e2 := run(c.fakehttpFn(), "start"); e2 != nil {
				return fail(http.StatusBadGateway, "FakeHTTP 启动失败: %v: %s", e2, strings.TrimSpace(o2))
			}
			resp.Steps = append(resp.Steps, "fakehttp: set_config+start preset="+preset.ID+" (兼容旧版)")
		} else {
			resp.Steps = append(resp.Steps, "fakehttp: apply_preset preset="+preset.ID+" launch=1")
		}
		if req.Autostart != nil {
			v := "0"
			if *req.Autostart {
				v = "1"
			}
			if _, e := run(c.fakehttpFn(), "set_auto_start", "enabled="+v); e == nil {
				resp.Steps = append(resp.Steps, "fakehttp: set_auto_start enabled="+v)
			}
		}
	} else {
		if _, e := run(c.fakehttpFn(), "stop"); e == nil {
			resp.Steps = append(resp.Steps, "fakehttp: stop")
		}
		if req.Autostart != nil && !*req.Autostart {
			_, _ = run(c.fakehttpFn(), "set_auto_start", "enabled=0")
			resp.Steps = append(resp.Steps, "fakehttp: set_auto_start enabled=0")
		}
	}

	// ---- UDP 腿：FakeSIP ----
	if udpOn {
		if _, err := c.pluginShow(ctx, c.fakesipFn()); err != nil {
			return fail(http.StatusBadGateway, "fakesip 插件不可用: %v", err)
		}
		if out, err := run(c.fakesipFn(), "start"); err != nil {
			return fail(http.StatusBadGateway, "FakeSIP 启动失败: %v: %s", err, strings.TrimSpace(out))
		}
		resp.Steps = append(resp.Steps, "fakesip: start")
		port := 19092
		if show, err := c.pluginShow(ctx, c.fakesipFn()); err == nil {
			port = fakesipPort(show)
		}
		cfg, err := c.fakesipConfig(ctx, port)
		if err != nil {
			return fail(http.StatusBadGateway, "FakeSIP 读取配置失败: %v", err)
		}
		cfg.Enabled = true
		if wan != "" {
			cfg.Interfaces = []string{wan}
		}
		switch {
		case preset.Inbound == "1" && preset.Outbound == "1":
			cfg.Direction = "both"
		case preset.Inbound == "1":
			cfg.Direction = "inbound"
		case preset.Outbound == "1":
			cfg.Direction = "outbound"
		default:
			cfg.Direction = "both"
		}
		cfg.IPv4 = preset.IPv4 == "1"
		cfg.IPv6 = preset.IPv6 == "1"
		if !cfg.IPv4 && !cfg.IPv6 {
			cfg.IPv4 = true
		}
		ex := append([]int{}, cfg.ExcludePorts...)
		ex = append(ex, req.ExcludePorts...)
		if req.QuicSplit {
			ex = append(ex, 443)
		}
		cfg.ExcludePorts = uniqueSortedPorts(ex)
		if _, _, err := c.fakesipRequest(ctx, port, http.MethodPut, "/api/config", cfg); err != nil {
			return fail(http.StatusBadGateway, "FakeSIP 保存配置失败: %v", err)
		}
		resp.Steps = append(resp.Steps, fmt.Sprintf("fakesip: PUT config enabled=true iface=%v dir=%s ipv4=%v ipv6=%v exclude_ports=%v",
			cfg.Interfaces, cfg.Direction, cfg.IPv4, cfg.IPv6, cfg.ExcludePorts))
		if req.Autostart != nil {
			v := "0"
			if *req.Autostart {
				v = "1"
			}
			if _, e := run(c.fakesipFn(), "set_auto_start", "enabled="+v); e == nil {
				resp.Steps = append(resp.Steps, "fakesip: set_auto_start enabled="+v)
			}
		}
	} else {
		if _, e := run(c.fakesipFn(), "stop"); e == nil {
			resp.Steps = append(resp.Steps, "fakesip: stop")
		}
		if req.Autostart != nil && !*req.Autostart {
			_, _ = run(c.fakesipFn(), "set_auto_start", "enabled=0")
			resp.Steps = append(resp.Steps, "fakesip: set_auto_start enabled=0")
		}
	}

	// ---- QUIC 两条腿分流 ----
	if req.QuicSplit {
		if proto != nil && proto.DataPlane != nil {
			cur := proto.DataPlane.Config()
			cur.QUIC.Enabled = true
			cur.QUIC.Block = true
			cur.QUIC.Intercept = false
			if err := proto.DataPlane.SetConfig(cur); err != nil {
				resp.Warnings = append(resp.Warnings, "NetLoom QUIC 策略保存失败: "+err.Error())
			} else {
				resp.Steps = append(resp.Steps, "netloom: quic enabled+block（UDP/443 交 NetLoom 降级 TCP/TLS）")
				if !cur.Enabled || cur.UDPListen == "" {
					resp.Warnings = append(resp.Warnings, "NetLoom 数据面 UDP 监听/引流未启用：仅设置 QUIC 策略不会实际丢包，需按 go/docs/protocol-platform.md §10 把 UDP/443 引到 udpListen")
				}
			}
		} else {
			resp.Warnings = append(resp.Warnings, "NetLoom 数据面不可用，未设置 QUIC block；FakeSIP 已排除 UDP/443")
		}
	}

	st := c.buildStatus(ctx, proto)
	resp.Status = &st
	resp.Warnings = append(resp.Warnings, st.Warnings...)
	resp.OK = true
	return resp, http.StatusOK
}

type camoCheck struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Level  string `json:"level"`
	Detail string `json:"detail"`
}

type camoVerifyResp struct {
	OK     bool        `json:"ok"`
	Checks []camoCheck `json:"checks"`
	Status *camoStatus `json:"status"`
}

func numField(m map[string]any, key string) float64 {
	if m == nil {
		return 0
	}
	if v, ok := m[key].(float64); ok {
		return v
	}
	return 0
}

func boolField(m map[string]any, key string) (bool, bool) {
	if m == nil {
		return false, false
	}
	v, ok := m[key].(bool)
	return v, ok
}

func (c *CamoService) verify(ctx context.Context, proto *protocol.Manager) camoVerifyResp {
	st := c.buildStatus(ctx, proto)
	checks := []camoCheck{}
	add := func(id, name string, ok bool, level, detail string) {
		checks = append(checks, camoCheck{ID: id, Name: name, OK: ok, Level: level, Detail: detail})
	}

	// 1) WAN 接口
	add("wan_iface", "默认路由 WAN 接口解析", st.WANInterface != "", "required",
		func() string {
			if st.WANInterface == "" {
				return "未解析到默认路由接口（/proc/net/route）"
			}
			return st.WANInterface
		}())

	// 2) FakeHTTP（TCP 腿）
	fhRun := numField(st.Fakehttp, "status") == 1
	add("fakehttp_available", "FakeHTTP 插件可用", st.Fakehttp != nil && st.Fakehttp["available"] == true, "required", errDetail(st.Fakehttp))
	add("fakehttp_running", "FakeHTTP 进程运行中", fhRun, "required", fmt.Sprintf("status=%v pid=%v host=%v", st.Fakehttp["status"], st.Fakehttp["pid"], st.Fakehttp["host"]))
	rules, _ := st.Fakehttp["rules"].(string)
	add("fakehttp_nft_rules", "FakeHTTP nft 规则已装载", strings.Contains(rules, "fakehttp") || strings.Contains(rules, "queue"), "required",
		truncateDetail(rules))
	fhIface, _ := st.Fakehttp["iface"].(string)
	add("fakehttp_iface", "FakeHTTP 作用在 WAN 接口", fhIface == "" || st.WANInterface == "" || fhIface == st.WANInterface, "required",
		fmt.Sprintf("configured=%q wan=%q（留空=跟随默认路由）", fhIface, st.WANInterface))

	// 3) FakeSIP（UDP 腿）
	fsRun := numField(st.Fakesip, "status") == 1
	detail, _ := st.Fakesip["detail"].(map[string]any)
	add("fakesip_available", "FakeSIP 插件可用", st.Fakesip != nil && st.Fakesip["available"] == true, "required", errDetail(st.Fakesip))
	add("fakesip_running", "FakeSIP 进程运行中", fsRun, "required", fmt.Sprintf("status=%v pid=%v version=%v", st.Fakesip["status"], st.Fakesip["pid"], st.Fakesip["version"]))
	engEnabled, _ := boolField(detail, "enabled")
	add("fakesip_enabled", "FakeSIP 注入开关已启用", engEnabled, "required", fmt.Sprintf("enabled=%v running=%v", detail["enabled"], detail["running"]))
	injected := numField(detail, "injected")
	add("fakesip_injected", "FakeSIP 已有注入计数", injected > 0, "required", fmt.Sprintf("injected=%.0f packets_seen=%.0f udp_packets=%.0f", injected, numField(detail, "packets_seen"), numField(detail, "udp_packets")))
	if st.FakesipCfg != nil {
		ifaceOK := false
		for _, it := range st.FakesipCfg.Interfaces {
			if it == "all" || it == st.WANInterface {
				ifaceOK = true
			}
		}
		add("fakesip_iface", "FakeSIP 作用接口覆盖 WAN", ifaceOK, "required", fmt.Sprintf("interfaces=%v wan=%q", st.FakesipCfg.Interfaces, st.WANInterface))
		has443 := false
		for _, p := range st.FakesipCfg.ExcludePorts {
			if p == 443 {
				has443 = true
			}
		}
		add("fakesip_quic_split", "FakeSIP 已排除 UDP/443（QUIC 分流）", has443, "optional", fmt.Sprintf("exclude_ports=%v（quic_split 模式应含 443）", st.FakesipCfg.ExcludePorts))
	} else {
		add("fakesip_iface", "FakeSIP 作用接口覆盖 WAN", false, "required", "FakeSIP 未运行或配置不可读")
	}
	// 4) NetLoom QUIC
	if st.Quic != nil {
		qe, qb := quicPolicyFlags(st.Quic["config"])
		add("netloom_quic_block", "NetLoom QUIC 降级策略可用", qe && qb, "optional",
			fmt.Sprintf("quic.enabled=%v block=%v dataplaneEnabled=%v udpListen=%v", qe, qb, st.Quic["dataplaneEnabled"], st.Quic["udpListen"]))
	}
	// 5) 端口暴露面（信息级）
	add("no_new_listeners", "无新增监听端口 / 不暴露 WAN", true, "info", st.Exposure)

	ok := true
	for _, ck := range checks {
		if ck.Level == "required" && !ck.OK {
			ok = false
		}
	}
	return camoVerifyResp{OK: ok, Checks: checks, Status: &st}
}

// quicPolicyFlags 兼容 protocol.QUICPolicy 结构体（进程内直接调用 verify）与
// 反序列化后的 map（测试/JSON 场景），避免类型断言失败导致误判 FAIL。
func quicPolicyFlags(v any) (enabled, block bool) {
	switch q := v.(type) {
	case protocol.QUICPolicy:
		return q.Enabled, q.Block
	case map[string]any:
		e, _ := boolField(q, "enabled")
		b, _ := boolField(q, "block")
		return e, b
	}
	return false, false
}

func errDetail(m map[string]any) string {
	if m == nil {
		return "无数据"
	}
	if s, ok := m["error"].(string); ok && s != "" {
		return s
	}
	return "ok"
}

func truncateDetail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 600 {
		return s[:600] + "…"
	}
	if s == "" {
		return "（空：未运行或未取到 nft 规则）"
	}
	return s
}

func writeCamoJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (c *CamoService) statusHandler(proto *protocol.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeCamoJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		st := c.buildStatus(r.Context(), proto)
		writeCamoJSON(w, http.StatusOK, st)
	}
}

func (c *CamoService) applyHandler(proto *protocol.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeCamoJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writeCamoJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var req camoApplyReq
		if err := json.Unmarshal(body, &req); err != nil {
			writeCamoJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体 JSON 非法: " + err.Error()})
			return
		}
		resp, code := c.apply(r.Context(), req, proto)
		writeCamoJSON(w, code, resp)
	}
}

func (c *CamoService) verifyHandler(proto *protocol.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost && r.Method != http.MethodGet {
			writeCamoJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
			return
		}
		writeCamoJSON(w, http.StatusOK, c.verify(r.Context(), proto))
	}
}
