package protocol

// 华数TV UPM 加密通道原生处理器（迁移自 10.10.10.7:18993 wasu-upm-relay.py，
// 全部在 netloom 引擎内完成，不经过任何外部中转）。
//
// 1) /um 登录响应：把服务端公钥替换成引擎内生成的 512 位 RSA 公钥，并缓存服务端公钥；
// 2) /e、/p 请求：用引擎私钥解密客户端 RSA 密文，再用服务端公钥重新加密转发；
// 3) /e、/p 响应：用服务端公钥解开响应，按 18993 口径改 price/originalPrice/isFee，
//    再用引擎私钥签名式加密回给客户端。

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// 18993 原始 login sample 中的服务端公钥（等价复刻中转加密通道）。
const wasuServerPub18993 = "MFwwDQYJKoZIhvcNAQEBBQADSwAwSAJBAKErOaNrnk5HKT0H60QF8BpUISJxZyQ+rqvYOWUjjC+ZpTod9qtpwyK6wnSHYYV7k383R2cFUE4LGyJPdN2wpdsCAwEAAQ=="

type upmCtxKey struct{}

type upmState struct {
	converted bool
	msg       string
	v         string
}

type wasuUPM struct {
	clientKey *rsa.PrivateKey
	clientPub string
	mu        sync.RWMutex
	serverPub *rsa.PublicKey
	keyBytes  int
	maxPlain  int
	enabled   bool
}

// NewUPMHandler 返回华数TV UPM 原生协议处理器实例（经注册表接入引擎）。
func NewUPMHandler() *wasuUPM { return newWasuUPM() }

func (w *wasuUPM) Name() string      { return "wasu-upm-native" }
func (w *wasuUPM) Priority() int     { return 100 }
func (w *wasuUPM) Enabled() bool     { return w.enabled }
func (w *wasuUPM) SetEnabled(v bool) { w.enabled = v }
func (w *wasuUPM) Match(req *http.Request) bool {
	return req != nil && req.URL != nil && isWasuUPMHost(req.URL.Hostname())
}

// 华数TV UPM 协议固定 512 位 RSA；Go 1.24+ 的 rsa.GenerateKey 拒绝 512 位，
// 因此按 math/big 手工生成 512 位 RSA 密钥并 Precompute。
func generateUPMKey512() (*rsa.PrivateKey, error) {
	p, err := rand.Prime(rand.Reader, 256)
	if err != nil {
		return nil, err
	}
	q, err := rand.Prime(rand.Reader, 256)
	if err != nil {
		return nil, err
	}
	for p.Cmp(q) == 0 {
		q, err = rand.Prime(rand.Reader, 256)
		if err != nil {
			return nil, err
		}
	}
	n := new(big.Int).Mul(p, q)
	phi := new(big.Int).Mul(new(big.Int).Sub(p, big.NewInt(1)), new(big.Int).Sub(q, big.NewInt(1)))
	e := big.NewInt(65537)
	d := new(big.Int).ModInverse(e, phi)
	if d == nil {
		return nil, errors.New("no modular inverse")
	}
	key := &rsa.PrivateKey{
		PublicKey: rsa.PublicKey{N: n, E: int(e.Int64())},
		D:         d,
		Primes:    []*big.Int{p, q},
	}
	key.Precompute()
	return key, nil
}

const wasuFixedClientPEM = `-----BEGIN RSA PRIVATE KEY-----
MIIBOwIBAAJBALXxW3/rhsxDrtuKm+tOU8XN6bnjnT7nyKsgBnxn0laezDa9iqpF
3U0qqX3wnEA3zhqXsGIO+BI94upEA+fy1zkCAwEAAQJAbN46IQYex7UsOSPsflWF
HRREab3ABrcMxRDJsMEzBC7Immb6FjAXbxU6OYQ6a2nrjkEmXB2d81+JsfCEji9z
cQIhAN8B5n2D0UTQ6Qi5K3vdonNmMhlmGfvaX0hvekcY4OVVAiEA0Nww5QVUpJtg
yozcPIe2jncHKBbitm0dvi9wbFUL6lUCIQCYxVSA56yU2AjMUQ3Y7Rw8seXgQHHM
duyPUs8RpZlrgQIhAIZ+ZFX2Gs1s6OVF08R+uAYBi/A63H8QwOhpcAGyuluJAiB8
IdQHiOpuVxvS6IjZaCpKp63Ka8jawgszUnZyyrFkTQ==
-----END RSA PRIVATE KEY-----`

