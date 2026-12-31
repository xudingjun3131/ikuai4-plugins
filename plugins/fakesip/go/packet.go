package main

// 以太网/IPv4/IPv6/UDP 帧解析与构造，以及私有网段过滤。
// 对齐上游 ipv4pkt.c / ipv6pkt.c 与 ipv4nft.c 的排除规则。

import (
	"encoding/binary"
	"fmt"
	"net"
)

const (
	ethIPv4 = 0x0800
	ethIPv6 = 0x86dd
)

type Packet struct {
	Frame     []byte // 完整以太网帧（含 14 字节 L2 头）
	EtherType uint16
	Version   int // 4 / 6
	SrcIP     net.IP
	DstIP     net.IP
	SrcPort   uint16
	DstPort   uint16
	TTL       uint8
	SrcMAC    [6]byte
	DstMAC    [6]byte
	IfIndex   int // 收包接口；流表据此隔离不同接口上的相同五元组
	IPOffset  int // IP 头在帧中的偏移
	UDPOffset int // UDP 头在帧中的偏移
	Payload   []byte
}

func htons(u uint16) uint16 { return (u<<8)&0xff00 | u>>8 }

// ParseFrame 解析以太网帧；只接受 UDP，其余返回 error。
func ParseFrame(frame []byte, allow4, allow6 bool) (*Packet, error) {
	if len(frame) < 14 {
		return nil, fmt.Errorf("帧过短 %d", len(frame))
	}
	et := binary.BigEndian.Uint16(frame[12:14])
	p := &Packet{Frame: frame, EtherType: et, IPOffset: 14}
	copy(p.DstMAC[:], frame[0:6])
	copy(p.SrcMAC[:], frame[6:12])

	switch et {
	case ethIPv4:
		if !allow4 {
			return nil, fmt.Errorf("ipv4 未启用")
		}
		return parseIPv4(p, frame[14:])
	case ethIPv6:
		if !allow6 {
			return nil, fmt.Errorf("ipv6 未启用")
		}
		return parseIPv6(p, frame[14:])
	default:
		return nil, fmt.Errorf("非 IP 帧 0x%04x", et)
	}
}

func parseIPv4(p *Packet, b []byte) (*Packet, error) {
	if len(b) < 20 {
		return nil, fmt.Errorf("IPv4 头过短")
	}
	if b[0]>>4 != 4 {
		return nil, fmt.Errorf("IPv4 version 非法 %d", b[0]>>4)
	}
	ihl := int(b[0]&0x0f) * 4
	if ihl < 20 || len(b) < ihl+8 {
		return nil, fmt.Errorf("IPv4 ihl 非法或 UDP 头不完整 %d", ihl)
	}
	totalLen := int(binary.BigEndian.Uint16(b[2:4]))
	if totalLen < ihl+8 || totalLen > len(b) {
		return nil, fmt.Errorf("IPv4 total length 非法 %d (ihl=%d, 实际=%d)", totalLen, ihl, len(b))
	}
	fragment := binary.BigEndian.Uint16(b[6:8])
	if fragment&0x1fff != 0 {
		return nil, fmt.Errorf("不支持 IPv4 非首片 (offset=%d)", fragment&0x1fff)
	}
	if b[9] != 17 {
		return nil, fmt.Errorf("非 UDP (proto=%d)", b[9])
	}
	p.Version = 4
	p.TTL = b[8]
	p.SrcIP = append(net.IP(nil), b[12:16]...)
	p.DstIP = append(net.IP(nil), b[16:20]...)
	p.UDPOffset = p.IPOffset + ihl
	u := b[ihl:totalLen]
	if err := parseUDP(p, u); err != nil {
		return nil, err
	}
	return p, nil
}

func parseIPv6(p *Packet, b []byte) (*Packet, error) {
	if len(b) < 48 {
		return nil, fmt.Errorf("IPv6 头过短")
	}
	if b[6] != 17 { // 简化：不处理扩展头（与上游一致）
		return nil, fmt.Errorf("非 UDP (next=%d)", b[6])
	}
	p.Version = 6
	p.TTL = b[7]
	p.SrcIP = append(net.IP(nil), b[8:24]...)
	p.DstIP = append(net.IP(nil), b[24:40]...)
	p.UDPOffset = p.IPOffset + 40
	payloadLen := int(binary.BigEndian.Uint16(b[4:6]))
	if payloadLen < 8 || 40+payloadLen > len(b) {
		return nil, fmt.Errorf("IPv6 payload length 非法 %d (实际=%d)", payloadLen, len(b)-40)
	}
	if err := parseUDP(p, b[40:40+payloadLen]); err != nil {
		return nil, err
	}
	return p, nil
}

func parseUDP(p *Packet, u []byte) error {
	if len(u) < 8 {
		return fmt.Errorf("UDP 头过短")
	}
	udpLen := int(binary.BigEndian.Uint16(u[4:6]))
	if udpLen < 8 || udpLen > len(u) {
		return fmt.Errorf("UDP length 非法 %d (可用=%d)", udpLen, len(u))
	}
	p.SrcPort = binary.BigEndian.Uint16(u[0:2])
	p.DstPort = binary.BigEndian.Uint16(u[2:4])
	p.Payload = u[8:udpLen]
	return nil
}

