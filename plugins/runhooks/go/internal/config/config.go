// Package config parses CLI flags and holds runtime defaults for proxying.
package config

import (
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

// Default bind addresses (loopback only — security invariant for todo 3).
const (
	DefaultProxyAddr = "127.0.0.1:8080"
	DefaultAPIAddr   = "127.0.0.1:9090"
	DefaultMaxFlows  = 5000
	DefaultMaxBody   = 1 << 20 // 1048576
	DefaultBPMax     = 32
	// [perf-opt P0-a] 环缓冲 body/payload 累计字节上限。默认 128MiB,
	// 防止默认 5000 条 × 2MiB = 9.8GiB 在 1.8GB 设备上 OOM。
	DefaultMaxStoreBytes = 128 << 20
)

// Config is the process runtime configuration (CLI boundary).
type Config struct {
	ProxyAddr       string
	APIAddr         string
	DataDir         string
	MaxFlows        int
	MaxBody         int64
	MaxStoreBytes   int64
	BPMax           int
	BPTimeout       time.Duration
	ScriptTimeout   time.Duration
	ShowVersion     bool
	Turbo           bool
	ReportToken     string
	MCPStdio        bool
	Transparent     bool   // iKuai 插件版: 透明模式(配合 iptables REDIRECT, 无需客户端配代理)
	TransparentAddr string // iKuai 插件版: 透明监听地址(默认同 ProxyAddr; 双监听时必须分开)
	ScopeFile       string // iKuai 插件版: 域名拦截范围配置(domain_mode/domains), SIGHUP 热重载
	DevicesFile     string // iKuai 插件版: 设备身份表 [{ip,mac,name}], 用于条件抓包归属
	APILanAddr      string // iKuai 插件版: LAN 控制 API 监听(lan1:18061), 严格 API Key 门禁(lanKeyAuth)
	MediaAddr       string // iKuai 插件版: 原生虚拟媒体监听(lan1:18063); 空值不监听
}

// Defaults returns loopback-safe defaults (data dir under $HOME/.proxying).
func Defaults() Config {
	return Config{
		ProxyAddr:     DefaultProxyAddr,
		APIAddr:       DefaultAPIAddr,
		DataDir:       defaultDataDir(),
		MaxFlows:      DefaultMaxFlows,
		MaxBody:       DefaultMaxBody,
		MaxStoreBytes: DefaultMaxStoreBytes,
		BPMax:         DefaultBPMax,
		BPTimeout:     60 * time.Second,
		ScriptTimeout: 100 * time.Millisecond,
	}
}

func defaultDataDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ".proxying"
	}
	return filepath.Join(home, ".proxying")
}

