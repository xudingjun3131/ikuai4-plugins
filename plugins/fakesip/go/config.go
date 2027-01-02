package main

// Config: 与上游 FakeSIP 命令行参数一一对应（见分析文档 §3）。
// 落盘为 JSON，位于插件数据目录；保存后引擎热重载，不重启进程。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	Enabled     bool     `json:"enabled"`
	Interfaces  []string `json:"interfaces"` // 空 或 ["all"] = 全部接口
	Direction   string   `json:"direction"`  // both / inbound / outbound
	IPv4        bool     `json:"ipv4"`
	IPv6        bool     `json:"ipv6"`
	TTL         int      `json:"ttl"`          // 伪造包 TTL，默认 3（第 3 跳即过期）
	Repeat      int      `json:"repeat"`       // 每个触发包注入几份，默认 2
	MaxPackets  int      `json:"max_packets"`  // 每条流前 N 个包才注入，默认 5（对齐 ct packets 1-5）
	SIPURI      string   `json:"sip_uri"`      // 空 = 随机 sip:user@203.0.113.x
	PayloadFile string   `json:"payload_file"` // 非空 = 用文件二进制当 UDP payload（对齐 -b）
	LogLevel    string   `json:"log_level"`    // info / debug
	// [quic-split 1.0.7.8] 源或目的端口命中此列表的 UDP 流不注入。
	// 典型用法 exclude_ports=[443]：UDP/443(QUIC) 交给 NetLoom 的 QUIC block 逼回 TCP/TLS，
	// 其余 UDP 仍由 FakeSIP 伪装成 SIP，实现两条腿分流。
	ExcludePorts []int `json:"exclude_ports"`
}

func DefaultConfig() Config {
	return Config{
		Enabled:    false,
		Interfaces: []string{"all"},
		Direction:  "both",
		IPv4:       true,
		IPv6:       true,
		TTL:        3,
		Repeat:     2,
		MaxPackets: 5,
		LogLevel:   "info",
	}
}

func (c *Config) Validate() error {
	switch c.Direction {
	case "both", "inbound", "outbound":
	default:
		return fmt.Errorf("direction 必须是 both/inbound/outbound, 得到 %q", c.Direction)
	}
	if !c.IPv4 && !c.IPv6 {
		return fmt.Errorf("ipv4 与 ipv6 不能同时关闭")
	}
	if c.TTL < 1 || c.TTL > 255 {
		return fmt.Errorf("ttl 必须在 1..255, 得到 %d", c.TTL)
	}
	if c.Repeat < 1 || c.Repeat > 10 {
		return fmt.Errorf("repeat 必须在 1..10, 得到 %d", c.Repeat)
	}
	if c.MaxPackets < 1 || c.MaxPackets > 100 {
		return fmt.Errorf("max_packets 必须在 1..100, 得到 %d", c.MaxPackets)
	}
	if c.SIPURI != "" && !strings.HasPrefix(c.SIPURI, "sip:") {
		return fmt.Errorf("sip_uri 必须以 sip: 开头（上游 -u 同约束）")
	}
	if c.LogLevel != "info" && c.LogLevel != "debug" {
		c.LogLevel = "info"
	}
	for i := range c.Interfaces {
		c.Interfaces[i] = strings.TrimSpace(c.Interfaces[i])
	}
	for _, p := range c.ExcludePorts {
		if p < 1 || p > 65535 {
			return fmt.Errorf("exclude_ports 端口必须在 1..65535, 得到 %d", p)
		}
	}
	return nil
}

// PortExcluded 源或目的端口命中排除列表时返回 true。
func (c Config) PortExcluded(sport, dport uint16) bool {
	for _, p := range c.ExcludePorts {
		if p == int(sport) || p == int(dport) {
			return true
		}
	}
	return false
}

func LoadConfig(path string) (Config, error) {
	c := DefaultConfig()
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return c, c.Validate()
		}
		return c, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return c, c.Validate()
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("配置文件 JSON 非法: %w", err)
	}
	return c, c.Validate()
}

func SaveConfig(path string, c Config) error {
	if err := c.Validate(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
