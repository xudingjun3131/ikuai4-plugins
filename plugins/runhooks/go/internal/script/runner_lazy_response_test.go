package script_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/GitterBois/runhooks/internal/script"
)

type responseReadCounter struct {
	r io.Reader
	n int64
}

func (c *responseReadCounter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}
func (c *responseReadCounter) Close() error { return nil }

func lazyResponse(body string, counter *responseReadCounter) *http.Response {
	req, _ := http.NewRequest(http.MethodGet, "https://example.com/asset.mp4", nil)
	return &http.Response{
		StatusCode:    http.StatusOK,
		Header:        http.Header{"Content-Encoding": []string{"gzip"}, "Content-Length": []string{"9"}},
		Body:          counter,
		ContentLength: 9,
		Request:       req,
	}
}

func TestRunner_ResponseGuardDoesNotReadLargeBody(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "guard.js", `function onResponse(flow){
		if (flow.request.url.indexOf('/target') < 0) return;
		flow.response.body = 'PATCHED';
	}`)
	r, err := script.NewRunner(dir, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	const total = 8 << 20
	counter := &responseReadCounter{r: strings.NewReader(strings.Repeat("x", total))}
	resp := lazyResponse("", counter)
	r.OnResponse(resp)
	if counter.n != 0 {
		t.Fatalf("未命中脚本读取了 %d 字节，期望 0（大响应被全量缓冲）", counter.n)
	}
	got, err := io.ReadAll(resp.Body)
	if err != nil || len(got) != total {
		t.Fatalf("转发 body len=%d err=%v", len(got), err)
	}
	if len(r.Errors()) != 0 {
		t.Fatalf("errors=%+v", r.Errors())
	}
}

func TestRunner_ResponseHeaderOnlyDoesNotReadBody(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "headers.js", `function onResponse(flow){
		flow.response.headers['X-Test'] = 'yes';
	}`)
	r, err := script.NewRunner(dir, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	counter := &responseReadCounter{r: strings.NewReader("GZIPBYTES")}
	resp := lazyResponse("", counter)
	r.OnResponse(resp)
	if counter.n != 0 {
		t.Fatalf("只改 headers 读取了 %d 字节", counter.n)
	}
	if resp.Header.Get("X-Test") != "yes" {
		t.Fatal("header 未回写")
	}
	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("未触碰 body 却重写了编码头: %v", resp.Header)
	}
	got, _ := io.ReadAll(resp.Body)
	if string(got) != "GZIPBYTES" {
		t.Fatalf("body=%q", got)
	}
}

func TestRunner_ResponseBodyReadWithoutChangeKeepsHeaders(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "read.js", `function onResponse(flow){
		if (flow.response.body.length !== 9) throw new Error('bad length');
	}`)
	r, err := script.NewRunner(dir, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	counter := &responseReadCounter{r: strings.NewReader("GZIPBYTES")}
	resp := lazyResponse("", counter)
	r.OnResponse(resp)
	if counter.n != 9 {
		t.Fatalf("显式读取 body 后读到 %d，期望 9", counter.n)
	}
	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("只读未改不应规范化掉原编码头: %v", resp.Header)
	}
	if len(r.Errors()) != 0 {
		t.Fatalf("errors=%+v", r.Errors())
	}
}

func TestRunner_ResponseBodySetterDoesNotReadOriginal(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "set.js", `function onResponse(flow){ flow.response.body = 'PATCHED'; }`)
	r, err := script.NewRunner(dir, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	counter := &responseReadCounter{r: strings.NewReader("ORIGINAL")}
	resp := lazyResponse("", counter)
	r.OnResponse(resp)
	if counter.n != 0 {
		t.Fatalf("覆盖写回读了 %d 字节旧 body", counter.n)
	}
	got, _ := io.ReadAll(resp.Body)
	if string(got) != "PATCHED" {
		t.Fatalf("body=%q", got)
	}
	if resp.Header.Get("Content-Length") != "7" || resp.Header.Get("Content-Encoding") != "" {
		t.Fatalf("改写后头部未规范化: %v", resp.Header)
	}
}

func TestRunner_ResponseBodyReadThenReplace(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "replace.js", `function onResponse(flow){
		flow.response.body = flow.response.body.replace('OLD', 'NEW');
	}`)
	r, err := script.NewRunner(dir, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	counter := &responseReadCounter{r: strings.NewReader("OLD")}
	resp := lazyResponse("", counter)
	r.OnResponse(resp)
	if counter.n != 3 {
		t.Fatalf("读取改写的原 body 读取量=%d，期望 3", counter.n)
	}
	got, _ := io.ReadAll(resp.Body)
	if string(got) != "NEW" {
		t.Fatalf("body=%q", got)
	}
}
