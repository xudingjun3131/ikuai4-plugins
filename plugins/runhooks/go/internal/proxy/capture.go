package proxy

import (
	"bytes"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/GitterBois/runhooks/internal/store"
)

// snapshotBodyEx reads a capped copy for capture and returns a forward body.
// [perf-defect P0-1] 旧实现用 io.ReadAll 把整个请求/响应体读进内存后才转发,
// max 只限制「捕获副本」不限制「转发缓冲」——单个 128MiB 响应吃 146MiB 堆,
// 4 路并发 587MiB / VmHWM 1.13GiB, 目标设备仅 1.8GB。现改为:
//   - 只预读 max+1 字节判断 truncated;
//   - 超过上限时 captured 仅前 max 字节, forward = io.MultiReader(前缀, 剩余流),
//     其余字节按需从上游流式读, 不再全量常驻内存;
//   - 返回值 streamed 表示「转发体是流式的、size 不来自全量读取」——调用点据此
//     不得再按 size 改写 Content-Length / 清除 Transfer-Encoding(见 [compat-400])。
//
// size 语义保持「整个消息体的字节数」(flow.Response.Size 契约, engine_test 依赖):
//   - declaredLen >= 0 且流式时用它作 size(上游声明的 Content-Length);
//   - declaredLen < 0(chunked/未知)且流式时 size = -1, 表示未知;
//   - 非流式(小 body 全量读入)时 size = 精确字节数。
func snapshotBodyEx(r io.ReadCloser, max int64, declaredLen int64) (
	forward io.ReadCloser, captured []byte, truncated bool, size int64, streamed bool, err error) {
	if r == nil {
		return http.NoBody, nil, false, 0, false, nil
	}
	if max < 0 {
		max = 0
	}
	// [perf-opt P0-c] 两段精确读, 取代 io.ReadAll(LimitReader):
	//   旧法对每条大 body 从 512B 倍增到 2MiB 容量, 累计 ~6MiB 瞬时垃圾(实测),
	//   高 QPS 下 GC 反复扫描。新法先用 64KiB 小探测——绝大多数请求在此结束,
	//   只分配 64KiB + 实际长度的精确拷贝; 确认是大 body 后才一次性 make(max+1)
	//   精确读满, 不再倍增。captured 与 forward 前缀共享同一数组, 省一次 1MiB 拷贝。
	const probeChunk = 64 << 10
	probeCap := max
	if probeCap > probeChunk { probeCap = probeChunk }
	probe := make([]byte, probeCap+1)
	pn, perr := io.ReadFull(r, probe)
	if perr != nil && perr != io.EOF && perr != io.ErrUnexpectedEOF {
		_ = r.Close()
		return http.NoBody, nil, false, 0, false, perr
	}
	probe = probe[:pn]
	if perr != nil {
		// 流在探测段内结束 → 完整小 body(保持旧行为, CL 改写用精确 size)
		_ = r.Close()
		all := append([]byte(nil), probe...)
		return io.NopCloser(bytes.NewReader(all)), all, false, int64(len(all)), false, nil
	}
	var head []byte
	if int64(pn) > max {
		// probeCap == max：探测段已读满 max+1, 已是 truncated 大 body
		head = probe
	} else {
		// 大 body(>64KiB)：一次性精确分配 max+1，避免倍增垃圾
		head = make([]byte, max+1)
		copy(head, probe)
		rn, rerr := io.ReadFull(r, head[pn:])
		head = head[:pn+rn]
		if rerr != nil && rerr != io.EOF && rerr != io.ErrUnexpectedEOF {
			_ = r.Close()
			return http.NoBody, nil, false, 0, false, rerr
		}
		if rerr != nil {
			// 流在 max+1 之前结束 → 仍是完整小 body
			_ = r.Close()
			all := append([]byte(nil), head...)
			return io.NopCloser(bytes.NewReader(all)), all, false, int64(len(all)), false, nil
		}
	}
	// 走到这里: len(head) == max+1, truncated 大 body。
	// 三索引切片限制 cap，避免后续任何 append 覆写转发前缀的最后一个字节。
	cap := head[:max:max]
	forward = &multiReadCloser{Reader: io.MultiReader(bytes.NewReader(head), r), closer: r}
	if declaredLen >= 0 {
		size = declaredLen
	} else {
		size = -1 // 未知: 上游 chunked, 不得据此改写 CL
	}
	return forward, cap, true, size, true, nil
}

// multiReadCloser 让 MultiReader 的 Close 关闭底层上游 body。
type multiReadCloser struct {
	io.Reader
	closer io.Closer
}

func (m *multiReadCloser) Close() error {
	if m.closer != nil {
		return m.closer.Close()
	}
	return nil
}

// snapshotBody 保持旧签名, 供短路路径(需全量 body 组装)与回归测试使用。
func snapshotBody(r io.ReadCloser, max int64) (forward io.ReadCloser, captured []byte, truncated bool, size int64, err error) {
	f, c, tr, sz, _, e := snapshotBodyEx(r, max, -1)
	return f, c, tr, sz, e
}

func cloneHeader(h http.Header) map[string][]string {
	if h == nil {
		return nil
	}
	out := make(map[string][]string, len(h))
	for k, vv := range h {
		out[k] = append([]string(nil), vv...)
	}
	return out
}

func requestURL(req *http.Request) string {
	if req == nil || req.URL == nil {
		return ""
	}
	if req.URL.IsAbs() {
		return req.URL.String()
	}
	scheme := schemeOf(req)
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	path := req.URL.RequestURI()
	if path == "" {
		path = "/"
	}
	return scheme + "://" + host + path
}

func messageFromRequest(req *http.Request, body []byte, truncated bool, size int64) store.Message {
	return store.Message{
		Method:    req.Method,
		URL:       requestURL(req),
		Proto:     req.Proto,
		Headers:   cloneHeader(req.Header),
		Body:      body,
		Truncated: truncated,
		Size:      size,
	}
}

func messageFromResponse(resp *http.Response, body []byte, truncated bool, size int64) store.Message {
	return store.Message{
		Proto:     resp.Proto,
		Status:    resp.StatusCode,
		Headers:   cloneHeader(resp.Header),
		Body:      body,
		Truncated: truncated,
		Size:      size,
	}
}

func textResponse(req *http.Request, status int, text string) *http.Response {
	b := []byte(text)
	h := make(http.Header)
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	return &http.Response{
		StatusCode:    status,
		Status:        http.StatusText(status),
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        h,
		Body:          io.NopCloser(bytes.NewReader(b)),
		ContentLength: int64(len(b)),
		Request:       req,
	}
}

func schemeOf(req *http.Request) string {
	if req == nil {
		return "http"
	}
	if req.TLS != nil {
		return "https"
	}
	if req.URL != nil && req.URL.Scheme != "" {
		return strings.ToLower(req.URL.Scheme)
	}
	if p := req.Header.Get("X-Forwarded-Proto"); p != "" {
		return strings.ToLower(p)
	}
	return "http"
}
