package main

import (
	"encoding/binary"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ikuai4/netfence/internal/core"
)

func v120query(name string) []byte {
	q := make([]byte, 12)
	binary.BigEndian.PutUint16(q[0:2], 0x1234)
	binary.BigEndian.PutUint16(q[4:6], 1) // QDCOUNT=1
	for _, l := range strings.Split(name, ".") {
		q = append(q, byte(len(l)))
		q = append(q, []byte(l)...)
	}
	q = append(q, 0)
	q = append(q, 0, 1, 0, 1) // QTYPE=A, QCLASS=IN
	return q
}

// v120decodeName 解析无压缩的 CNAME rdata(测试里生成器不会写压缩指针)。
func v120decodeName(b []byte) string {
	var labels []string
	for i := 0; i < len(b); {
		l := int(b[i])
		if l == 0 {
			break
		}
		if l&0xc0 != 0 || i+1+l > len(b) {
			return ""
		}
		labels = append(labels, string(b[i+1:i+1+l]))
		i += 1 + l
	}
	return strings.Join(labels, ".")
}

func v120cnameTarget(msg []byte) (string, bool) {
	if len(msg) < 12 || binary.BigEndian.Uint16(msg[6:8]) != 1 {
		return "", false
	}
	qe := questionEnd(msg)
	if qe < 0 || qe+12 > len(msg) {
		return "", false
	}
	p := qe
	if msg[p] != 0xc0 || msg[p+1] != 0x0c {
		return "", false
	}
	typ := binary.BigEndian.Uint16(msg[p+2 : p+4])
	// DNS Answer 固定段: NAME(2) TYPE(2) CLASS(2) TTL(4) RDLEN(2)
	rdlen := int(binary.BigEndian.Uint16(msg[p+10 : p+12]))
	if typ != 5 || p+12+rdlen > len(msg) {
		return "", false
	}
	return v120decodeName(msg[p+12 : p+12+rdlen]), true
}

func Test_v120_CNAMEResponseWireFormat(t *testing.T) {
	q := v120query("www.google.com")
	r := cnameResponse(q, "forcesafesearch.google.com")
	if len(r) <= len(q) {
		t.Fatalf("CNAME 应答过短: %d", len(r))
	}
	if r[2]&0x80 == 0 {
		t.Error("QR 位未置")
	}
	if r[3]&0x0f != 0 {
		t.Errorf("rcode 应为 NOERROR(0), got %d", r[3]&0x0f)
	}
	if binary.BigEndian.Uint16(r[6:8]) != 1 || binary.BigEndian.Uint16(r[8:10]) != 0 {
		t.Error("ANCOUNT/NSCOUNT 不对")
	}
	// Question 段逐字节保留, 事务 ID 不能被改写
	if binary.BigEndian.Uint16(r[0:2]) != binary.BigEndian.Uint16(q[0:2]) {
		t.Error("事务 ID 被改写")
	}
	target, ok := v120cnameTarget(r)
	if !ok || target != "forcesafesearch.google.com" {
		t.Fatalf("CNAME 目标解析失败: %q ok=%v\n%x", target, ok, r)
	}
}

func Test_v120_CNAMEResponseRejectsBadTarget(t *testing.T) {
	q := v120query("google.com")
	r := cnameResponse(q, "")
	if r == nil || r[3]&0x0f != 2 {
		t.Fatalf("非法目标应回 SERVFAIL, got %x", r)
	}
	if binary.BigEndian.Uint16(r[6:8]) != 0 {
		t.Error("SERVFAIL 不应带 Answer")
	}
	if r := cnameResponse([]byte{1, 2, 3}, "x.com"); r != nil {
		t.Error("超短报文应回 nil")
	}
}

func v120engine(t *testing.T, c core.Controls) (*core.Engine, string) {
	t.Helper()
	dir := t.TempDir()
	if err := core.SaveControls(filepath.Join(dir, "controls.json"), c); err != nil {
		t.Fatal(err)
	}
	e, err := core.NewEngine(core.Config{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	return e, dir
}

// 真 DNS 数据面路径(非仅测内部函数): handleDNS 是 UDP/TCP 共用的裁决入口。
func Test_v120_HandleDNS_SafeSearchOnReturnsCNAME(t *testing.T) {
	eng, _ := v120engine(t, core.Controls{SafeSearch: true})
	from := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 53001}
	q := v120query("www.youtube.com")
	// upstream 给一个必然不可达的地址: 若安全搜索没短路, 这里会走转发并超时
	r := handleDNS(q, "127.0.0.1:1", from, eng, "dns")
	target, ok := v120cnameTarget(r)
	if !ok || target != "restrict.youtube.com" {
		t.Fatalf("安全搜索未在 DNS 数据面生效: target=%q ok=%v", target, ok)
	}
	// 被策略拦截的域名优先, 不能被安全搜索覆盖
	eng2, _ := v120engine(t, core.Controls{SafeSearch: true, BlockBypass: true})
	r2 := handleDNS(v120query("dns.google"), "127.0.0.1:1", from, eng2, "dns")
	if _, ok := v120cnameTarget(r2); ok {
		t.Fatal("被拦截的域名不应返回 CNAME")
	}
	if r2 == nil || binary.BigEndian.Uint16(r2[6:8]) != 0 {
		t.Fatal("被拦截的域名应回空应答(sinkhole)")
	}
}

func Test_v120_HandleDNS_SafeSearchOffForwardsUpstream(t *testing.T) {
	eng, _ := v120engine(t, core.Controls{})
	// 起一个立即回显的假上游, 让 handleDNS 不必等 3s 超时
	up, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	go func() {
		buf := make([]byte, 4096)
		n, a, err := up.ReadFromUDP(buf)
		if err != nil {
			return
		}
		r := append([]byte(nil), buf[:n]...)
		r[2] |= 0x80
		_, _ = up.WriteToUDP(r, a)
	}()
	from := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 53002}
	r := handleDNS(v120query("google.com"), up.LocalAddr().String(), from, eng, "dns")
	if r == nil {
		t.Fatal("转发路径无应答")
	}
	if _, ok := v120cnameTarget(r); ok {
		t.Fatal("关闭安全搜索时不应返回 CNAME")
	}
	if r[2]&0x80 == 0 {
		t.Error("上游应答的 QR 位丢失")
	}
}
