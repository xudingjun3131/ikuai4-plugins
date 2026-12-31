package proxy

import (
	"io"
	"strings"
	"testing"
)

// [perf-defect] 现网「经常性 CPU 打满/内存耗尽」结构性缺陷回归测试。
// 坐实 P0-1: snapshotBody 用 io.ReadAll 把整个转发体读进内存, max 只限制
// 「捕获副本」不限制「转发缓冲」。目标设备 1.8GB, 单个大响应即吃满。
//
// 这些测试在实现前会 FAIL(缺陷坐实), 实现后转 PASS。

// countingReader 统计「生产者被读了多少字节」——用于区分:
//   - 旧实现 io.ReadAll: snapshotBody 返回时就把整个源读完(count=全部)
//   - 新实现限额前缀+流式: snapshotBody 返回时只读了 <= max+1 字节, 其余
//     在调用方消费 forward 时才按需读(不全量常驻内存)
type countingReader struct {
	r     io.Reader
	count int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.count += int64(n)
	return n, err
}

func (c *countingReader) Close() error { return nil }

// 缺陷核心: 大 body 时转发体不应在 snapshot 阶段被全量读入内存。
func Test_snapshotBody_large_body_does_not_buffer_everything(t *testing.T) {
	const total = 8 << 20 // 8 MiB
	const max = 1 << 10   // 1 KiB 捕获上限
	src := &countingReader{r: io.LimitReader(strings.NewReader(strings.Repeat("x", total)), total)}

	fwd, captured, truncated, size, streamed, err := snapshotBodyEx(src, max, total)
	if err != nil {
		t.Fatalf("snapshotBodyEx: %v", err)
	}
	if !streamed {
		t.Fatal("streamed = false for large body, want true")
	}
	// 捕获副本仍只保留前 max 字节
	if int64(len(captured)) != max {
		t.Fatalf("captured len = %d, want %d", len(captured), max)
	}
	if !truncated {
		t.Fatal("truncated = false, want true for large body")
	}
	// 全量 size 必须仍正确(现网 flow.Response.Size 依赖它, engine_test 契约):
	// 上游声明的 Content-Length 传入, 流式时作为 size。
	if size != total {
		t.Fatalf("size = %d, want %d", size, total)
	}
	// 关键: snapshot 阶段不得把整个转发体读进内存, 只读 max+1 前缀。
	if src.count > max+1 {
		t.Fatalf("snapshot 阶段读源 %d 字节(超过 max+1=%d) → 仍全量缓冲, 缺陷未修", src.count, max+1)
	}
	// 消费 forward: 客户端必须收到完整 body(不丢字节)
	got, err := io.ReadAll(fwd)
	if err != nil {
		t.Fatalf("read forward: %v", err)
	}
	if len(got) != total {
		t.Fatalf("forwarded body = %d, want %d (流式转发不得丢字节)", len(got), total)
	}
	fwd.Close()
}

// 小 body 必须保持零回归: 全量读入、size 精确、不 truncated。
func Test_snapshotBody_small_body_full(t *testing.T) {
	const body = "hello"
	src := &countingReader{r: strings.NewReader(body)}
	fwd, captured, truncated, size, err := snapshotBody(src, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if string(captured) != body || truncated || size != int64(len(body)) {
		t.Fatalf("captured=%q trunc=%v size=%d", captured, truncated, size)
	}
	got, _ := io.ReadAll(fwd)
	if string(got) != body {
		t.Fatalf("forward=%q want %q", got, body)
	}
	fwd.Close()
}
