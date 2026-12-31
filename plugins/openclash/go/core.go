package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"
)

// Core 管理 Mihomo(Clash.Meta) 子进程。
// 关键: -ext-ctl 与 -secret 用命令行覆盖配置文件, 这样用户改配置也不会让
// 控制面与 RESTful API 失联(否则代理指向端口会静默失效)。
type Core struct {
	Bin        string
	DataDir    string
	ConfigPath string
	CorePort   int
	CtrlAddr   string
	Secret     string
	Log        *log.Logger

	mu      sync.Mutex
	cfgMu   sync.RWMutex
	cmd     *exec.Cmd
	logFile *os.File
	started time.Time

	// pid 当前 mihomo 子进程号(0=没在跑)。单独用原子量存, 是为了让
	// 孤儿清理(ReapOrphanCores)不必等 Start/Stop 持有的那把大锁。
	pid atomic.Int64

	// ConfigSummary 缓存: 大配置(6.5MB/10万行)全量解析极贵, 按 (mtime,size) 复用
	summaryCache map[string]any
	summaryMtime time.Time
	summarySize  int64
}

func NewCore(bin, dataDir string, port int, logger *log.Logger) *Core {
	return &Core{
		Bin:        bin,
		DataDir:    dataDir,
		ConfigPath: filepath.Join(dataDir, "config.yaml"),
		CorePort:   port,
		CtrlAddr:   fmt.Sprintf("127.0.0.1:%d", port),
		Log:        logger,
	}
}

func randSecret() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("oc%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// [v1.0.32] selfRoutingMark 是 mihomo 给自身上游连接打的 SO_MARK。
// 必须与 script/self_proxy.sh 的 MARK 常量一致, 否则 OUTPUT 链的 emark 排除规则
// 匹配不到, 设备自身连接被 REDIRECT 劫回 redir-port 形成回环风暴。
const selfRoutingMark = 2333

// injectRoutingMarkYAML 仅在缺失时补 routing-mark, 用户自定义值一律保留。
func injectRoutingMarkYAML(m map[string]any) bool {
	if _, ok := m["routing-mark"]; ok {
		return false
	}
	m["routing-mark"] = selfRoutingMark
	return true
}

func defaultConfig(port int, secret, authLine string) string {
	return defaultConfigWithBind(port, secret, authLine, lanBindIP())
}

func defaultConfigWithBind(port int, secret, authLine, bindIP string) string {
	if strings.TrimSpace(bindIP) == "" {
		bindIP = "127.0.0.1"
	}
	return fmt.Sprintf(`# OpenClash 默认配置 · 由引擎首次启动生成, 可在本插件「配置」页修改
mixed-port: 7890
socks-port: 7891
redir-port: 7892
allow-lan: true
# [v1.0.34.18] 只绑 lan1 真实内网 IP(与 plugin_lan_bind.sh 的 lan_bind_addr 同口径),
# 绝不写 '*' / 0.0.0.0: 通配会把 7890/7891/7892/7874 暴露到 WAN 口。
bind-address: %s
mode: rule
log-level: info
ipv6: false
# [v1.0.32] 设备自身流量代理(B)依赖 mihomo 给自己的上游连接打 SO_MARK,
# 供 nat OUTPUT 链用 -m emark 排除, 否则设备自身连接被 REDIRECT 劫回形成回环。
routing-mark: %d
unified-delay: true
tcp-concurrent: true
find-process-mode: strict
external-controller: 127.0.0.1:%d
secret: %s
authentication:
  - "%s"
skip-auth-prefixes:
  - 127.0.0.1/8
  - ::1/128
profile:
  store-selected: true
  store-fake-ip: false
dns:
  enable: true
  enhanced-mode: fake-ip
  fake-ip-range: 198.18.0.1/16
  listen: %s:7874
  default-nameserver:
    - 223.5.5.5
    - 119.29.29.29
  proxy-server-nameserver:
    - 223.5.5.5
    - 119.29.29.29
  fake-ip-filter:
    - "*.lan"
    - "*.local"
    - localhost
    - +.msftconnecttest.com
    - +.msftncsi.com
  nameserver:
    - 223.5.5.5
    - 119.29.29.29
sniffer:
  enable: true
  sniff:
    TLS:
      ports: [443]
    HTTP:
      ports: [80, 8080-8880]
proxies: []
rules:
  - MATCH,DIRECT
`, bindIP, selfRoutingMark, port, secret, authLine, bindIP)
}

// EnsureConfig 保证 config.yaml 存在且 secret 已固定(重启不变)。
func (c *Core) EnsureConfig() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ensureConfigLocked()
}

