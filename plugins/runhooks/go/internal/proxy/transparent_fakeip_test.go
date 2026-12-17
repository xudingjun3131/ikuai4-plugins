package proxy

import (
	"context"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTransparentRequestHostUsesDomainNotFakeIP(t *testing.T) {
	req := httptest.NewRequest("GET", "http://www.example.com/path", nil)
	req.Host = "www.example.com"
	got := transparentRequestHost(req, "", "198.18.0.1", 443)
	if got != "www.example.com:443" {
		t.Fatalf("got %q, want real domain instead of fake-ip", got)
	}
	req = httptest.NewRequest("GET", "http://198.18.0.1/path", nil)
	req.Host = "198.18.0.1"
	got = transparentRequestHost(req, "sni.example.org", "198.18.0.1", 443)
	if got != "sni.example.org:443" {
		t.Fatalf("SNI fallback got %q", got)
	}
	got = transparentRequestHost(req, "", "198.18.0.1", 443)
	if got != "198.18.0.1:443" {
		t.Fatalf("IP-only target got %q", got)
	}
}

func TestRejectFakeIPDirect(t *testing.T) {
	calls := 0
	next := func(ctx context.Context, network, addr string) (net.Conn, error) {
		calls++
		return nil, nil
	}
	dial := rejectFakeIPDirect(next)
	for _, addr := range []string{"198.18.0.1:443", "198.18.255.254:80"} {
		if _, err := dial(context.Background(), "tcp", addr); err == nil || !strings.Contains(err.Error(), "direct fallback forbidden") {
			t.Fatalf("%s should reject direct fake-ip, err=%v", addr, err)
		}
	}
	if calls != 0 {
		t.Fatalf("fake-ip reached direct dialer %d times", calls)
	}
	if _, err := dial(context.Background(), "tcp", "127.0.0.1:80"); err != nil {
		t.Fatalf("loopback should pass: %v", err)
	}
	if calls != 1 {
		t.Fatalf("normal target calls=%d", calls)
	}
	t.Setenv("RUNHOOKS_FAKEIP_RANGE", "198.19.1.0/24")
	if _, err := dial(context.Background(), "tcp", "198.19.1.8:443"); err == nil {
		t.Fatal("custom fake-ip range should reject")
	}
	if _, err := dial(context.Background(), "tcp", "198.18.0.1:443"); err != nil {
		t.Fatalf("outside custom range should pass: %v", err)
	}
}