func newWasuUPM() *wasuUPM {
	blk, _ := pem.Decode([]byte(wasuFixedClientPEM))
	if blk == nil {
		panic("wasu_upm: bad fixed pem")
	}
	keyAny, err := x509.ParsePKCS1PrivateKey(blk.Bytes)
	if err != nil {
		panic("wasu_upm: parse fixed key: " + err.Error())
	}
	key := keyAny
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		panic("wasu_upm: marshal pubkey: " + err.Error())
	}
	h := &wasuUPM{
		clientKey: key,
		clientPub: base64.StdEncoding.EncodeToString(der),
		keyBytes:  key.Size(),
		maxPlain:  key.Size() - 11,
		enabled:   true,
	}
	// [v1.7.4.5] 固定服务端公钥必须在进程启动时就绪：旧实现只在对 /um 响应
	// 改写时 setServerPub，引擎重启/升级后客户端复用缓存的 /um 密钥不再发 /um，
	// 后续 /e、/p 的 requestToServer 因 serverPub=nil 失败并原样透传，服务端
	// 无法解密 → 全量 470 CRYPT_FAIL（华数TV 会员/接口失效）。这里启动即固定，
	// 与 /um 响应里强制写回的 wasuServerPub18993 保持一致。
	if err := h.setServerPub(wasuServerPub18993); err != nil {
		panic("wasu_upm: bad fixed server pub: " + err.Error())
	}
	return h
}

func (w *wasuUPM) setServerPub(b64 string) error {
	der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return err
	}
	pubAny, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return err
	}
	pub, ok := pubAny.(*rsa.PublicKey)
	if !ok {
		return errors.New("not RSA public key")
	}
	w.mu.Lock()
	w.serverPub = pub
	w.mu.Unlock()
	return nil
}

func (w *wasuUPM) getServerPub() *rsa.PublicKey {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.serverPub
}

func upmB64Decode(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(strings.Join(strings.Fields(s), ""))
}

// Go 1.24+ rsa.EncryptPKCS1v15/DecryptPKCS1v15 也拒绝 512 位密钥；
// UPM 协议限定 512 位，按 PKCS#1 v1.5 手工加解密。
func upmEncryptPKCS1(pub *rsa.PublicKey, part []byte) ([]byte, error) {
	kb := (pub.N.BitLen() + 7) / 8
	if len(part) > kb-11 {
		return nil, errors.New("message too long")
	}
	ps := make([]byte, kb-len(part)-3)
	for {
		if _, err := rand.Read(ps); err != nil {
			return nil, err
		}
		ok := true
		for _, b := range ps {
			if b == 0 {
				ok = false
				break
			}
		}
		if ok {
			break
		}
	}
	em := append(append([]byte{0x00, 0x02}, ps...), 0x00)
	em = append(em, part...)
	m := new(big.Int).SetBytes(em)
	c := new(big.Int).Exp(m, big.NewInt(int64(pub.E)), pub.N)
	return c.FillBytes(make([]byte, kb)), nil
}

func upmDecryptPKCS1(priv *rsa.PrivateKey, block []byte) ([]byte, error) {
	kb := (priv.N.BitLen() + 7) / 8
	if len(block) != kb {
		return nil, errors.New("bad block size")
	}
	m := new(big.Int).Exp(new(big.Int).SetBytes(block), priv.D, priv.N)
	em := m.FillBytes(make([]byte, kb))
	if len(em) < 11 || em[0] != 0 || em[1] != 2 {
		return nil, errors.New("bad pkcs1 type")
	}
	pos := bytes.IndexByte(em[2:], 0)
	if pos < 8 {
		return nil, errors.New("bad pkcs1 separator")
	}
	return em[2+pos+1:], nil
}