func (c *Core) ensureConfigLocked() error {
	// [v1.0.27] 代理端口认证凭据由插件管理, 升级后首次启动即注入已有 config.yaml。
	cred, err := EnsureProxyAuth(c)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(c.ConfigPath)
	if os.IsNotExist(err) {
		secret := randSecret()
		c.setSecret(secret)
		return os.WriteFile(c.ConfigPath, []byte(defaultConfig(c.CorePort, secret, proxyAuthLine(cred))), 0o644)
	}
	if err != nil {
		return err
	}
	// [v1.0.34.13] 快路径: 引擎要注入的三项(secret / 代理认证 / routing-mark)
	// 已经就位 → 不解析整份配置、不改写文件。真机 config.yaml 6MB/10 万条规则,
	// yaml.Unmarshal+Marshal 的峰值内存是文件体积的十几倍, 路由器上会被内核
	// OOM killer 强杀(SIGKILL, 无日志), 这正是「引擎启动后莫名退出」的头号嫌疑。
	// [v1.0.34.18] 快路径同时要求监听地址已绑定 lan1 IP(bind-address 与
	// dns.listen 主机), 老配置里 bind-address: '*' / 0.0.0.0:7874 会走一次
	// 整份解析改成 lan1 IP, 之后稳态仍走快路径。
	bindIP := lanBindIP()
	if s, ok := configHasRequired(b, cred); ok && lanBindSatisfied(b, bindIP) {
		c.setSecret(s)
		return nil
	}
	if c.Log != nil {
		c.Log.Printf("config 缺注入项或监听地址未绑 lan1(%s), 走整份解析路径 (%s)", bindIP, memWatermark())
	}
	var m map[string]any
	if err := yaml.Unmarshal(b, &m); err != nil {
		return fmt.Errorf("config.yaml 解析失败: %w", err)
	}
	if m == nil {
		m = map[string]any{}
	}
	s, _ := m["secret"].(string)
	changed := false
	if s == "" {
		s = randSecret()
		m["secret"] = s
		changed = true
	}
	if injectionForYAML(m, cred) {
		changed = true
	}
	// [v1.0.32] 设备自身流量代理(B)需要 mihomo 给自身上游连接打 SO_MARK。
	// 已有 config.yaml 首次生成时没有这一项, 升级后在此幂等补齐(用户自定义值不覆盖)。
	if injectRoutingMarkYAML(m) {
		changed = true
	}
	// [v1.0.34.18] 监听地址固定为 lan1 真实 IP, 不再监听 0.0.0.0(含 WAN)。
	if enforceLanBindYAML(m, bindIP) {
		changed = true
	}
	if changed {
		out, err := yaml.Marshal(m)
		if err != nil {
			return err
		}
		if err := os.WriteFile(c.ConfigPath, out, 0o644); err != nil {
			return err
		}
	}
	c.setSecret(s)
	return nil
}

func (c *Core) setSecret(s string) {
	c.cfgMu.Lock()
	c.Secret = s
	c.cfgMu.Unlock()
}

func (c *Core) BearerSecret() string {
	c.cfgMu.RLock()
	defer c.cfgMu.RUnlock()
	return c.Secret
}

// TestConfigText 用内核 -t 实跑校验(不是自己猜 YAML), 返回内核输出。
func (c *Core) TestConfigText(text string) (string, error) {
	tmp := filepath.Join(c.DataDir, fmt.Sprintf(".config_test_%d.yaml", time.Now().UnixNano()))
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return "", err
	}
	defer os.Remove(tmp)
	return c.testFile(tmp)
}

