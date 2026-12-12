package proxy

import (
	"encoding/binary"
	"testing"
)

// 构造一个含 server_name 扩展的最小 ClientHello(不含记录头)。
func helloWithSNI(name string) []byte {
	sni := make([]byte, 0, 5+len(name))
	tmp := make([]byte, 5)
	binary.BigEndian.PutUint16(tmp[0:2], uint16(3+len(name)))
	tmp[2] = 0x00
	binary.BigEndian.PutUint16(tmp[3:5], uint16(len(name)))
	sni = append(sni, tmp...)
	sni = append(sni, name...)

	ext := make([]byte, 4+len(sni))
	binary.BigEndian.PutUint16(ext[0:2], 0x0000)
	binary.BigEndian.PutUint16(ext[2:4], uint16(len(sni)))
	copy(ext[4:], sni)

	body := make([]byte, 2+32+1+2+2+1+1+2+len(ext))
	off := 0
	binary.BigEndian.PutUint16(body[off:off+2], 0x0303)
	off += 2 + 32 // version + random
	body[off] = 0 // session id len
	off++
	binary.BigEndian.PutUint16(body[off:off+2], 2)
	off += 2
	binary.BigEndian.PutUint16(body[off:off+2], 0x1301)
	off += 2
	body[off] = 1
	off++
	body[off] = 0
	off++
	binary.BigEndian.PutUint16(body[off:off+2], uint16(len(ext)))
	off += 2
	copy(body[off:], ext)

	hello := make([]byte, 4+len(body))
	hello[0] = 0x01
	hello[1] = byte(len(body) >> 16)
	hello[2] = byte(len(body) >> 8)
	hello[3] = byte(len(body))
	copy(hello[4:], body)
	return hello
}

func Test_clientHelloSNI(t *testing.T) {
	if got := clientHelloSNI(helloWithSNI("my.chsi.com.cn")); got != "my.chsi.com.cn" {
		t.Fatalf("SNI = %q, want my.chsi.com.cn", got)
	}
	if got := clientHelloSNI([]byte{0x02, 0, 0, 0}); got != "" {
		t.Fatalf("non-ClientHello should return empty, got %q", got)
	}
}
