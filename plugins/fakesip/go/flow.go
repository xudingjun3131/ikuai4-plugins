package main

// 流表：替代上游 nftables 的 `ct packets 1-5` / iptables connbytes 1:5。
// iKuai 固件缺 libxt_connbytes.so，所以把「每条流前 N 个包」放到用户态。

import (
	"fmt"
	"sync"
	"time"
)

type flowKey struct {
	version      int
	ifindex      int
	srcHi, srcLo uint64
	dstHi, dstLo uint64
	sport, dport uint16
}

type flowEntry struct {
	count int
	seen  time.Time
}

type FlowTable struct {
	mu      sync.Mutex
	max     int
	ttl     time.Duration
	entries map[flowKey]*flowEntry
}

func NewFlowTable(max int) *FlowTable {
	return &FlowTable{max: max, ttl: 5 * time.Minute, entries: make(map[flowKey]*flowEntry)}
}

func ipKey(ip []byte) (uint64, uint64) {
	var hi, lo uint64
	for i := 0; i < 8 && i < len(ip); i++ {
		hi = hi<<8 | uint64(ip[i])
	}
	for i := 8; i < 16 && i < len(ip); i++ {
		lo = lo<<8 | uint64(ip[i])
	}
	return hi, lo
}

func (k *flowKey) from(p *Packet) {
	k.version = p.Version
	k.ifindex = p.IfIndex
	k.srcHi, k.srcLo = ipKey(p.SrcIP)
	k.dstHi, k.dstLo = ipKey(p.DstIP)
	k.sport, k.dport = p.SrcPort, p.DstPort
}

// Allow 返回该包是否应触发注入（每流前 max 个包）。
// key 按「双向归一化」：同一条连接的两个方向算同一条流。
func (t *FlowTable) Allow(p *Packet) bool {
	var k flowKey
	k.from(p)
	// 归一化：字典序小的地址/端口放前面
	if k.srcHi > k.dstHi || (k.srcHi == k.dstHi && k.srcLo > k.dstLo) ||
		(k.srcHi == k.dstHi && k.srcLo == k.dstLo && k.sport > k.dport) {
		k.srcHi, k.dstHi = k.dstHi, k.srcHi
		k.srcLo, k.dstLo = k.dstLo, k.srcLo
		k.sport, k.dport = k.dport, k.sport
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.entries[k]
	if !ok {
		t.entries[k] = &flowEntry{count: 1, seen: time.Now()}
		return true
	}
	e.count++
	e.seen = time.Now()
	return e.count <= t.max
}

func (t *FlowTable) Len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.entries)
}

func (t *FlowTable) GC() {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	for k, e := range t.entries {
		if now.Sub(e.seen) > t.ttl {
			delete(t.entries, k)
		}
	}
}

func (t *FlowTable) String() string {
	return fmt.Sprintf("flows=%d max_per_flow=%d", t.Len(), t.max)
}