// [v1.0.30] 大配置(约 5.7MB / 10 万条规则)的 -t 与 PUT /configs 都远超 25s/8s,
// 按配置体量放宽, 避免超时误判失败后触发 Restart 雪崩。
func (c *Core) configTimeout(path string) time.Duration {
	if fi, err := os.Stat(path); err == nil && fi.Size() > 1<<20 {
		return 90 * time.Second
	}
	return 25 * time.Second
}

func (c *Core) testFile(path string) (string, error) {
	timeout := c.configTimeout(path)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Bin, "-t", "-d", c.DataDir, "-f", path)
	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(out))
	if ctx.Err() == context.DeadlineExceeded {
		return s, fmt.Errorf("配置校验超时(%s)", timeout)
	}
	if err != nil {
		return s, fmt.Errorf("配置校验失败: %w", err)
	}
	return s, nil
}

// Start 启动内核并等 RESTful API 真正就绪。
func (c *Core) Start() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureConfigLocked(); err != nil {
		return err
	}
	if c.isRunningLocked() {
		return nil
	}
	if out, err := c.testFile(c.ConfigPath); err != nil {
		return fmt.Errorf("%v\n%s", err, out)
	}
	// [v1.0.34.17] 清掉上一次被强杀(SIGKILL)遗留的 mihomo 孤儿。
	// 引擎被打死时不会走 stopLocked, 子进程会被孤儿化继续跑(真机一次事故攒到
	// 12 个, 每个约 60MB RSS), 白白吃掉设备内存还可能抢占 9090 控制端口。
	if killed := killOrphanCores(c.Bin, c.DataDir, 0); len(killed) > 0 {
		c.Log.Printf("清理上次遗留的 mihomo 孤儿进程 %v", killed)
	}
	lf, err := os.OpenFile(filepath.Join(c.DataDir, "logs", "core.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	// -ext-ctl/-secret 覆盖配置, 保证控制面地址恒定
	cmd := exec.Command(c.Bin, "-d", c.DataDir, "-f", c.ConfigPath,
		"-ext-ctl", c.CtrlAddr, "-secret", c.Secret)
	cmd.Stdout = lf
	cmd.Stderr = lf
	if err := cmd.Start(); err != nil {
		lf.Close()
		return fmt.Errorf("启动内核失败: %w", err)
	}
	c.cmd = cmd
	c.logFile = lf
	c.started = time.Now()
	c.pid.Store(int64(cmd.Process.Pid))
	c.Log.Printf("mihomo pid=%d ctrl=%s", cmd.Process.Pid, c.CtrlAddr)

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if _, _, err := c.clashReq("GET", "/version", nil, 2*time.Second); err == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	tail := c.logTailLocked(30)
	_ = c.stopLocked()
	return fmt.Errorf("内核已起但 RESTful API 15s 未就绪, 日志尾部:\n%s", tail)
}

func (c *Core) isRunningLocked() bool {
	if c.cmd == nil || c.cmd.Process == nil {
		return false
	}
	if c.cmd.ProcessState != nil {
		return false
	}
	return c.cmd.Process.Signal(syscall.Signal(0)) == nil
}

func (c *Core) Running() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.isRunningLocked()
}

func (c *Core) StartedAt() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.started
}

func (c *Core) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.stopLocked()
}

func (c *Core) stopLocked() error {
	if c.cmd == nil {
		return nil
	}
	if c.cmd.ProcessState == nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Signal(syscall.SIGTERM)
		done := make(chan struct{})
		go func() { _ = c.cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = c.cmd.Process.Kill()
			<-done
		}
	}
	if c.logFile != nil {
		_ = c.logFile.Close()
		c.logFile = nil
	}
	c.pid.Store(0)
	c.cmd = nil
	return nil
}

// ReapOrphanCores 清掉不属于当前内核的同数据目录 mihomo 进程。
// 引擎被 SIGKILL 时内核子进程会变成孤儿继续跑, 这里定期收一次。
func (c *Core) ReapOrphanCores() []int {
	killed := killOrphanCores(c.Bin, c.DataDir, int(c.pid.Load()))
	if len(killed) > 0 {
		c.Log.Printf("清理 mihomo 孤儿进程 %v", killed)
	}
	return killed
}