// IsExcluded 复刻上游 nft/iptables 的排除规则：
//
//	IPv4 源/目的 0/8 10/8 100.64/10 127/8 169.254/16 172.16/12 192.168/16 224/3
//	IPv6 只放行 2000::/3 (GUA)
func IsExcluded(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		private := []net.IPNet{
			{IP: net.IPv4(0, 0, 0, 0), Mask: net.CIDRMask(8, 32)},
			{IP: net.IPv4(10, 0, 0, 0), Mask: net.CIDRMask(8, 32)},
			{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)},
			{IP: net.IPv4(127, 0, 0, 0), Mask: net.CIDRMask(8, 32)},
			{IP: net.IPv4(169, 254, 0, 0), Mask: net.CIDRMask(16, 32)},
			{IP: net.IPv4(172, 16, 0, 0), Mask: net.CIDRMask(12, 32)},
			{IP: net.IPv4(192, 168, 0, 0), Mask: net.CIDRMask(16, 32)},
			{IP: net.IPv4(224, 0, 0, 0), Mask: net.CIDRMask(3, 32)},
		}
		for _, n := range private {
			if n.Contains(v4) {
				return true
			}
		}
		return false
	}
	_, gua, _ := net.ParseCIDR("2000::/3")
	return !gua.Contains(ip)
}

func checksum(b []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(b[i : i+2]))
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}

// BuildFrame 构造注入用的完整以太网帧：复用原帧的 L2/L3/L4 五元组，
// 替换 UDP payload 为 SIP INVITE，TTL 设为 cfg.TTL，重算校验和。
// reverse=true 时交换 MAC/IP/端口（对齐上游「入站包注入反向 FAKE」）。
func BuildFrame(p *Packet, payload []byte, ttl uint8, reverse bool) ([]byte, error) {
	srcMAC, dstMAC := p.SrcMAC, p.DstMAC
	srcIP, dstIP := p.SrcIP, p.DstIP
	sport, dport := p.SrcPort, p.DstPort
	if reverse {
		srcMAC, dstMAC = dstMAC, srcMAC
		srcIP, dstIP = dstIP, srcIP
		sport, dport = dport, sport
	}

	if p.Version == 4 {
		return buildIPv4(srcMAC, dstMAC, srcIP.To4(), dstIP.To4(), sport, dport, ttl, payload)
	}
	return buildIPv6(srcMAC, dstMAC, srcIP, dstIP, sport, dport, ttl, payload)
}

func ethHeader(dst, src [6]byte, et uint16) []byte {
	h := make([]byte, 14)
	copy(h[0:6], dst[:])
	copy(h[6:12], src[:])
	binary.BigEndian.PutUint16(h[12:14], et)
	return h
}

func buildIPv4(dstMAC, srcMAC [6]byte, srcIP, dstIP net.IP, sport, dport uint16, ttl uint8, payload []byte) ([]byte, error) {
	if srcIP == nil || dstIP == nil {
		return nil, fmt.Errorf("IPv4 地址非法")
	}
	total := 20 + 8 + len(payload)
	b := make([]byte, total)
	iph := b[:20]
	iph[0] = 0x45
	binary.BigEndian.PutUint16(iph[2:4], uint16(total))
	binary.BigEndian.PutUint16(iph[4:6], uint16(randU32()&0xffff)) // ID 随机（对齐上游）
	binary.BigEndian.PutUint16(iph[6:8], 0x4000)                   // DF
	iph[8] = ttl
	iph[9] = 17
	copy(iph[12:16], srcIP)
	copy(iph[16:20], dstIP)
	binary.BigEndian.PutUint16(iph[10:12], checksum(iph))

	udph := b[20:28]
	binary.BigEndian.PutUint16(udph[0:2], sport)
	binary.BigEndian.PutUint16(udph[2:4], dport)
	binary.BigEndian.PutUint16(udph[4:6], uint16(8+len(payload)))
	copy(b[28:], payload)
	// UDP 伪首部校验和
	pseudo := make([]byte, 12+8+len(payload))
	copy(pseudo[0:4], srcIP)
	copy(pseudo[4:8], dstIP)
	pseudo[9] = 17
	binary.BigEndian.PutUint16(pseudo[10:12], uint16(8+len(payload)))
	copy(pseudo[12:], b[20:])
	binary.BigEndian.PutUint16(udph[6:8], checksum(pseudo))
	return append(ethHeader(dstMAC, srcMAC, ethIPv4), b...), nil
}

func buildIPv6(dstMAC, srcMAC [6]byte, srcIP, dstIP net.IP, sport, dport uint16, ttl uint8, payload []byte) ([]byte, error) {
	if srcIP.To16() == nil || dstIP.To16() == nil {
		return nil, fmt.Errorf("IPv6 地址非法")
	}
	total := 40 + 8 + len(payload)
	b := make([]byte, total)
	ip6h := b[:40]
	binary.BigEndian.PutUint32(ip6h[0:4], 0x60000000) // version=6, traffic/flow=0
	binary.BigEndian.PutUint16(ip6h[4:6], uint16(8+len(payload)))
	ip6h[6] = 17
	ip6h[7] = ttl
	copy(ip6h[8:24], srcIP.To16())
	copy(ip6h[24:40], dstIP.To16())

	udph := b[40:48]
	binary.BigEndian.PutUint16(udph[0:2], sport)
	binary.BigEndian.PutUint16(udph[2:4], dport)
	binary.BigEndian.PutUint16(udph[4:6], uint16(8+len(payload)))
	copy(b[48:], payload)
	pseudo := make([]byte, 40+8+len(payload))
	copy(pseudo[0:16], srcIP.To16())
	copy(pseudo[16:32], dstIP.To16())
	binary.BigEndian.PutUint32(pseudo[32:36], uint32(8+len(payload)))
	pseudo[39] = 17
	copy(pseudo[40:], b[40:])
	binary.BigEndian.PutUint16(udph[6:8], checksum(pseudo))
	return append(ethHeader(dstMAC, srcMAC, ethIPv6), b...), nil
}
