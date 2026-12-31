package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// [no-store v1.7.1.3] 每一类响应都必须带禁用缓存头, 且不能破坏 SSE 的 Flusher。
func TestNoStoreEveryResponse(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/events" {
			if _, ok := w.(http.Flusher); !ok {
				t.Errorf("Flusher 丢失: %s", r.URL.Path)
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/target", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	h := noStore(inner)
	for _, path := range []string{"/", "/index.html", "/assets/index-abc.js",
		"/plugin_proxy/runhooks/", "/api/health", "/events", "/redirect"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if got := rec.Header().Get("Cache-Control"); got != noStoreValue {
			t.Errorf("%s Cache-Control = %q, want %q", path, got, noStoreValue)
		}
		if got := rec.Header().Get("Pragma"); got != "no-cache" {
			t.Errorf("%s Pragma = %q", path, got)
		}
		if got := rec.Header().Get("Expires"); got != "0" {
			t.Errorf("%s Expires = %q", path, got)
		}
	}
}

func TestNoStoreOnLanAndMainServers(t *testing.T) {
	// 两个 Server 构造路径都必须挂上 noStore。
	for name, srv := range map[string]*http.Server{
		"main": NewServer("127.0.0.1:0", Deps{Version: "test"}),
		"lan":  NewLanServer("127.0.0.1:0", Deps{Version: "test", Keys: nil}),
	} {
		rec := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		if got := rec.Header().Get("Cache-Control"); got != noStoreValue {
			t.Errorf("%s server Cache-Control = %q", name, got)
		}
	}
}