func (c *Core) Restart() error {
	c.Stop()
	return c.Start()
}

// Reload 热重载配置文件(PUT /configs)。
// [v1.0.30] 两处关键修复:
//   - 超时按配置体量放宽: 5.7MB / 10 万条规则的重载常超 8s, 旧 8s 会误判失败;
//   - 失败不再 Restart(Stop+Start): 那会撤掉透明规则、重建 wan-guard 并再全量
//     加载一次配置, 是「热载后长时间无响应」的放大器。仅引擎没跑时才拉起。
//
// ReloadError 区分「mihomo 明确拒绝配置」与「超时/网络瞬态故障」。
// 后者服务端可能已经加载成功, 不能据此回滚磁盘与用户的自定义规则。
type ReloadError struct {
	Rejected bool
	Detail   string
}

func (e *ReloadError) Error() string { return e.Detail }

func (c *Core) Reload() error {
	body, _ := json.Marshal(map[string]string{"path": c.ConfigPath})
	timeout := c.configTimeout(c.ConfigPath)
	b, code, err := c.clashReq("PUT", "/configs?force=true", bytes.NewReader(body), timeout)
	if err == nil && code >= 200 && code < 300 {
		return nil
	}
	if !c.Running() {
		return c.Start()
	}
	return &ReloadError{
		Rejected: err == nil && code >= 400 && code < 500,
		Detail: fmt.Sprintf("热重载失败(code=%d, timeout=%s, err=%v): %s",
			code, timeout, err, strings.TrimSpace(string(b))),
	}
}

// SaveConfig 落盘 -> 热重载(唯一一次全量校验) -> 失败回滚磁盘。
// [v1.0.30] 对 5.7MB / 10 万条规则, 旧实现每次保存都要跑一遍 mihomo -t 再
// PUT /configs, 两次全量解析; 引擎在跑时改由 PUT /configs 一次校验+加载,
// 失败回滚 .bak, 保证磁盘与运行配置一致, 且不触发 Restart。
func (c *Core) SaveConfig(text string, reload bool) error {
	// [v1.0.27] 任何配置保存/重建路径都不得丢掉代理认证。
	if cred, err := EnsureProxyAuth(c); err == nil {
		var m map[string]any
		if yaml.Unmarshal([]byte(text), &m) == nil && m != nil {
			changed := injectionForYAML(m, cred)
			// [v1.0.34.18] 无论来自原始文本还是面板 PATCH, 监听地址都强制收敛到 lan1 IP。
			if enforceLanBindYAML(m, lanBindIP()) {
				changed = true
			}
			if changed {
				if merged, e := yaml.Marshal(m); e == nil {
					text = string(merged)
				}
			}
		}
	}
	// 幂等短路: 内容没变就不校验、不写盘、不热载(连点「应用」不再放大)。
	if cur, err := os.ReadFile(c.ConfigPath); err == nil && string(cur) == text {
		return nil
	}
	// 引擎未运行时 PUT /configs 不可用, 仍用 mihomo -t 预校验防写坏配置。
	if !c.Running() {
		if out, err := c.TestConfigText(text); err != nil {
			return fmt.Errorf("%v\n%s", err, out)
		}
	}
	old, _ := os.ReadFile(c.ConfigPath)
	if old != nil {
		_ = os.WriteFile(c.ConfigPath+".bak", old, 0o644)
	}
	if err := os.WriteFile(c.ConfigPath, []byte(text), 0o644); err != nil {
		return err
	}
	if reload {
		if err := c.Reload(); err != nil {
			var re *ReloadError
			if errors.As(err, &re) && re.Rejected {
				// 仅配置被 mihomo 明确判为非法时才回滚磁盘。
				if old != nil {
					_ = os.WriteFile(c.ConfigPath, old, 0o644)
				}
				return fmt.Errorf("配置非法已回滚: %w", err)
			}
			// 超时/网络瞬态: 磁盘新配置保留, 运行态可能已生效; 绝不抹掉用户改动。
			return fmt.Errorf("配置已落盘但热载未确认(运行态可能已生效): %w", err)
		}
	}
	return nil
}

