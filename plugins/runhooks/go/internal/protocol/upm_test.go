package protocol

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
)

// [v1.7.4.5] 回归：引擎重启后未见过 /um 响应时，/e 请求也必须能立即转换，
// 不得因 serverPub=nil 原样透传导致上游返回 470 CRYPT_FAIL。
func TestUPMFixedServerKeyAtStartup(t *testing.T) {
	h := NewUPMHandler()
	if h.getServerPub() == nil {
		t.Fatal("serverPub must be initialized from fixed wasuServerPub18993 at startup")
	}

	// 客户端用引擎下发的 clientPub 加密一段明文（<= 512 位 PKCS1 单块）
	plain := []byte(`{"msg":"1104111","price":990}`)
	body, err := upmEncryptPKCS1(&h.clientKey.PublicKey, plain)
	if err != nil {
		t.Fatalf("encrypt client body: %v", err)
	}
	req, _ := http.NewRequest(http.MethodPost, "https://alfa-itf.upm.wasu.tv/e", bytes.NewReader(body))
	req.Header.Set("V", "2")
	req.Header.Set("Msg", "1104111")

	nreq, resp, act := h.OnRequest(req)
	if nreq == nil || resp != nil || act != RequestContinue {
		t.Fatalf("unexpected OnRequest result req=%v resp=%v act=%v", nreq, resp, act)
	}
	if nreq.Header.Get("Accept-Encoding") != "identity" {
		t.Fatalf("converted request must force Accept-Encoding=identity, got %q", nreq.Header.Get("Accept-Encoding"))
	}
	out, _ := io.ReadAll(nreq.Body)
	if len(out) != h.keyBytes {
		t.Fatalf("converted body size=%d want %d", len(out), h.keyBytes)
	}
	if bytes.Equal(out, body) {
		t.Fatal("request body was not converted (server public key not applied)")
	}
	if strings.TrimSpace(nreq.Header.Get("V")) != "2" {
		t.Fatalf("V header=%q", nreq.Header.Get("V"))
	}
}
