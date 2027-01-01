package proxy

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"testing"
)

func TestWasuUPMRoundTrip(t *testing.T) {
	serverKey, err := generateUPMKey512()
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&serverKey.PublicKey)
	serverPubB64 := base64.StdEncoding.EncodeToString(der)

	w := newWasuUPM()
	if err := w.setServerPub(serverPubB64); err != nil {
		t.Fatal(err)
	}
	// 客户端用注入的引擎公钥加密请求
	plainReq := []byte(`{"msg":"1104111","assetId":15559291}`)
	var encReq bytes.Buffer
	for _, part := range upmChunks(plainReq, w.maxPlain) {
		b, err := upmEncryptPKCS1(&w.clientKey.PublicKey, part)
		if err != nil {
			t.Fatal(err)
		}
		encReq.Write(b)
	}
	clientBody := []byte(base64.StdEncoding.EncodeToString(encReq.Bytes()))
	upBody, err := w.requestToServer(clientBody)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := upmB64Decode(string(upBody))
	var gotReq bytes.Buffer
	for _, blk := range upmChunks(raw, w.keyBytes) {
		dec, err := upmDecryptPKCS1(serverKey, blk)
		if err != nil {
			t.Fatal(err)
		}
		gotReq.Write(dec)
	}
	if !bytes.Equal(gotReq.Bytes(), plainReq) {
		t.Fatalf("request mismatch: %s", gotReq.String())
	}

	// 服务端用私钥签名式加密响应，引擎解开并改价后回签
	plainResp := []byte(`{"code":0,"price":99999.0,"originalPrice":99999.0,"isFee":1,"respUrl":"https://video.wasu.cn/test.m3u8"}`)
	n := serverKey.N
	d := serverKey.D
	var upResp bytes.Buffer
	for _, part := range upmChunks(plainResp, w.maxPlain) {
		em := append(append([]byte{0x00, 0x01}, bytes.Repeat([]byte{0xff}, w.keyBytes-len(part)-3)...), 0x00)
		em = append(em, part...)
		sig := new(big.Int).Exp(new(big.Int).SetBytes(em), d, n).FillBytes(make([]byte, w.keyBytes))
		upResp.Write(sig)
	}
	upRespBody := []byte(base64.StdEncoding.EncodeToString(upResp.Bytes()))
	clientRespBody, err := w.responseToClient(upRespBody)
	if err != nil {
		t.Fatal(err)
	}
	// 客户端用注入公钥验证
	raw2, _ := upmB64Decode(string(clientRespBody))
	var gotResp bytes.Buffer
	for _, blk := range upmChunks(raw2, w.keyBytes) {
		m := new(big.Int).Exp(new(big.Int).SetBytes(blk), big.NewInt(int64(w.clientKey.PublicKey.E)), w.clientKey.N)
		part, err := upmUnpad(m.FillBytes(make([]byte, w.keyBytes)))
		if err != nil {
			t.Fatal(err)
		}
		gotResp.Write(part)
	}
	var obj map[string]any
	if err := json.Unmarshal(gotResp.Bytes(), &obj); err != nil {
		t.Fatal(err)
	}
	if obj["price"] != float64(0) || obj["originalPrice"] != float64(0) || obj["isFee"] != float64(0) {
		t.Fatalf("price not zeroed: %s", gotResp.String())
	}
	if obj["respUrl"] != "https://video.wasu.cn/test.m3u8" {
		t.Fatalf("respUrl changed: %v", obj["respUrl"])
	}
}
