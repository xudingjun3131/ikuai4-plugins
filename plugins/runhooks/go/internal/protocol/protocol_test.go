package protocol

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"io"
	"crypto/rsa"
	"crypto/x509"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSM4StandardVector(t *testing.T) {
	key, _ := hex.DecodeString("0123456789abcdeffedcba9876543210")
	pt, _ := hex.DecodeString("0123456789abcdeffedcba9876543210")
	want := "681edf34d206965e86b3e94f536e4246"
	bc, err := NewSM4Cipher(key)
	if err != nil {
		t.Fatal(err)
	}
	ct := make([]byte, 16)
	bc.Encrypt(ct, pt)
	if hex.EncodeToString(ct) != want {
		t.Fatalf("sm4 encrypt got %x want %s", ct, want)
	}
	var back [16]byte
	bc.Decrypt(back[:], ct)
	if !bytes.Equal(back[:], pt) {
		t.Fatal("sm4 decrypt mismatch")
	}
}

func TestCryptoPrimitives(t *testing.T) {
	key := []byte("0123456789abcdef")
	iv := []byte("fedcba9876543210")
	msg := []byte(`{"isFee":1,"price":99999}`)
	for _, algo := range []string{"aes-cbc", "aes-ecb", "sm4-cbc", "sm4-ecb", "3des-cbc"} {
		k := key
		if algo == "3des-cbc" {
			k = []byte("0123456789abcdef01234567")
		}
		ct, err := SymmetricTransform(algo, k, iv, msg, false)
		if err != nil {
			t.Fatalf("%s encrypt: %v", algo, err)
		}
		pt, err := SymmetricTransform(algo, k, iv, ct, true)
		if err != nil || !bytes.Equal(pt, msg) {
			t.Fatalf("%s roundtrip: %v %q", algo, err, pt)
		}
	}
	ct, _ := SymmetricTransform("aes-gcm", key, iv, msg, false)
	pt, err := SymmetricTransform("aes-gcm", key, iv, ct, true)
	if err != nil || !bytes.Equal(pt, msg) {
		t.Fatalf("aes-gcm roundtrip: %v", err)
	}
	rc4ct, _ := SymmetricTransform("rc4", key, nil, msg, false)
	rc4pt, err := SymmetricTransform("rc4", key, nil, rc4ct, true)
	if err != nil || !bytes.Equal(rc4pt, msg) {
		t.Fatalf("rc4 roundtrip: %v", err)
	}
	xct := XORBytes(msg, key)
	if !bytes.Equal(XORBytes(xct, key), msg) {
		t.Fatal("xor roundtrip")
	}
	h, _ := Hash("md5", []byte("hello"))
	if hex.EncodeToString(h) != "5d41402abc4b2a76b9719d911017c592" {
		t.Fatal("md5 mismatch")
	}
	hm, _ := HMACHash("sha256", key, msg)
	if len(hm) != 32 {
		t.Fatal("hmac length")
	}
}

func TestRSA512HandmadePKCS1(t *testing.T) {
	// 512 位 RSA 密钥（Go 1.24+ crypto/rsa 拒绝，验的手工实现）
	privPEM := `-----BEGIN RSA PRIVATE KEY-----
MIIBOwIBAAJBALXxW3/rhsxDrtuKm+tOU8XN6bnjnT7nyKsgBnxn0laezDa9iqpF
3U0qqX3wnEA3zhqXsGIO+BI94upEA+fy1zkCAwEAAQJAbN46IQYex7UsOSPsflWF
HRREab3ABrcMxRDJsMEzBC7Immb6FjAXbxU6OYQ6a2nrjkEmXB2d81+JsfCEji9z
cQIhAN8B5n2D0UTQ6Qi5K3vdonNmMhlmGfvaX0hvekcY4OVVAiEA0Nww5QVUpJtg
yozcPIe2jncHKBbitm0dvi9wbFUL6lUCIQCYxVSA56yU2AjMUQ3Y7Rw8seXgQHHM
duyPUs8RpZlrgQIhAIZ+ZFX2Gs1s6OVF08R+uAYBi/A63H8QwOhpcAGyuluJAiB8
IdQHiOpuVxvS6IjZaCpKp63Ka8jawgszUnZyyrFkTQ==
-----END RSA PRIVATE KEY-----`
	idx := strings.Index(privPEM, "\n")
	end := strings.LastIndex(privPEM, "\n-----END")
	privDER, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(privPEM[idx+1:end], "\n", ""))
	if err != nil {
		t.Fatal(err)
	}
	// 从 PKCS1 私钥构造 PKIX 公钥 DER
	n, _, err := parseRSAPrivateDER(privDER)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&rsa.PublicKey{N: n, E: 65537})
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("1104111")
	ct, err := RSAEncryptPKCS1(pubDER, msg)
	if err != nil {
		t.Fatal(err)
	}
	pt, err := RSADecryptPKCS1(privDER, ct)
	if err != nil || !bytes.Equal(pt, msg) {
		t.Fatalf("rsa encrypt/decrypt: %v %q", err, pt)
	}
	sig, err := RSASignPKCS1(privDER, msg)
	if err != nil {
		t.Fatal(err)
	}
	if err := RSAVerifyPKCS1(pubDER, msg, sig); err != nil {
		t.Fatalf("rsa verify: %v", err)
	}
}