// clashReq 调 Mihomo RESTful API, 自动带 Bearer。
func (c *Core) clashReq(method, path string, body io.Reader, timeout time.Duration) ([]byte, int, error) {
	c.cfgMu.RLock()
	addr, secret := c.CtrlAddr, c.Secret
	c.cfgMu.RUnlock()
	url := "http://" + addr + path
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return nil, 0, err
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	cl := &http.Client{Timeout: timeout}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return b, resp.StatusCode, nil
}

func (c *Core) CoreVersion() string {
	b, code, err := c.clashReq("GET", "/version", nil, 3*time.Second)
	if err != nil || code != 200 {
		return ""
	}
	var v struct {
		Version string `json:"version"`
		Meta    bool   `json:"meta"`
	}
	if json.Unmarshal(b, &v) == nil && v.Version != "" {
		return v.Version
	}
	return strings.TrimSpace(string(b))
}

func (c *Core) logTailLocked(n int) string {
	// [v1.0.34.17] 同样改成只读文件尾部(旧实现 ReadFile 整个 core.log)。
	txt, _, err := tailFileLines(filepath.Join(c.DataDir, "logs", "core.log"), n)
	if err != nil {
		return ""
	}
	return txt
}

func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// ConfigSummary 给管理页概览用(只读)。
// [perf] 真机大配置(6.5MB/10万行 rules)每次全量 ReadFile+yaml.Unmarshal 极贵;
// /api/status 被轮询时 CPU 持续高(admin 2026-12-10「加载几万条规则卡死」实为此处,
// 并非 mihomo 内核)。按 (mtime,size) 缓存: 配置未变直接复用, 仅变更时才重新解析。
func (c *Core) ConfigSummary() map[string]any {
	fi, serr := os.Stat(c.ConfigPath)
	if serr != nil {
		return map[string]any{}
	}
	mtime, size := fi.ModTime(), fi.Size()
	c.cfgMu.RLock()
	if c.summaryCache != nil && c.summaryMtime.Equal(mtime) && c.summarySize == size {
		out := c.summaryCache
		c.cfgMu.RUnlock()
		return out
	}
	c.cfgMu.RUnlock()

	b, err := os.ReadFile(c.ConfigPath)
	if err != nil {
		return map[string]any{}
	}
	var m map[string]any
	if yaml.Unmarshal(b, &m) != nil || m == nil {
		return map[string]any{}
	}
	count := func(k string) int {
		if v, ok := m[k].([]any); ok {
			return len(v)
		}
		return 0
	}
	groups := []string{}
	if v, ok := m["proxy-groups"].([]any); ok {
		for _, g := range v {
			if gm, ok := g.(map[string]any); ok {
				if n, ok := gm["name"].(string); ok {
					groups = append(groups, n)
				}
			}
		}
	}
	out := map[string]any{
		"mode":           m["mode"],
		"log_level":      m["log-level"],
		"mixed_port":     m["mixed-port"],
		"socks_port":     m["socks-port"],
		"redir_port":     m["redir-port"],
		"allow_lan":      m["allow-lan"],
		"proxies":        count("proxies"),
		"proxy_groups":   count("proxy-groups"),
		"group_names":    groups,
		"rules":          count("rules"),
		"dns_enable":     nestedBool(m, "dns", "enable"),
		"sniffer_enable": nestedBool(m, "sniffer", "enable"),
		"tun_enable":     nestedBool(m, "tun", "enable"),
		"external_ctrl":  m["external-controller"],
	}
	c.cfgMu.Lock()
	c.summaryCache = out
	c.summaryMtime = mtime
	c.summarySize = size
	c.cfgMu.Unlock()
	return out
}

func nestedBool(m map[string]any, key, sub string) bool {
	if v, ok := m[key].(map[string]any); ok {
		b, _ := v[sub].(bool)
		return b
	}
	return false
}
