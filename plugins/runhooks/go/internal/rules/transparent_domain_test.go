package rules

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// [transparent-domain] 透明路径下 req.URL.Host 被写成原始目标 IP，
// 规则匹配必须仍按 Host 头里的真实域名走，否则 host 过滤型规则永不命中。
func Test_matchHostOf_prefers_real_host_header(t *testing.T) {
	u, _ := url.Parse("https://36.110.136.78:443/archive/wap/gdjy/index.action")
	req := &http.Request{
		Host: "my.chsi.com.cn",
		URL:  u,
	}
	if got := matchHostOf(req); got != "my.chsi.com.cn" {
		t.Fatalf("matchHostOf = %q, want my.chsi.com.cn", got)
	}
}

func Test_matchHostOf_falls_back_to_url_for_plain_ip(t *testing.T) {
	u, _ := url.Parse("https://36.110.136.78:443/x")
	req := &http.Request{Host: "36.110.136.78", URL: u}
	if got := matchHostOf(req); got != "36.110.136.78" {
		t.Fatalf("matchHostOf = %q, want IP", got)
	}
}

// 带 host 过滤的响应改写规则，在「URL 是 IP / Host 是域名」的透明请求上应命中。
func Test_host_scoped_body_replace_matches_transparent_request(t *testing.T) {
	rule := Rule{
		ID:      "imp-666",
		Type:    TypeBodyReplace,
		Enabled: true,
		Match:   Match{Host: "my.chsi.com.cn"},
		BodyReplace: &BodyReplace{
			Phase: "response",
			From:  `"yxmc":"[^"]*"`,
			To:    `"yxmc":"上海大学"`,
			Regex: true,
		},
	}
	c, err := NewChain(t.TempDir())
	if err != nil {
		t.Fatalf("NewChain: %v", err)
	}
	if err := c.Save([]Rule{rule}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	u, _ := url.Parse("https://36.110.136.78:443/archive/wap/gdjy/index.action")
	req := &http.Request{Host: "my.chsi.com.cn", URL: u, Method: "GET"}
	resp := &http.Response{
		Status:     "200 OK",
		StatusCode: 200,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewBufferString(`{"yxmc":"湖南科技大学"}`)),
		Request:    req,
	}
	out, _ := c.OnResponse(resp)
	if out == nil {
		t.Fatal("OnResponse returned nil")
	}
	b, err := io.ReadAll(out.Body)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if !strings.Contains(string(b), `"yxmc":"上海大学"`) {
		t.Fatalf("body not rewritten: %s", b)
	}
}