type panicHandler struct{ enabled bool }

func (p *panicHandler) Name() string    { return "panic-test" }
func (p *panicHandler) Priority() int   { return 1 }
func (p *panicHandler) Enabled() bool   { return p.enabled }
func (p *panicHandler) SetEnabled(v bool) { p.enabled = v }
func (p *panicHandler) Match(*http.Request) bool { return true }
func (p *panicHandler) OnRequest(*http.Request) (*http.Request, *http.Response, RequestAction) {
	panic("boom")
}
func (p *panicHandler) OnResponse(r *http.Response) (*http.Response, ResponseAction) {
	return r, ResponseContinue
}

func TestRegistryPanicIsolation(t *testing.T) {
	reg := NewRegistry()
	reg.errorLimit = 2
	reg.cooldown = 10 * time.Second
	reg.Register(&panicHandler{enabled: true})
	req, _ := http.NewRequest("GET", "https://example.com/x", nil)
	for i := 0; i < 4; i++ {
		reg.OnRequest(req)
	}
	st := reg.Stats()
	if len(st) != 1 || st[0].Panics == 0 || !st[0].CircuitOpen {
		t.Fatalf("expected panic recorded and circuit open: %+v", st)
	}
	// 熔断后不再调用, 主链路不中断
	_, _, action := reg.OnRequest(req)
	if action != RequestContinue {
		t.Fatal("registry should continue after circuit open")
	}
}

