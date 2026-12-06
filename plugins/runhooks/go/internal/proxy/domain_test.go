package proxy

import (
	"net/http"
	"net/url"
	"testing"
)

func reqFor(host, rawURL string) *http.Request {
	u, _ := url.Parse(rawURL)
	return &http.Request{Host: host, URL: u, Method: "GET"}
}

func Test_DomainOf(t *testing.T) {
	cases := []struct {
		name, host, rawURL, sni, want string
	}{
		{"显式代理域名", "api.example.com", "http://api.example.com/a", "", "api.example.com"},
		{"透明 HTTP Host 头是域名", "www.baidu.com", "http://1.2.3.4:80/a", "", "www.baidu.com"},
		{"透明 HTTPS 只靠 SNI", "1.2.3.4:443", "https://1.2.3.4:443/a", "www.example.com", "www.example.com"},
		{"Host 是 IP 时退回 URL 域名", "1.2.3.4:80", "http://cdn.example.org/a", "", "cdn.example.org"},
		{"带端口域名", "WWW.Example.COM:443", "https://1.2.3.4:443/", "", "www.example.com"},
		{"尾部点", "www.example.com.", "https://1.2.3.4/", "", "www.example.com"},
		{"IPv6 目标无域名", "[2001:db8::1]:443", "https://[2001:db8::1]:443/", "", ""},
		{"纯 IP 无域名", "1.2.3.4:443", "https://1.2.3.4:443/", "", ""},
		{"SNI 优先于空 Host", "", "https://1.2.3.4/", "api.foo.cn", "api.foo.cn"},
	}
	for _, c := range cases {
		got := domainOf(reqFor(c.host, c.rawURL), c.sni)
		if got != c.want {
			t.Errorf("%s: domainOf = %q, want %q", c.name, got, c.want)
		}
	}
	if got := domainOf(nil, "sni.example.com"); got != "sni.example.com" {
		t.Errorf("nil req + SNI = %q", got)
	}
}
