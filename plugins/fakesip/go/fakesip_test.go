package main

import (
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMakeSIPInvite(t *testing.T) {
	b, err := MakeSIPInvite("")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{"INVITE sip:user@203.0.113.", "SIP/2.0\r\n", "Via: SIP/2.0/UDP 198.51.100.",
		"Content-Type: application/sdp\r\n", "v=0\r\n", "m=audio 6000 RTP/AVP 0\r\n", "a=rtpmap:0 PCMU/8000\r\n"} {
		if !strings.Contains(s, want) {
			t.Fatalf("payload 缺 %q:\n%s", want, s)
		}
	}
	// Content-Length 必须等于 CRLFCRLF 之后的 SDP 长度
	i := strings.Index(s, "\r\n\r\n")
	if i < 0 {
		t.Fatal("缺 header/body 分隔")
	}
	var cl int
	for _, line := range strings.Split(s[:i], "\r\n") {
		if strings.HasPrefix(line, "Content-Length:") {
			if _, err := fmt.Sscanf(line, "Content-Length: %d", &cl); err != nil {
				t.Fatal(err)
			}
		}
	}
	if cl != len(s)-i-4 {
		t.Fatalf("Content-Length=%d 实际 body=%d", cl, len(s)-i-4)
	}
	if len(b) > 1200 {
		t.Fatalf("payload 超 1200: %d", len(b))
	}
}

func TestMakeSIPInviteCustomURI(t *testing.T) {
	b, err := MakeSIPInvite("sip:alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "INVITE sip:alice@example.com SIP/2.0") {
		t.Fatal("自定义 URI 未生效")
	}
	if _, err := MakeSIPInvite("http://bad"); err == nil {
		t.Fatal("非 sip: URI 应报错")
	}
}

func TestPayloadProvider(t *testing.T) {
	c := DefaultConfig()
	p, err := NewPayloadProvider(c)
	if err != nil {
		t.Fatal(err)
	}
	b := p.Next()
	if !p.IsOurs(b) {
		t.Fatal("IsOurs 应认出自己的 payload")
	}
	if p.IsOurs([]byte("some random udp data")) {
		t.Fatal("IsOurs 误判")
	}
}

func TestBuildIPv4RoundTrip(t *testing.T) {
	dst := [6]byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55}
	src := [6]byte{0x66, 0x77, 0x88, 0x99, 0xaa, 0xbb}
	payload, _ := MakeSIPInvite("")
	frame, err := buildIPv4(dst, src, net.IPv4(203, 0, 113, 7).To4(), net.IPv4(198, 51, 100, 9).To4(),
		5060, 12345, 3, payload)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ParseFrame(frame, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if p.Version != 4 || p.TTL != 3 || p.SrcPort != 5060 || p.DstPort != 12345 {
		t.Fatalf("字段不符: %+v", p)
	}
	if string(p.Payload) != string(payload) {
		t.Fatal("payload 不一致")
	}
	// IPv4 头校验和：对含校验和的头部再算应为 0
	if checksum(frame[14:34]) != 0 {
		t.Fatal("IPv4 头校验和错")
	}
	// UDP 校验和：伪首部 + UDP + payload 再算应为 0
	udp := frame[34:]
	pseudo := make([]byte, 12+len(udp))
	copy(pseudo[0:4], frame[26:30])
	copy(pseudo[4:8], frame[30:34])
	pseudo[9] = 17
	binary.BigEndian.PutUint16(pseudo[10:12], uint16(len(udp)))
	copy(pseudo[12:], udp)
	if checksum(pseudo) != 0 {
		t.Fatal("UDP 校验和错")
	}
}

func TestBuildIPv6RoundTrip(t *testing.T) {
	dst := [6]byte{1, 2, 3, 4, 5, 6}
	src := [6]byte{7, 8, 9, 10, 11, 12}
	payload, _ := MakeSIPInvite("")
	sip := net.ParseIP("2001:db8::1")
	dip := net.ParseIP("2001:db8::2")
	frame, err := buildIPv6(dst, src, sip, dip, 5060, 443, 5, payload)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ParseFrame(frame, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if p.Version != 6 || p.TTL != 5 || p.SrcPort != 5060 || p.DstPort != 443 {
		t.Fatalf("字段不符: %+v", p)
	}
	if !p.SrcIP.Equal(sip) || !p.DstIP.Equal(dip) {
		t.Fatal("IPv6 地址不符")
	}
}

func TestBuildFrameReverse(t *testing.T) {
	dst := [6]byte{1, 1, 1, 1, 1, 1}
	src := [6]byte{2, 2, 2, 2, 2, 2}
	payload, _ := MakeSIPInvite("")
	base, err := buildIPv4(dst, src, net.IPv4(8, 8, 8, 8).To4(), net.IPv4(1, 1, 1, 1).To4(), 5000, 6000, 64, payload)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ParseFrame(base, true, true)
	if err != nil {
		t.Fatal(err)
	}
	rev, err := BuildFrame(p, payload, 3, true)
	if err != nil {
		t.Fatal(err)
	}
	q, err := ParseFrame(rev, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if !q.SrcIP.Equal(net.IPv4(1, 1, 1, 1)) || !q.DstIP.Equal(net.IPv4(8, 8, 8, 8)) ||
		q.SrcPort != 6000 || q.DstPort != 5000 || q.TTL != 3 {
		t.Fatalf("反向包字段错: %+v", q)
	}
}

func TestIsExcluded(t *testing.T) {
	for _, s := range []string{"0.1.2.3", "10.1.2.3", "100.64.1.1", "127.0.0.1",
		"169.254.1.1", "172.16.1.1", "192.168.1.1", "224.0.0.1", "239.1.1.1", "fe80::1", "::1"} {
		if !IsExcluded(net.ParseIP(s)) {
			t.Fatalf("%s 应被排除", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "203.0.113.1", "198.51.100.1", "2001:db8::1"} {
		if IsExcluded(net.ParseIP(s)) {
			t.Fatalf("%s 不应被排除", s)
		}
	}
}

func TestFlowTable(t *testing.T) {
	f := NewFlowTable(5)
	p := &Packet{Version: 4, SrcIP: net.IPv4(8, 8, 8, 8), DstIP: net.IPv4(1, 1, 1, 1), SrcPort: 53, DstPort: 12345}
	for i := 0; i < 5; i++ {
		if !f.Allow(p) {
			t.Fatalf("第 %d 个包应允许", i+1)
		}
	}
	if f.Allow(p) {
		t.Fatal("第 6 个包应拒绝")
	}
	// 双向归一化：反方向算同一条流
	q := &Packet{Version: 4, SrcIP: net.IPv4(1, 1, 1, 1), DstIP: net.IPv4(8, 8, 8, 8), SrcPort: 12345, DstPort: 53}
	if f.Allow(q) {
		t.Fatal("反向包应算同一条流且已超限")
	}
	if f.Len() != 1 {
		t.Fatalf("流数应为 1, 得 %d", f.Len())
	}
}

func TestConfigValidateAndIO(t *testing.T) {
	c := DefaultConfig()
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	c.TTL = 0
	if err := c.Validate(); err == nil {
		t.Fatal("ttl=0 应报错")
	}
	c = DefaultConfig()
	c.SIPURI = "http://bad"
	if err := c.Validate(); err == nil {
		t.Fatal("非法 URI 应报错")
	}
	c = DefaultConfig()
	c.Direction = "inbound"
	c.IPv6 = false
	p := filepath.Join(t.TempDir(), "config.json")
	if err := SaveConfig(p, c); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Direction != "inbound" || got.IPv6 || got.TTL != 3 || got.MaxPackets != 5 {
		t.Fatalf("回读不符: %+v", got)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal(err)
	}
}