func upmSignPKCS1(priv *rsa.PrivateKey, part []byte) ([]byte, error) {
	kb := (priv.N.BitLen() + 7) / 8
	if len(part) > kb-11 {
		return nil, errors.New("message too long")
	}
	ps := bytes.Repeat([]byte{0xff}, kb-len(part)-3)
	em := append(append([]byte{0x00, 0x01}, ps...), 0x00)
	em = append(em, part...)
	m := new(big.Int).SetBytes(em)
	s := new(big.Int).Exp(m, priv.D, priv.N)
	return s.FillBytes(make([]byte, kb)), nil
}

func upmChunks(b []byte, size int) [][]byte {
	var out [][]byte
	for i := 0; i < len(b); i += size {
		end := i + size
		if end > len(b) {
			end = len(b)
		}
		out = append(out, b[i:end])
	}
	return out
}

func upmUnpad(em []byte) ([]byte, error) {
	if len(em) < 11 || em[0] != 0 || (em[1] != 1 && em[1] != 2) {
		return nil, errors.New("bad RSA block type")
	}
	pos := bytes.IndexByte(em[2:], 0)
	if pos < 0 || pos+2 < 9 {
		return nil, errors.New("bad RSA padding separator")
	}
	return em[pos+2+1:], nil
}

// 客户端→服务端：用引擎私钥解密，再用服务端公钥加密
func (w *wasuUPM) requestToServer(body []byte) ([]byte, error) {
	raw := body
	if len(raw) == 0 || len(raw)%w.keyBytes != 0 {
		return nil, fmt.Errorf("len:%d/kb:%d", len(raw), w.keyBytes)
	}
	serverPub := w.getServerPub()
	if serverPub == nil {
		return nil, errors.New("server public key not learned")
	}
	var plain bytes.Buffer
	for _, block := range upmChunks(raw, w.keyBytes) {
		dec, err := upmDecryptPKCS1(w.clientKey, block)
		if err != nil {
			return nil, err
		}
		plain.Write(dec)
	}
	var out bytes.Buffer
	for _, part := range upmChunks(plain.Bytes(), w.maxPlain) {
		enc, err := upmEncryptPKCS1(serverPub, part)
		if err != nil {
			return nil, err
		}
		out.Write(enc)
	}
	return out.Bytes(), nil
}

// 服务端→客户端：用服务端公钥做公开指数幂解出明文，再用引擎私钥签名式加密
func (w *wasuUPM) responseToClient(body []byte) ([]byte, error) {
	raw := body
	if len(raw) == 0 || len(raw)%w.keyBytes != 0 {
		return nil, fmt.Errorf("resp len:%d/kb:%d", len(raw), w.keyBytes)
	}
	serverPub := w.getServerPub()
	if serverPub == nil {
		return nil, errors.New("server public key not learned")
	}
	nums := serverPub.N
	e := big.NewInt(int64(serverPub.E))
	kb := w.keyBytes
	var plain bytes.Buffer
	for _, block := range upmChunks(raw, kb) {
		c := new(big.Int).SetBytes(block)
		m := new(big.Int).Exp(c, e, nums)
		em := m.FillBytes(make([]byte, kb))
		part, err := upmUnpad(em)
		if err != nil {
			return nil, err
		}
		plain.Write(part)
	}
	// 18993 modify_price：只改 Msg 1104111 的价格/付费标记
	var obj map[string]any
	if err := json.Unmarshal(plain.Bytes(), &obj); err == nil && obj != nil {
		if w.modifyPrice(obj) {
			if b, err := json.Marshal(obj); err == nil {
				plain.Reset()
				plain.Write(b)
			}
		}
	}
	d := w.clientKey.D
	n := w.clientKey.N
	var out bytes.Buffer
	for _, part := range upmChunks(plain.Bytes(), w.maxPlain) {
		_ = d
		_ = n
		sig, err := upmSignPKCS1(w.clientKey, part)
		if err != nil {
			return nil, err
		}
		out.Write(sig)
	}
	return out.Bytes(), nil
}

func (w *wasuUPM) modifyPrice(obj map[string]any) bool {
	targets := []map[string]any{obj}
	if data, ok := obj["data"].(map[string]any); ok {
		targets = append(targets, data)
	}
	changed := false
	for _, t := range targets {
		if _, hasPrice := t["price"]; !hasPrice {
			if _, hasFee := t["isFee"]; !hasFee {
				continue
			}
		}
		for _, k := range []string{"price", "originalPrice"} {
			if _, ok := t[k]; ok {
				t[k] = float64(0)
				changed = true
			}
		}
		if _, ok := t["isFee"]; ok {
			t["isFee"] = 0
			changed = true
		}
		if _, ok := t["rateFee"]; ok {
			t["rateFee"] = false
			changed = true
		}
		if _, ok := t["orderWait"]; ok {
			t["orderWait"] = false
			changed = true
		}
	}
	return changed
}

