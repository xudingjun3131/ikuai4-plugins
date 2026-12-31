package main

import (
	"errors"
	"strings"
	"testing"
)

// [v1.0.32.1] 自检 URL 可配置: 请求参数优先于环境变量, 环境变量优先于默认。
func TestSelfProxy_ResolveSelfCheckURL_Priority(t *testing.T) {
	t.Setenv("OC_SELF_CHECK_URL", "https://env.example.com")
	if got := resolveSelfCheckURL("https://req.example.com/x"); got != "https://req.example.com/x" {
		t.Fatalf("请求参数应最高优先: %s", got)
	}
	if got := resolveSelfCheckURL(""); got != "https://env.example.com" {
		t.Fatalf("空请求参数应回落到环境变量: %s", got)
	}
	t.Setenv("OC_SELF_CHECK_URL", "")
	if got := resolveSelfCheckURL(""); got != "https://www.google.com/generate_204" {
		t.Fatalf("全空应回落默认: %s", got)
	}
}

func TestSelfProxy_ValidateSelfCheckURL(t *testing.T) {
	for _, ok := range []string{"", "https://www.google.com/generate_204", "http://10.10.10.7:8080/ok"} {
		if err := validateSelfCheckURL(ok); err != nil {
			t.Errorf("合法地址被拒 %q: %v", ok, err)
		}
	}
	for _, bad := range []string{"ftp://x/y", "//no-scheme", "www.baidu.com", "javascript:alert(1)"} {
		if err := validateSelfCheckURL(bad); err == nil {
			t.Errorf("非法地址被放行 %q", bad)
		}
	}
}

func TestSelfProxy_ClassifySelfCheckError(t *testing.T) {
	cases := map[string]string{
		"Get https://www.baidu.com: EOF":                      "eof_peer_closed",
		"context deadline exceeded (Client.Timeout exceeded)": "timeout",
		"net/http: TLS handshake timeout":                     "tls",
		"dial tcp: lookup www.baidu.com: no such host":        "dns",
		"dial tcp 127.0.0.1:1: connect: connection refused":   "refused",
		"HTTP 502":       "http_status",
		"something else": "other",
	}
	for msg, want := range cases {
		if got := classifySelfCheckError(errors.New(msg)); got != want {
			t.Errorf("%q: got %s want %s", msg, got, want)
		}
	}
	if classifySelfCheckError(nil) != "none" {
		t.Error("nil 应归为 none")
	}
	// EOF 优先于其它关键字, 保证 QA 台 4/4 EOF 被稳定归类
	if got := classifySelfCheckError(errors.New("TLS handshake: EOF")); !strings.HasPrefix(got, "eof") {
		t.Errorf("EOF 应优先: %s", got)
	}
}