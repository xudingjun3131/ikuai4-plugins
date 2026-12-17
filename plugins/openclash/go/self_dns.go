package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

const selfDNSBeforeName = "self-proxy.dns-before.json"

type selfDNSBefore struct {
	Enable bool   `json:"enable"`
	Mode   string `json:"mode"`
}

// iKuai 原生 ddns.sh 的公网 IP 探测与记录更新端点。它们必须返回真实 IP 并
// 直接访问，不能经 fake-ip/代理出口，否则会把代理节点 IP 写成 DDNS 记录。
var selfDDNSHosts = []string{
	"ns1.dnspod.net",
	"members.3322.org",
	"ddns.oray.com",
	"dnsapi.cn",
	"dns.aliyuncs.com",
	"iam.myhuaweicloud.com",
	"dns.myhuaweicloud.com",
	"api.cloudflare.com",
}

func ensureSelfDDNSFilters(d map[string]any) bool {
	old, _ := d["fake-ip-filter"].([]any)
	seen := make(map[string]bool, len(old)+len(selfDDNSHosts))
	for _, v := range old {
		seen[fmt.Sprint(v)] = true
	}
	changed := false
	for _, host := range selfDDNSHosts {
		if !seen[host] {
			old = append(old, host)
			seen[host] = true
			changed = true
		}
	}
	if changed {
		d["fake-ip-filter"] = old
	}
	return changed
}

func selfDNSBeforePath(a *App) string { return filepath.Join(a.DataDir, selfDNSBeforeName) }

// ensureSelfProxyDNS 只在自身代理确实需要时把 redir-host 切为 fake-ip。
// 原 enable/mode 单独记录，启用失败或用户明确关闭时可恢复，不混入用户订阅文件。
func (a *App) ensureSelfProxyDNS() error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	cfg, err := readConfigMap(a.Core.ConfigPath)
	if err != nil {
		return fmt.Errorf("读取 DNS 配置失败: %w", err)
	}
	d, ok := cfg["dns"].(map[string]any)
	if !ok || d == nil {
		d = map[string]any{}
		cfg["dns"] = d
	}
	enable, _ := d["enable"].(bool)
	mode, _ := d["enhanced-mode"].(string)
	needModeSwitch := !(enable && mode == "fake-ip")
	if needModeSwitch {
		before, _ := json.Marshal(selfDNSBefore{Enable: enable, Mode: mode})
		tmp := selfDNSBeforePath(a) + ".tmp"
		if err := os.WriteFile(tmp, before, 0o600); err != nil {
			return err
		}
		if err := os.Rename(tmp, selfDNSBeforePath(a)); err != nil {
			return err
		}
		d["enable"] = true
		d["enhanced-mode"] = "fake-ip"
	}
	dnsBefore, _ := yaml.Marshal(d)
	sanitizeDNSMap(d, cfg)
	dnsAfter, _ := yaml.Marshal(d)
	changed := string(dnsBefore) != string(dnsAfter)
	if ensureSelfDDNSFilters(d) {
		changed = true
	}
	if !needModeSwitch && !changed {
		return nil
	}
	out, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := a.Core.SaveConfig(string(out), true); err != nil {
		return fmt.Errorf("切换 fake-ip 并热重载失败: %w", err)
	}
	if a.Log != nil {
		if needModeSwitch {
			a.Log.Printf("[self-proxy] DNS 已从 enable=%v mode=%s 切到 fake-ip（关闭/失败可恢复）", enable, mode)
		} else {
			a.Log.Printf("[self-proxy] fake-ip 保持不变，已补齐 DDNS 直连过滤")
		}
	}
	return nil
}

// restoreSelfProxyDNS 只恢复由 ensureSelfProxyDNS 记录的那一次切换。
// 当前配置已被用户改成非 fake-ip 时不覆盖；临时停机不调用这里。
func (a *App) restoreSelfProxyDNS() error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	raw, err := os.ReadFile(selfDNSBeforePath(a))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var before selfDNSBefore
	if err := json.Unmarshal(raw, &before); err != nil {
		return fmt.Errorf("读取原 DNS 模式失败: %w", err)
	}
	cfg, err := readConfigMap(a.Core.ConfigPath)
	if err != nil {
		return err
	}
	d, ok := cfg["dns"].(map[string]any)
	if !ok || d == nil {
		d = map[string]any{}
		cfg["dns"] = d
	}
	mode, _ := d["enhanced-mode"].(string)
	if mode != "fake-ip" {
		return os.Remove(selfDNSBeforePath(a))
	}
	d["enable"] = before.Enable
	if before.Mode == "" {
		delete(d, "enhanced-mode")
	} else {
		d["enhanced-mode"] = before.Mode
	}
	out, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := a.Core.SaveConfig(string(out), true); err != nil {
		return fmt.Errorf("恢复原 DNS 模式失败: %w", err)
	}
	return os.Remove(selfDNSBeforePath(a))
}
