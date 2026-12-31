package main

import (
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// [v1.0.34.18] mihomo 监听地址固定绑定 lan1 真实内网 IP。
//
// 背景: admin 2026-12-10 撤除 WAN/插件 iptables guard, 改成「服务只监听 lan1
// 真实内网 IP, 公网由 admin 自行 NAT/端口转发」。其它插件都把服务 bind 改成
// lan_bind_addr(), 但 openclash 的 mihomo 由 config.yaml 驱动, 模板里一直是
// bind-address: '*' + dns.listen: 0.0.0.0:7874 → 7890/7891/7892/7893/7874 监听
// 0.0.0.0 (含 WAN 口)。旧 PLUGIN_LAN_GUARD 链残留时被挡住看不出, 一旦有插件
// 安装/升级触发 lan_guard_all → lan_guard_del 清理旧链, 端口就重新暴露在 WAN。
//
// 这里与 script/plugin_lan_bind.sh 的 lan_bind_addr() 同口径:
//  ① lan1 逻辑口自身的 IPv4(排除 169.254/127/0/255 开头)
//  ② lan1 是 bridge 而逻辑口取不到时, 遍历 /sys/class/net/<lan>/brif 成员物理网卡,
//     取第一个内网 IPv4(192.168/10/172.16-31)
//  ③ 都取不到才回退 127.0.0.1 兜底, 绝不回退 0.0.0.0 通配(会绑到 WAN/公网)

const defaultDNSListenPort = "7874"

// lanBindIP 可在测试里替换为固定地址, 避免依赖宿主机的 lan1 网卡。
var lanBindIP = resolveLanBindAddr

func lanBindIface() string {
	if v := strings.TrimSpace(os.Getenv("PLUGIN_BIND_LAN")); v != "" {
		return v
	}
	return "lan1"
}

func resolveLanBindAddr() string {
	iface := lanBindIface()
	return pickLanBindAddr(iface,
		func(name string) []net.IP {
			ifi, err := net.InterfaceByName(name)
			if err != nil {
				return nil
			}
			addrs, err := ifi.Addrs()
			if err != nil {
				return nil
			}
			out := make([]net.IP, 0, len(addrs))
			for _, a := range addrs {
				ipnet, ok := a.(*net.IPNet)
				if !ok {
					continue
				}
				if v4 := ipnet.IP.To4(); v4 != nil {
					out = append(out, v4)
				}
			}
			return out
		},
		func(name string) []string {
			ents, err := os.ReadDir(filepath.Join("/sys/class/net", name, "brif"))
			if err != nil {
				return nil
			}
			out := make([]string, 0, len(ents))
			for _, e := range ents {
				out = append(out, e.Name())
			}
			sort.Strings(out)
			return out
		})
}

// pickLanBindAddr 是 lan_bind_addr() 的纯函数版本, lookup/members 便于单测注入。
func pickLanBindAddr(iface string, lookup func(string) []net.IP, members func(string) []string) string {
	// ① lan1 逻辑口自身
	for _, ip := range lookup(iface) {
		if usableLANIPv4(ip) {
			return ip.String()
		}
	}
	// ② bridge 成员网卡的内网 IPv4
	for _, m := range members(iface) {
		for _, ip := range lookup(m) {
			if privateIPv4(ip) {
				return ip.String()
			}
		}
	}
	// ③ 兜底 loopback
	return "127.0.0.1"
}

func usableLANIPv4(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	switch {
	case v4[0] == 0 || v4[0] == 127 || v4[0] == 255:
		return false
	case v4[0] == 169 && v4[1] == 254:
		return false
	}
	return true
}

func privateIPv4(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	if v4[0] == 10 {
		return true
	}
	if v4[0] == 192 && v4[1] == 168 {
		return true
	}
	if v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31 {
		return true
	}
	return false
}

// normalizeDNSListen 把 dns.listen 的主机部分固定为 bindIP, 端口保留原值
// (缺端口/非法时用默认 7874); 例如 0.0.0.0:7874 + 192.168.9.1 -> 192.168.9.1:7874。
func normalizeDNSListen(cur, bindIP string) string {
	if strings.TrimSpace(bindIP) == "" {
		bindIP = "127.0.0.1"
	}
	port := defaultDNSListenPort
	v := strings.TrimSpace(cur)
	if v != "" {
		if h, p, err := net.SplitHostPort(v); err == nil {
			_ = h
			if p != "" {
				port = p
			}
		} else if p := strings.TrimPrefix(v, ":"); p != v && p != "" {
			port = p
		} else if n, err := strconv.Atoi(v); err == nil && n > 0 && n < 65536 {
			port = v
		}
	}
	return net.JoinHostPort(bindIP, port)
}

// enforceLanBindYAML 把配置 map 里的监听地址强制收敛到 bindIP:
//   - 顶层 bind-address: 永远是 bindIP(覆盖 '*' / '0.0.0.0' / 其它地址)
//   - dns.listen: 主机固定为 bindIP, 端口保留(默认 7874)
//
// 返回是否有改动。对已经是目标值的配置是幂等的(返回 false)。
func enforceLanBindYAML(m map[string]any, bindIP string) bool {
	if m == nil {
		return false
	}
	if strings.TrimSpace(bindIP) == "" {
		bindIP = "127.0.0.1"
	}
	changed := false
	if cur, _ := m["bind-address"].(string); cur != bindIP {
		m["bind-address"] = bindIP
		changed = true
	}
	if raw, exists := m["dns"]; exists && raw != nil {
		if d, ok := raw.(map[string]any); ok {
			cur, _ := d["listen"].(string)
			want := normalizeDNSListen(cur, bindIP)
			if cur != want {
				d["listen"] = want
				changed = true
			}
		}
	} else {
		m["dns"] = map[string]any{"listen": normalizeDNSListen("", bindIP)}
		changed = true
	}
	return changed
}

// lanBindSatisfied 文本扫描(configscan 同套解析, 不解析整份 6MB 配置)判定
// config.yaml 的 bind-address 与 dns.listen 主机是否已经固定到 bindIP。
func lanBindSatisfied(text []byte, bindIP string) bool {
	ba, ok := topLevelValue(text, "bind-address")
	if !ok || ba != bindIP {
		return false
	}
	listen, ok := sectionValue(text, "dns", "listen")
	if !ok || listen == "" {
		return false
	}
	return listenHost(listen) == bindIP
}

func listenHost(v string) string {
	v = strings.TrimSpace(v)
	if h, _, err := net.SplitHostPort(v); err == nil {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(v, "[]")
}
