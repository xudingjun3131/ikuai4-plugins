package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// [perf-defect P0-2] history.jsonl 无界同步写是 CPU/磁盘打满主因。坐实:
//   - 单条 flow(req+resp 各含大 body)被完整 marshal 落盘(含 base64 body)
//   - 无大小上限 / 轮转: 反复 Append 文件线性增长
// 修复后: Append 只写元数据(不存 body), 且文件大小受 maxBytes 约束(轮转)。

func Test_History_Append_does_not_persist_body(t *testing.T) {
	dir := t.TempDir()
	h, err := NewHistory(dir)
	if err != nil {
		t.Fatal(err)
	}
	bigBody := []byte(strings.Repeat("Z", 256<<10)) // 256 KiB
	f := Flow{
		Request:  Message{Method: "POST", URL: "https://x.example/upload", Body: bigBody},
		Response: Message{Status: 200, Body: bigBody},
	}
	if err := h.Append(f); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "history.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	// 落盘行不得含 base64 编码的大 body("Wlpa" 是 'Z' 重复的 base64 前缀)
	if strings.Contains(string(b), "Wlp") || len(b) > 32<<10 {
		t.Fatalf("history 仍把 body 落盘: 文件 %d 字节(应远小于 body 512KiB)", len(b))
	}
	// 元数据仍须在(URL 可检索)
	if !strings.Contains(string(b), "x.example") {
		t.Fatalf("history 丢了元数据 URL: %q", string(b))
	}
}

func Test_History_size_is_bounded(t *testing.T) {
	dir := t.TempDir()
	h, err := NewHistoryBounded(dir, 8<<10) // 8 KiB 上限
	if err != nil {
		t.Fatal(err)
	}
	// 写远超上限的数据
	for i := 0; i < 400; i++ {
		f := Flow{Request: Message{Method: "GET", URL: "https://bound.example/" + strings.Repeat("p", 80)}}
		if err := h.Append(f); err != nil {
			t.Fatal(err)
		}
	}
	fi, err := os.Stat(filepath.Join(dir, "history.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() > 8<<10+2<<10 { // 上限 + 一条记录的余量
		t.Fatalf("history 文件 %d 字节, 超过上限(无轮转/无封顶, 缺陷未修)", fi.Size())
	}
}

func Test_History_ReplayInto_still_works_without_body(t *testing.T) {
	// 修复后 ReplayInto 仍可读回元数据(history_test 契约)
	dir := t.TempDir()
	h, err := NewHistoryBounded(dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	f := Flow{Request: Message{Method: "GET", URL: "https://replay.example/a"}}
	if err := h.Append(f); err != nil {
		t.Fatal(err)
	}
	flows, err := h.LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(flows) != 1 || flows[0].Request.URL != "https://replay.example/a" {
		t.Fatalf("replay 读回异常: %+v", flows)
	}
}
