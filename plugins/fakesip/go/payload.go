package main

// SIP INVITE payload 生成：对齐上游 src/payload.c 的 sip_fmt / sdp_fmt。
// 上游用 TEST-NET 地址与随机 branch/tag/Call-ID 防 DPI 固定指纹，这里保持一致。

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"sync"
)

const (
	sdpFmt = "v=0\r\n" +
		"o=Admin %d %d IN IP4 %s\r\n" +
		"s=-\r\n" +
		"c=IN IP4 %s\r\n" +
		"t=0 0\r\n" +
		"m=audio 6000 RTP/AVP 0\r\n" +
		"a=rtpmap:0 PCMU/8000\r\n"
	sipFmt = "INVITE %s SIP/2.0\r\n" +
		"Via: SIP/2.0/UDP %s;branch=%x\r\n" +
		"From: <sip:%s>;tag=%x\r\n" +
		"To: \"%s\" <%s>\r\n" +
		"Call-ID: %x@%s\r\n" +
		"CSeq: 1 INVITE\r\n" +
		"Contact: <sip:%s>\r\n" +
		"Content-Type: application/sdp\r\n" +
		"Content-Length: %d\r\n" +
		"\r\n" +
		"%s"
)

func randU32() uint32 {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return binary.BigEndian.Uint32(b[:])
}

func randByte() int {
	var b [1]byte
	_, _ = rand.Read(b[:])
	return int(b[0])
}

// MakeSIPInvite 生成一份 SIP INVITE。uri 为空时用随机 sip:user@203.0.113.x。
func MakeSIPInvite(uri string) ([]byte, error) {
	if uri == "" {
		uri = fmt.Sprintf("sip:user@203.0.113.%d", randByte())
	} else if !strings.HasPrefix(uri, "sip:") {
		return nil, fmt.Errorf("invalid SIP URI (should start with sip:): %s", uri)
	}
	username := strings.TrimPrefix(uri, "sip:")
	local := fmt.Sprintf("198.51.100.%d", randByte())
	sdp := fmt.Sprintf(sdpFmt, randU32(), randU32(), local, local)
	msg := fmt.Sprintf(sipFmt, uri, local, randU32(), local, randU32(), username,
		uri, randU32(), local, local, len(sdp), sdp)
	return []byte(msg), nil
}

// PayloadProvider 支持多份 payload 轮换（上游 -b/-u 可多次指定，环形链表取下一份）。
type PayloadProvider struct {
	mu    sync.Mutex
	items [][]byte
	idx   int
}

func NewPayloadProvider(c Config) (*PayloadProvider, error) {
	p := &PayloadProvider{}
	add := func(b []byte) error {
		if len(b) == 0 {
			return fmt.Errorf("payload 为空")
		}
		if len(b) > 1200 { // 对齐上游 BUFFLEN 1200
			return fmt.Errorf("payload 超过 1200 字节: %d", len(b))
		}
		p.items = append(p.items, b)
		return nil
	}
	if c.PayloadFile != "" {
		b, err := os.ReadFile(c.PayloadFile)
		if err != nil {
			return nil, fmt.Errorf("读取 payload 文件失败: %w", err)
		}
		if err := add(b); err != nil {
			return nil, err
		}
		// 自定义文件是完整 payload，不再追加默认 SIP INVITE。
		return p, nil
	}
	b, err := MakeSIPInvite(c.SIPURI)
	if err != nil {
		return nil, err
	}
	if err := add(b); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *PayloadProvider) Next() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	b := p.items[p.idx%len(p.items)]
	p.idx++
	return b
}
