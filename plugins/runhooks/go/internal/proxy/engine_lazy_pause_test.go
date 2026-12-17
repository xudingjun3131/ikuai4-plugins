package proxy_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/GitterBois/runhooks/internal/proxy"
	"github.com/GitterBois/runhooks/internal/script"
	"github.com/GitterBois/runhooks/internal/store"
)

func newSlowChunkOrigin(t *testing.T, chunks, chunkBytes int, delay time.Duration) (*httptest.Server, <-chan time.Time) {
	t.Helper()
	lastWrite := make(chan time.Time, chunks)
	body := strings.Repeat("x", chunkBytes)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(chunks*chunkBytes))
		w.Header().Set("Content-Type", "video/mp4")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		for i := 0; i < chunks; i++ {
			_, _ = io.WriteString(w, body)
			if flusher != nil {
				flusher.Flush()
			}
			lastWrite <- time.Now()
			time.Sleep(delay)
		}
	}))
	t.Cleanup(origin.Close)
	return origin, lastWrite
}

func proxyClient(t *testing.T, proxyURL string) *http.Client {
	t.Helper()
	u, _ := url.Parse(proxyURL)
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u)}, Timeout: 5 * time.Second}
}

func Test_Engine_ResponseScriptGuardKeepsStreaming(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := `function onResponse(flow){ if (flow.request.url.indexOf('/never-match') < 0) return; flow.response.body='PATCHED'; }`
	if err := os.WriteFile(filepath.Join(dir, "scripts", "guard.js"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	runner, err := script.NewRunner(dir, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	eng, sink, _ := setupEngine(t, 1, proxy.HookSlots{Script: runner})
	proxyURL, stop := startProxy(t, eng)
	defer stop()
	origin, lastWrite := newSlowChunkOrigin(t, 8, 64<<10, 40*time.Millisecond)
	client := proxyClient(t, proxyURL)
	resp, err := client.Get(origin.URL + "/movie.mp4")
	if err != nil {
		t.Fatal(err)
	}
	headerAt := time.Now()
	got, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	var originLast time.Time
	for len(lastWrite) > 0 {
		originLast = <-lastWrite
	}
	if err != nil || len(got) != 8*(64<<10) {
		t.Fatalf("body len=%d err=%v", len(got), err)
	}
	// 若脚本仍预先 io.ReadAll，client.Get 只能在 origin 全部写完后返回。
	if !originLast.IsZero() && !headerAt.Before(originLast.Add(20*time.Millisecond)) {
		t.Fatalf("脚本 guard 仍全量缓冲：headers=%v originLast=%v", headerAt, originLast)
	}
	if len(sink.List(store.Filter{})) != 1 {
		t.Fatal("记录模式应保留 1 条会话")
	}
}

func Test_Engine_ProxyOnlySkipsSnapshotsButKeepsHooks(t *testing.T) {
	hooks := &countingHooks{}
	eng, sink, _ := setupEngine(t, 1, proxy.HookSlots{Rules: hooks})
	sink.SetCapturePaused(true)
	proxyURL, stop := startProxy(t, eng)
	defer stop()
	origin, lastWrite := newSlowChunkOrigin(t, 8, 64<<10, 40*time.Millisecond)
	client := proxyClient(t, proxyURL)
	resp, err := client.Get(origin.URL + "/proxy-only.mp4")
	if err != nil {
		t.Fatal(err)
	}
	headerAt := time.Now()
	got, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	var originLast time.Time
	for len(lastWrite) > 0 {
		originLast = <-lastWrite
	}
	if err != nil || len(got) != 8*(64<<10) {
		t.Fatalf("body len=%d err=%v", len(got), err)
	}
	if !originLast.IsZero() && !headerAt.Before(originLast.Add(20*time.Millisecond)) {
		t.Fatalf("只代理仍等完整响应：headers=%v originLast=%v", headerAt, originLast)
	}
	if got := sink.List(store.Filter{}); len(got) != 0 {
		t.Fatalf("只代理落库 %d 条", len(got))
	}
	if hooks.reqN.Load() == 0 || hooks.respN.Load() == 0 {
		t.Fatal("只代理误停用了 hook")
	}

	sink.SetCapturePaused(false)
	resp2, err := client.Get(origin.URL + "/record-again.mp4")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp2.Body)
	_ = resp2.Body.Close()
	waitFlows(t, sink, 1)
}

func Test_Engine_ProxyOnlyStillRewritesWithoutRecording(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scripts", "set.js"), []byte(`function onResponse(flow){flow.response.body='PATCHED';}`), 0o644); err != nil {
		t.Fatal(err)
	}
	runner, err := script.NewRunner(dir, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	eng, sink, _ := setupEngine(t, 1<<20, proxy.HookSlots{Script: runner})
	sink.SetCapturePaused(true)
	proxyURL, stop := startProxy(t, eng)
	defer stop()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ORIGINAL") }))
	defer origin.Close()
	client := proxyClient(t, proxyURL)
	resp, err := client.Get(origin.URL)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(got) != "PATCHED" {
		t.Fatalf("只代理改写失效 body=%q", got)
	}
	if got := sink.List(store.Filter{}); len(got) != 0 {
		t.Fatalf("只代理改写后仍落库 %d 条", len(got))
	}
}