// Parse registers flags on fs, parses args, and returns a validated Config.
// args should be os.Args[1:] (or a test slice). Empty args yield Defaults.
func Parse(fs *flag.FlagSet, args []string) (Config, error) {
	if fs == nil {
		fs = flag.NewFlagSet("proxying", flag.ContinueOnError)
	}
	cfg := Defaults()
	fs.StringVar(&cfg.ProxyAddr, "proxy-addr", cfg.ProxyAddr, "MITM proxy listen address")
	fs.StringVar(&cfg.APIAddr, "api-addr", cfg.APIAddr, "control API listen address")
	fs.StringVar(&cfg.DataDir, "data-dir", cfg.DataDir, "data directory (CA, store)")
	fs.IntVar(&cfg.MaxFlows, "max-flows", cfg.MaxFlows, "max in-memory capture flows")
	fs.Int64Var(&cfg.MaxBody, "max-body", cfg.MaxBody, "max captured body bytes per message")
	fs.Int64Var(&cfg.MaxStoreBytes, "max-store-bytes", cfg.MaxStoreBytes, "max total captured body/payload bytes retained in memory (0=unbounded)")
	fs.IntVar(&cfg.BPMax, "bp-max", cfg.BPMax, "max concurrent breakpoints")
	fs.DurationVar(&cfg.BPTimeout, "bp-timeout", cfg.BPTimeout, "breakpoint wait timeout")
	fs.DurationVar(&cfg.ScriptTimeout, "script-timeout", cfg.ScriptTimeout, "script execution timeout")
	fs.BoolVar(&cfg.ShowVersion, "version", false, "print version and exit")
	fs.BoolVar(&cfg.Turbo, "turbo", false, "low-overhead capture (smaller default body/flow caps if still default)")
	fs.StringVar(&cfg.ReportToken, "report-token", "", "optional shared secret for POST /api/report")
	fs.BoolVar(&cfg.MCPStdio, "mcp-stdio", false, "run as MCP server over stdin/stdout ( forego HTTP UI )")
	fs.BoolVar(&cfg.Transparent, "transparent", false, "transparent mode: proxy listener uses SO_ORIGINAL_DST (for iptables REDIRECT)")
	fs.StringVar(&cfg.TransparentAddr, "transparent-addr", "", "transparent listener addr (default: same as -proxy-addr; set separately to run both)")
	fs.StringVar(&cfg.ScopeFile, "scope-file", "", "domain intercept scope config (JSON: domain_mode all_except|only, domains []); SIGHUP reloads")
	fs.StringVar(&cfg.DevicesFile, "devices-file", "", "device identity JSON [{ip,mac,name}] for conditional capture attribution")
	fs.StringVar(&cfg.APILanAddr, "api-lan-addr", "", "extra LAN control API listener (e.g. 192.168.9.1:18061); strictly gated by API key (Authorization: Bearer *** X-API-Key)")
	fs.StringVar(&cfg.MediaAddr, "media-addr", "", "native virtual media listener on a trusted LAN address (empty disables it)")

	if err := fs.Parse(args); err != nil {
		return Config{}, fmt.Errorf("parse flags: %w", err)
	}
	// [sub-scope] 未显式指定 scope 文件时落 data-dir(否则 ScopeStore 的
	// subPath 会退化成 CWD 相对的 ".sub.json", 订阅层写错地方)
	if cfg.ScopeFile == "" {
		cfg.ScopeFile = filepath.Join(cfg.DataDir, "scope.json")
	}
	if cfg.Turbo {
		if cfg.MaxBody == DefaultMaxBody {
			cfg.MaxBody = 64 << 10 // 64KiB
		}
		if cfg.MaxStoreBytes == DefaultMaxStoreBytes {
			cfg.MaxStoreBytes = 32 << 20 // 32MiB
		}
		if cfg.MaxFlows == DefaultMaxFlows {
			cfg.MaxFlows = 1000
		}
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate checks listen addresses are host:port form.
func (c Config) Validate() error {
	if _, _, err := net.SplitHostPort(c.ProxyAddr); err != nil {
		return fmt.Errorf("proxy-addr %q: %w", c.ProxyAddr, err)
	}
	if _, _, err := net.SplitHostPort(c.APIAddr); err != nil {
		return fmt.Errorf("api-addr %q: %w", c.APIAddr, err)
	}
	if c.MediaAddr != "" {
		host, _, err := net.SplitHostPort(c.MediaAddr)
		if err != nil {
			return fmt.Errorf("media-addr %q: %w", c.MediaAddr, err)
		}
		if host == "" || (net.ParseIP(host) != nil && net.ParseIP(host).IsUnspecified()) {
			return fmt.Errorf("media-addr %q must use a specific trusted LAN address", c.MediaAddr)
		}
	}
	if c.MaxFlows < 1 {
		return fmt.Errorf("max-flows must be >= 1")
	}
	if c.MaxBody < 0 {
		return fmt.Errorf("max-body must be >= 0")
	}
	if c.BPMax < 1 {
		return fmt.Errorf("bp-max must be >= 1")
	}
	if c.BPTimeout <= 0 {
		return fmt.Errorf("bp-timeout must be > 0")
	}
	if c.ScriptTimeout <= 0 {
		return fmt.Errorf("script-timeout must be > 0")
	}
	if c.DataDir == "" {
		return fmt.Errorf("data-dir must be non-empty")
	}
	return nil
}

// HostOf returns the host portion of a host:port address.
func HostOf(addr string) (string, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return "", err
	}
	return host, nil
}
