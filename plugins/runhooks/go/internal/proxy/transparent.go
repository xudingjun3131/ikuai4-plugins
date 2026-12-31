package proxy

// 透明模式（iKuai 插件版新增）：iptables REDIRECT 把 80/443 转到代理端口后，
// 通过 SO_ORIGINAL_DST 拿真实目标，就地 MITM 后改写成绝对 URL 走 goproxy 全链路
// （rules/script/breakpoint/capture 全部复用），无需客户端配代理。

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const soOrigDst = 80 // SO_ORIGINAL_DST

// originalDst 从被 REDIRECT 过的连接取原始目标（IPv4）。
func originalDst(conn net.Conn) (string, int, error) {
	tc, ok := conn.(*net.TCPConn)
	if !ok {
		return "", 0, errors.New("transparent: not a tcp connection")
	}
	var mreq *unix.IPv6Mreq
	var err error
	rc, rerr := tc.SyscallConn()
	if rerr != nil {
		return "", 0, rerr
	}
	rc.Control(func(fd uintptr) {
		mreq, err = unix.GetsockoptIPv6Mreq(int(fd), unix.SOL_IP, soOrigDst)
	})
	if err != nil {
		return "", 0, err
	}
	if mreq == nil {
		return "", 0, errors.New("transparent: nil SO_ORIGINAL_DST")
	}
	// sockaddr_in 布局映射到 IPv6Mreq.Multiaddr: [0:2]=family [2:4]=port(大端) [4:8]=IPv4
	port := int(binary.BigEndian.Uint16(mreq.Multiaddr[2:4]))
	host := net.IPv4(mreq.Multiaddr[4], mreq.Multiaddr[5], mreq.Multiaddr[6], mreq.Multiaddr[7]).String()
	return host, port, nil
}

// StartTransparent 在 addr 上启动透明模式监听（由 app 在 -transparent 时调用）。
func (e *Engine) StartTransparent(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	go e.acceptTransparent(ln)
	return nil
}

func (e *Engine) acceptTransparent(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go e.serveTransparent(c)
	}
}

