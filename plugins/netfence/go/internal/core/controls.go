package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Controls 是本版新增的两个「上网行为管理」开关 + 自定义防绕过域名。
// 落在存储卷 controls.json, 升级保留; 默认全关 = 首装不拦截(既有安全默认值)。
//   - safe_search: 强制安全搜索(DNS CNAME 重写)
//   - block_bypass: 封堵加密 DNS / VPN / 代理 / Tor 绕过(引擎 bypass 层)
//   - extra_bypass_domains: 追加到内置防绕过清单的域名(后缀匹配)
type Controls struct {
	SafeSearch         bool     `json:"safe_search"`
	BlockBypass        bool     `json:"block_bypass"`
	ExtraBypassDomains []string `json:"extra_bypass_domains,omitempty"`
}

// ControlsState 是可热替换的只读快照。Reload 时整体替换指针, Decide 无锁读。
type ControlsState struct {
	mu sync.RWMutex
	c  Controls
}

func NewControlsState(c Controls) *ControlsState {
	return &ControlsState{c: c}
}

func (s *ControlsState) Get() Controls {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c := s.c
	c.ExtraBypassDomains = append([]string(nil), s.c.ExtraBypassDomains...)
	return c
}

func (s *ControlsState) Set(c Controls) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.c = c
	s.c.ExtraBypassDomains = append([]string(nil), c.ExtraBypassDomains...)
}

func (s *ControlsState) SafeSearchEnabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.c.SafeSearch
}

func (s *ControlsState) BlockBypassEnabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.c.BlockBypass
}

func validExtraDomain(d string) bool {
	if d == "" || len(d) > 253 {
		return false
	}
	if strings.HasPrefix(d, ".") || strings.HasSuffix(d, ".") || strings.Contains(d, "..") {
		return false
	}
	for _, r := range d {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-') {
			return false
		}
	}
	return true
}

// Normalize 校验并去重自定义域名。非法域名直接报错, 不静默丢弃 —— 避免管理员
// 以为加了一条规则、实际没生效。
func (c Controls) Normalize() (Controls, error) {
	out := c
	out.ExtraBypassDomains = nil
	seen := map[string]bool{}
	for _, raw := range c.ExtraBypassDomains {
		d := normalizeDomain(raw)
		if d == "" {
			continue
		}
		if !validExtraDomain(d) {
			return Controls{}, fmt.Errorf("非法防绕过域名 %q(只允许小写字母/数字/点/连字符)", raw)
		}
		if !seen[d] {
			seen[d] = true
			out.ExtraBypassDomains = append(out.ExtraBypassDomains, d)
		}
	}
	if len(out.ExtraBypassDomains) > 512 {
		return Controls{}, fmt.Errorf("自定义防绕过域名过多(上限 512)")
	}
	return out, nil
}

// LoadControls: 文件缺失 = 全关默认; 存在但非法 = 报错(不静默吞掉)。
func LoadControls(path string) (Controls, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Controls{}, nil
		}
		return Controls{}, err
	}
	var c Controls
	if err := json.Unmarshal(b, &c); err != nil {
		return Controls{}, fmt.Errorf("controls.json 解析失败: %w", err)
	}
	return c.Normalize()
}

// SaveControls 原子落盘(tmp + rename), 避免写一半被 SIGHUP 读到坏 JSON。
func SaveControls(path string, c Controls) error {
	n, err := c.Normalize()
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(n, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
