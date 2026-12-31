package proxy

import "encoding/binary"

// clientHelloSNI 从 TLS ClientHello 明文(不含记录头)里提取 SNI 主机名。
// 透明路径的连接层绕过判定发生在 TLS 握手之前, 拿不到 tls.ClientHelloInfo,
// 只能自己解析扩展: server_name(0x0000) 的 data =
//
//	list_len(2) | type(1)=0 | name_len(2) | name
//
// 解析失败/无 SNI 返回 ""。
func clientHelloSNI(hello []byte) string {
	if len(hello) < 4 || hello[0] != 0x01 {
		return ""
	}
	hsLen := int(hello[1])<<16 | int(hello[2])<<8 | int(hello[3])
	body := hello[4:]
	if hsLen < len(body) {
		body = body[:hsLen]
	}
	if len(body) < 2+32+1 {
		return ""
	}
	off := 2 + 32
	if off >= len(body) {
		return ""
	}
	sidLen := int(body[off])
	off += 1 + sidLen
	if off+2 > len(body) {
		return ""
	}
	csLen := int(binary.BigEndian.Uint16(body[off : off+2]))
	off += 2 + csLen
	if off+1 > len(body) {
		return ""
	}
	compLen := int(body[off])
	off += 1 + compLen
	if off+2 > len(body) {
		return ""
	}
	extLen := int(binary.BigEndian.Uint16(body[off : off+2]))
	off += 2
	if off+extLen > len(body) {
		return ""
	}
	extEnd := off + extLen
	for off+4 <= extEnd {
		et := binary.BigEndian.Uint16(body[off : off+2])
		el := int(binary.BigEndian.Uint16(body[off+2 : off+4]))
		off += 4
		if off+el > extEnd {
			break
		}
		data := body[off : off+el]
		off += el
		if et != 0x0000 || len(data) < 5 || data[2] != 0x00 {
			continue
		}
		nameLen := int(binary.BigEndian.Uint16(data[3:5]))
		if nameLen == 0 || 5+nameLen > len(data) {
			continue
		}
		return string(data[5 : 5+nameLen])
	}
	return ""
}
