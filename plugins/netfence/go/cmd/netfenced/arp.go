package main

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// arpCache 把 /proc/net/arp 的 IP→MAC 映射做成短 TTL 全量缓存。
// DNS 数据面每个查询都要按客户端 IP 取 MAC 供策略 Subject.MACs 匹配
// (v1.2.0 及之前 ClientMAC 永远为空, MAC 策略对真实流量不生效);
// 不能每查询读一次文件, 10s 重读一次足够跟踪 DHCP 分配与 ARP 老化。
type arpCache struct {
	mu      sync.Mutex
	table   map[string]string
	expires time.Time
	path    string
	ttl     time.Duration
	now     func() time.Time
}

func newARPCache() *arpCache {
	return &arpCache{path: "/proc/net/arp", ttl: 10 * time.Second, now: time.Now}
}

func (c *arpCache) Lookup(ip string) string {
	if ip == "" {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.table == nil || !c.now().Before(c.expires) {
		c.table = readARPTable(c.path)
		c.expires = c.now().Add(c.ttl)
	}
	return c.table[ip]
}

func readARPTable(path string) map[string]string {
	b, err := os.ReadFile(path)
	if err != nil {
		// 无 ARP 表(非 Linux/无权限)时返回空表而不是 nil, 避免每查询重试读文件
		return map[string]string{}
	}
	return parseARPTable(string(b))
}

// parseARPTable 解析 /proc/net/arp 格式:
//
//	IP address       HW type     Flags       HW address            Mask     Device
//	192.168.1.23     0x1         0x2         aa:bb:cc:dd:ee:ff     *        br-lan
//
// 只收 Flags 含 ATF_COM(0x2, 完整表项)且 MAC 非全零的行; 不完整表项的
// 00:00:00:00:00:00 会把真实 MAC 策略匹配带偏。MAC 归一化为大写。
func parseARPTable(s string) map[string]string {
	out := map[string]string{}
	for i, line := range strings.Split(s, "\n") {
		if i == 0 {
			continue // header
		}
		f := strings.Fields(line)
		if len(f) < 6 {
			continue
		}
		flags, err := strconv.ParseUint(strings.TrimPrefix(f[2], "0x"), 16, 32)
		if err != nil || flags&0x2 == 0 {
			continue
		}
		mac := strings.ToUpper(f[3])
		if mac == "00:00:00:00:00:00" || len(mac) != 17 {
			continue
		}
		out[f[0]] = mac
	}
	return out
}