func isWasuUPMHost(host string) bool {
	return host == "alfa-itf.upm.wasu.tv" || host == "alfa-itf.upmp.wasu.tv"
}

func (w *wasuUPM) OnRequest(req *http.Request) (*http.Request, *http.Response, RequestAction) {
	if req == nil || req.URL == nil || !isWasuUPMHost(req.URL.Hostname()) {
		return req, nil, RequestContinue
	}
	path := req.URL.Path
	if path != "/e" && path != "/p" {
		return req, nil, RequestContinue
	}
	if req.Body == nil || req.Body == http.NoBody {
		return req, nil, RequestContinue
	}
	body, err := io.ReadAll(io.LimitReader(req.Body, 2<<20))
	_ = req.Body.Close()
	if err != nil || len(body) == 0 {
		return req, nil, RequestContinue
	}
	trimmed := bytes.TrimSpace(body)
	if trimmed[0] == '{' || req.Header.Get("V") == "0" {
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
		return req, nil, RequestContinue
	}
	converted, err := w.requestToServer(body)
	if err != nil {
		log.Printf("wasu_upm: requestToServer err=%v", err)
		// 兼容老缓存/明文，原样转发
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
		return req, nil, RequestContinue
	}
	req.Body = io.NopCloser(bytes.NewReader(converted))
	req.ContentLength = int64(len(converted))
	req.Header.Set("Content-Length", strconv.Itoa(len(converted)))
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("V", "2")
	st := &upmState{converted: true, msg: req.Header.Get("Msg"), v: req.Header.Get("V")}
	req = req.WithContext(context.WithValue(req.Context(), upmCtxKey{}, st))
	return req, nil, RequestContinue
}

func (w *wasuUPM) OnResponse(resp *http.Response) (*http.Response, ResponseAction) {
	if resp == nil || resp.Request == nil || resp.Request.URL == nil || !isWasuUPMHost(resp.Request.URL.Hostname()) {
		return resp, ResponseContinue
	}
	path := resp.Request.URL.Path
	if resp.Body == nil || resp.Body == http.NoBody {
		return resp, ResponseContinue
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()
	if err != nil || len(body) == 0 {
		return resp, ResponseContinue
	}
	if path == "/um" {
		var obj map[string]any
		if err := json.Unmarshal(body, &obj); err == nil {
			if pub, ok := obj["publicKey"].(string); ok && pub != "" {
				log.Printf("wasu_upm: /um ident=%v origPub=%s clientPub=%s", obj["identification"], pub, w.clientPub)
				if err := w.setServerPub(wasuServerPub18993); err == nil {
					obj["publicKey"] = w.clientPub
					obj["encryptV"] = 2
					if b, err := json.Marshal(obj); err == nil {
						body = b
						resp.Header.Set("V", resp.Request.Header.Get("V"))
					}
				}
			}
		}
		resp.Body = io.NopCloser(bytes.NewReader(body))
		resp.ContentLength = int64(len(body))
		resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
		return resp, ResponseContinue
	}
	st, _ := resp.Request.Context().Value(upmCtxKey{}).(*upmState)
	if st == nil || !st.converted || resp.StatusCode >= 300 {
		resp.Body = io.NopCloser(bytes.NewReader(body))
		resp.ContentLength = int64(len(body))
		return resp, ResponseContinue
	}
	out, err := w.responseToClient(body)
	if err != nil {
		log.Printf("wasu_upm: responseToClient err=%v", err)
		resp.Body = io.NopCloser(bytes.NewReader(body))
		resp.ContentLength = int64(len(body))
		return resp, ResponseContinue
	}
	resp.Body = io.NopCloser(bytes.NewReader(out))
	resp.ContentLength = int64(len(out))
	resp.Header.Set("Content-Length", strconv.Itoa(len(out)))
	resp.Header.Set("V", "2")
	return resp, ResponseContinue
}