func (e *Engine) serveTransparent(clientConn net.Conn) {
	defer clientConn.Close()
	origHost, origPort, err := originalDst(clientConn)
	if err != nil {
		e.logf("transparent: SO_ORIGINAL_DST failed: %v", err)
		return
	}
	origAddr := net.JoinHostPort(origHost, strconv.Itoa(origPort))

	br := bufio.NewReaderSize(clientConn, 32*1024)
	// 探测 TLS ClientHello（首字节 0x16）
	first, err := br.Peek(1)
	if err != nil {
		return // 客户端秒连秒断, 正常噪声
	}
	// [transparent-domain] 透明路径连接层判定发生在 TLS 握手之前, 拿不到
	// tls.ClientHelloInfo。直接从 ClientHello 里解析 SNI + JA3。
	var ja3 string
	var helloSNI string
	if first[0] == 0x16 {
		if hello, herr := br.Peek(5); herr == nil {
			recLen := int(binary.BigEndian.Uint16(hello[3:5]))
			if full, perr := br.Peek(5 + recLen); perr == nil {
				ja3 = ja3Fingerprint(full[5:])
				helloSNI = clientHelloSNI(full[5:])
			}
		}
	}
	// 域名维度订阅/绕过规则必须用真实域名: 旧代码把目标 IP 当域名传, 永不命中。
	// 优先 SNI, 无 SNI 时用该 IP 上历史请求学到的 Host 头域名。
	domainHint := helloSNI
	if domainHint == "" {
		e.certMu.RLock()
		domainHint = e.certHints[origHost]
		e.certMu.RUnlock()
	}
	// [v1.7.2.24] 客户端 IP 在 TCP 建连后就拿得到, 连接层能做「设备」维度判定。
	clientIP := ""
	if ra := clientConn.RemoteAddr(); ra != nil {
		clientIP = hostOnly(ra.String())
	}
	// [v1.7.2.24] 需求组「不代理不记录」(off) 优先于解密白名单: 该组设备对这些
	// 域名的流量必须隧道直通 —— 不解密、不改写、不落库。即使该域名被别的组或
	// 订阅收进了白名单, off 组的显式排除依然生效(显式排除优先于隐式包含)。
	if e.groupOffBypass(clientIP, domainHint) {
		e.logf("scope: bypass(group-off) %s -> %s", clientIP, domainHint)
		e.tunnelRaw(clientConn, br, origAddr)
		return
	}
	if e.scope != nil && e.scope.BypassConn(domainHint, origHost) {
		e.logf("scope: bypass(transparent) %s", origAddr)
		e.tunnelRaw(clientConn, br, origAddr)
		return
	}
	// [v1.7.2.24] 明文 HTTP 拿不到 SNI, 但请求头里有 Host。先 Peek(只看不消费)
	// 取出 Host 再判 off 组 —— 命中就整条连接隧道直通, 请求字节原样透传。
	if first[0] != 0x16 {
		if h := peekHostHeader(br); h != "" && e.groupOffBypass(clientIP, h) {
			e.logf("scope: bypass(group-off http) %s -> %s", clientIP, h)
			e.tunnelRaw(clientConn, br, origAddr)
			return
		}
	}

	scheme := "http"
	var appReader *bufio.Reader = br
	var clientWriter io.Writer = clientConn // HTTPS 时必须是 tlsConn(加密后发出), 不能写裸 conn
	// TLS ClientHello 的 SNI 与 Host 头用于还原真实域名；
	// 原始目标 IP 另存到 context，不再强迫回源拨 fake-ip。
	sni := helloSNI
	if first[0] == 0x16 {
		scheme = "https"
		// 关键: Peek 已把 ClientHello 读进 br, tls.Server 必须经 bufConn 走同一缓冲,
		// 否则握手读裸 conn 等客户端已发过的字节 → 死锁
		tlsConn := tls.Server(&bufConn{Conn: clientConn, r: br}, &tls.Config{
			// 只协商 http/1.1（客户端 H2 会让请求绕过我们的 HTTP/1.1 读取路径）
			NextProtos: []string{"http/1.1"},
			// 按 SNI 动态签发证书（无 SNI 时退化为原始目标 IP）
			GetConfigForClient: func(hi *tls.ClientHelloInfo) (*tls.Config, error) {
				if hi.ServerName != "" {
					sni = hi.ServerName
				}
				host := sni
				if host == "" {
					host = origHost
				}
				cfg, err := e.tlsConfigForHostWithHints(host, origHost)
				if err != nil {
					return nil, err
				}
				cfg.NextProtos = []string{"http/1.1"}
				return cfg, nil
			},
		})
		if err := tlsConn.HandshakeContext(context.Background()); err != nil {
			e.logf("transparent: tls handshake %s: %v", origAddr, err)
			return
		}
		// 后续读从 tlsConn 走(内部经 bufConn->br->conn, 缓冲字节不丢)
		appReader = bufio.NewReader(tlsConn)
		clientWriter = tlsConn
	}

	// HTTP/1.1 keep-alive 循环
	for {
		req, err := http.ReadRequest(appReader)
		if err != nil {
			return
		}
		req.URL.Scheme = scheme
		req.URL.Host = transparentRequestHost(req, sni, origHost, origPort)
		// 原始目标 IP 保留在 ctxKeyDstIP；域名用于回源，fake-ip 不当公网 IP 直连。
		if d := domainOf(req, sni); d != "" {
			e.noteCertDomain(origHost, d)
		}
		req.RequestURI = "" // 绝对 URL 模式要求
		req.RemoteAddr = clientConn.RemoteAddr().String()
		rctx := context.WithValue(req.Context(), ctxKeyJA3, ja3)
		rctx = context.WithValue(rctx, ctxKeyDstIP, origHost)
		rctx = context.WithValue(rctx, ctxKeySNI, sni)
		req = req.WithContext(rctx)
		rw := &connRW{conn: clientConn, w: clientWriter, br: appReader, remoteAddr: req.RemoteAddr}
		e.px.ServeHTTP(rw, req)
		if rw.closeAfter {
			return
		}
		if req.Header.Get("Connection") == "close" {
			return
		}
	}
}

func transparentRequestHost(req *http.Request, sni, origHost string, origPort int) string {
	if d := domainOf(req, sni); d != "" {
		return net.JoinHostPort(d, strconv.Itoa(origPort))
	}
	return net.JoinHostPort(origHost, strconv.Itoa(origPort))
}

// [v1.7.2.24] peekHostHeader 从明文 HTTP 请求头里读出 Host(域名维度),
// 只看不消费 —— 命中 off 组时整条连接要隧道直通, 请求字节必须原样留在缓冲区里。
// 头没读完就返回空串(调用方按"拿不到域名"处理, 不做 off 排除)。
func peekHostHeader(br *bufio.Reader) string {
	const maxHead = 8 << 10
	for {
		n := br.Buffered()
		if n > 0 {
			// Peek(n) 在缓冲区已够 n 字节时立即返回, 不会阻塞。
			buf, _ := br.Peek(n)
			if h := hostFromHeadBytes(buf); h != "" {
				return h
			}
			if bytes.Index(buf, []byte("\r\n\r\n")) >= 0 {
				return "" // 头已完整但没有 Host
			}
			if n >= maxHead {
				return "" // 头异常大, 放弃
			}
		}
		// Peek(n+1) 会阻塞到缓冲区凑够 n+1 字节(与随后 http.ReadRequest 的
		// 阻塞语义一致: 客户端不发请求就等着)。
		if _, err := br.Peek(n + 1); err != nil {
			return ""
		}
	}
}