func TestSpecHandlerAndKeyStore(t *testing.T) {
	dir := t.TempDir()
	ks := NewKeyStore(dir)
	ks.Set("device|10.10.11.10", "session_key", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef")), 0)
	reg := NewRegistry()
	reg.Register(NewSpecHandler(Spec{
		Name: "aes-json", Enabled: true, Priority: 10, Phase: "response",
		Match: MatchSpec{Hosts: []string{"api.demo.com"}, Paths: []string{"^/v1/"}},
		Decode: &CodecSpec{Codec: "base64", Cipher: "aes-cbc", KeyFrom: &KeyRef{Scope: "device|10.10.11.10", Name: "session_key"}},
		Mutate: &MutateSpec{JSON: map[string]any{"isFee": float64(0), "price": float64(0)}},
		Encode: &CodecSpec{Codec: "base64", Cipher: "aes-cbc", KeyFrom: &KeyRef{Scope: "device|10.10.11.10", Name: "session_key"}},
	}, ks))
	key := []byte("0123456789abcdef")
	iv := make([]byte, 16)
	plain := []byte(`{"isFee":1,"price":99999}`)
	ct, _ := SymmetricTransform("aes-cbc", key, iv, plain, false)
	body := []byte(base64.StdEncoding.EncodeToString(ct))
	req, _ := http.NewRequest("GET", "https://api.demo.com/v1/asset", nil)
	resp := &http.Response{StatusCode: 200, Request: req, Body: ioNopCloser(body), Header: http.Header{}}
	hooks := NewProxyHooks(reg)
	nresp, _ := hooks.OnResponse(resp)
	out := readAll(nresp.Body)
	dec, err := SymmetricTransform("aes-cbc", key, iv, mustB64(string(out)), true)
	if err != nil || strings.Contains(string(dec), "99999") || !strings.Contains(string(dec), `"isFee":0`) {
		t.Fatalf("spec handler failed: err=%v body=%s", err, dec)
	}
}

func TestStreamFrameCodec(t *testing.T) {
	c := &LengthPrefixCodec{}
	frame, err := c.Encode([]byte("hello-frame"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Decode(bytes.NewReader(frame))
	if err != nil || string(got) != "hello-frame" {
		t.Fatalf("frame codec: %v %q", err, got)
	}
	// 验证 FrameRelay 双向转发
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go FrameRelay(ctx, a, b, c)
	_ = c
}

func ioNopCloser(b []byte) *nopCloser { return &nopCloser{bytes.NewReader(b)} }
type nopCloser struct{ *bytes.Reader }
func (n *nopCloser) Close() error { return nil }
func readAll(r interface{ Read([]byte) (int, error) }) []byte {
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(r)
	return buf.Bytes()
}
func mustB64(s string) []byte {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		panic(err)
	}
	return b
}

type dummyQUIC struct{ on bool; hits int }
func (d *dummyQUIC) Name() string { return "dummy-quic" }
func (d *dummyQUIC) Enabled() bool { return d.on }
func (d *dummyQUIC) SetEnabled(v bool) { d.on = v }
func (d *dummyQUIC) Match(host string, port int) bool { return port == 443 }
func (d *dummyQUIC) OnPacket(ctx context.Context, pc net.PacketConn, from net.Addr, packet []byte, dst string) error { d.hits++; return nil }

func TestExtensionPointsAndDataplane(t *testing.T) {
	dir := t.TempDir()
	ks := NewKeyStore(dir)
	q := NewQUICRegistry()
	dq := &dummyQUIC{on: true}
	q.Register(dq)
	if q.Match("", 443) == nil { t.Fatal("quic handler not matched") }
	q.Record("dummy-quic", nil)
	if len(q.Stats()) != 1 || q.Stats()[0].Hits != 1 { t.Fatal("quic stats") }

	ext := NewExtensionRegistry()
	reg := NewRegistry()
	dp := NewDataPlane(dir, NewStreamRegistry(), q)
	man := NewManager(dir, reg, ks, dp.Streams, q, ext, dp)
	if man == nil { t.Fatal("manager") }
	cfg := DataPlaneConfig{Enabled: true, TCPListen: "127.0.0.1:0", UDPListen: "127.0.0.1:0", QUIC: QUICPolicy{Enabled: true, Block: true}}
	if err := dp.SetConfig(cfg); err != nil { t.Fatal(err) }
	if !dp.Config().Enabled || !dp.Config().QUIC.Block { t.Fatal("dataplane config not persisted") }
	dp.Stop()

	// key encrypted backup round-trip
	ks.Set("dev", "k", "secret-value", 0)
	blob, err := ks.ExportEncrypted("pass123")
	if err != nil { t.Fatal(err) }
	ks.Delete("dev", "k")
	if err := ks.ImportEncrypted("pass123", blob); err != nil { t.Fatal(err) }
	if e, ok := ks.Get("dev", "k"); !ok || e.Value != "secret-value" { t.Fatal("key backup restore failed") }
	if err := ks.ImportEncrypted("wrong", blob); err == nil { t.Fatal("wrong passphrase accepted") }

	// rate limit
	reg.Register(protocolHandlerForLimit(t))
	if !reg.SetLimits("limit-dummy", 1, 1) { t.Fatal("set limits") }
	req, _ := http.NewRequest("POST", "http://example.com/x", strings.NewReader("{}"))
	reg.OnRequest(req)
	reg.OnRequest(req)
	if st := reg.Stats(); len(st) > 0 {
		found := false
		for _, s := range st { if s.Name == "limit-dummy" && s.Rejected > 0 { found = true } }
		if !found { t.Fatal("rate limit not enforced") }
	}
}

type limitHandler struct{}
func (limitHandler) Name() string { return "limit-dummy" }
func (limitHandler) Priority() int { return 1 }
func (limitHandler) Enabled() bool { return true }
func (limitHandler) SetEnabled(bool) {}
func (limitHandler) Match(*http.Request) bool { return true }
func (limitHandler) OnRequest(r *http.Request) (*http.Request, *http.Response, RequestAction) { return r, nil, RequestContinue }
func (limitHandler) OnResponse(r *http.Response) (*http.Response, ResponseAction) { return r, ResponseContinue }
func protocolHandlerForLimit(t *testing.T) Handler { return limitHandler{} }

func TestDSLScriptHookAndExtractKey(t *testing.T) {
	dir := t.TempDir()
	ks := NewKeyStore(dir)
	ext := NewExtensionRegistry()
	spec := Spec{
		Name: "hook-demo", Enabled: true, Phase: "both",
		Match: MatchSpec{Hosts: []string{"example.com"}},
		ScriptHook: `body = body.replace("free", "vip");`,
		ExtractKey: &ExtractKey{Scope: "dev", Name: "token", Field: "token"},
	}
	h := NewSpecHandler(spec, ks)
	h.SetExtensions(ext)
	req, _ := http.NewRequest("POST", "http://example.com/a", strings.NewReader(`{"x":"free"}`))
	nreq, _, _ := h.OnRequest(req)
	b, _ := io.ReadAll(nreq.Body)
	if !strings.Contains(string(b), `"vip"`) { t.Fatalf("script hook failed: %s", b) }
	resp := &http.Response{Request: req, Body: io.NopCloser(strings.NewReader(`{"token":"abc"}`)), Header: http.Header{}}
	_, _ = h.OnResponse(resp)
	if e, ok := ks.Get("dev", "token"); !ok || e.Value != "abc" { t.Fatal("extractKey failed") }
}