// [v1.7.2.24] hostFromHeadBytes 从请求头字节里取 Host 的值(去掉端口)。
// 只认完整的行(以 CRLF 结尾), 避免把半截的 "Ho" 当成 Host。
func hostFromHeadBytes(buf []byte) string {
	for len(buf) > 0 {
		i := bytes.Index(buf, []byte("\r\n"))
		if i < 0 {
			return "" // 头还没读完
		}
		line := buf[:i]
		buf = buf[i+2:]
		if len(line) == 0 {
			return "" // 头结束, 没有 Host
		}
		k := bytes.IndexByte(line, ':')
		if k <= 0 {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(string(line[:k])), "host") {
			return strings.ToLower(hostOnly(string(line[k+1:])))
		}
	}
	return ""
}

// tunnelRaw 原始 TCP 隧道（域名绕过时用：不解密、不记录）。
// 必须从 bufio.Reader 读——ClientHello/请求字节已被 Peek 进缓冲，读裸 conn 会丢字节。
func (e *Engine) tunnelRaw(clientConn net.Conn, br *bufio.Reader, origAddr string) {
	origin, err := e.dialBypass(origAddr)
	if err != nil {
		e.logf("transparent: tunnel dial %s: %v", origAddr, err)
		return
	}
	defer origin.Close()
	done := make(chan struct{}, 2)
	go func() { io.Copy(origin, br); done <- struct{}{} }()
	go func() { io.Copy(clientConn, origin); done <- struct{}{} }()
	<-done
}

// dialBypass 优先经配置的上游(本机 OpenClash socks5)出站, 让 bypass 流量复用
// OpenClash 的分流与出境能力; 上游拨号失败时回退引擎直连(历史行为), 保证国内
// 流量在代理不可用时仍可达。
func (e *Engine) dialBypass(origAddr string) (net.Conn, error) {
	if e.bypassDial != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		origin, err := e.bypassDial(ctx, "tcp", origAddr)
		if err == nil {
			return origin, nil
		}
		e.logf("transparent: bypass upstream dial %s: %v, 回退动态上游/直连", origAddr, err)
	}
	if e.originDial != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		return e.originDial(ctx, "tcp", origAddr)
	}
	return rejectFakeIPDirect((&net.Dialer{Timeout: 10 * time.Second}).DialContext)(context.Background(), "tcp", origAddr)
}

// bufConn 让 TLS 握手复用已被 Peek 填充的 bufio 缓冲。
type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufConn) Read(b []byte) (int, error) { return c.r.Read(b) }

// connRW 把 goproxy 的 http.ResponseWriter 输出写回客户端裸连接。
type connRW struct {
	conn       net.Conn  // 裸连接(Hijack/Deadline 用)
	w          io.Writer // 协议写入侧(HTTPS=tlsConn, HTTP=裸conn)
	br         *bufio.Reader
	remoteAddr string
	hdr        http.Header
	wroteHdr   bool
	closeAfter bool
	mu         sync.Mutex
}

func (w *connRW) Header() http.Header {
	if w.hdr == nil {
		w.hdr = make(http.Header)
	}
	return w.hdr
}

func (w *connRW) WriteHeader(code int) {
	if w.wroteHdr {
		return
	}
	w.wroteHdr = true
	// 无 Content-Length 时响应结束只能靠连接关闭，标记 keep-alive 不可用
	if w.hdr.Get("Content-Length") == "" && w.hdr.Get("Transfer-Encoding") == "" && code != http.StatusSwitchingProtocols {
		w.closeAfter = true
	}
	var b []byte
	b = append(b, "HTTP/1.1 "...)
	b = strconv.AppendInt(b, int64(code), 10)
	b = append(b, ' ')
	b = append(b, http.StatusText(code)...)
	b = append(b, '\r', '\n')
	for k, vs := range w.hdr {
		for _, v := range vs {
			b = append(b, k...)
			b = append(b, ':', ' ')
			b = append(b, v...)
			b = append(b, '\r', '\n')
		}
	}
	b = append(b, '\r', '\n')
	w.conn.SetWriteDeadline(time.Now().Add(60 * time.Second))
	w.w.Write(b)
}

func (w *connRW) Write(p []byte) (int, error) {
	if !w.wroteHdr {
		w.WriteHeader(http.StatusOK)
	}
	w.conn.SetWriteDeadline(time.Now().Add(60 * time.Second))
	return w.w.Write(p)
}

func (w *connRW) Flush() {
	// 裸连接无服务端缓冲，无需操作；SSE 场景由 Write 直接透传
}

// Hijacker 支持 goproxy 的 WebSocket 升级路径。
func (w *connRW) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.conn, bufio.NewReadWriter(w.br, bufio.NewWriter(w.conn)), nil
}

var _ http.ResponseWriter = (*connRW)(nil)
var _ http.Hijacker = (*connRW)(nil)

// 确保 io 引用（未来扩展）
var _ io.Writer = (io.Writer)(nil)
