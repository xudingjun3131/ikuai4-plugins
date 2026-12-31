package api

import (
	"bytes"
	"compress/gzip"
	"testing"
)

// [perf-defect P1-3] gzip 压缩炸弹: 几十 KB 压缩体可解出数 GB, 旧实现
// io.ReadAll 无上限, 一条展示请求即可打满整机内存。修复后 decodeOne 在
// 2MiB 处截断并返回错误, bodyDisplay 回退原始字节。
func Test_decodeOne_bounded_against_zip_bomb(t *testing.T) {
	var src bytes.Buffer
	zw := gzip.NewWriter(&src)
	// 64MiB 的 'A' 压缩后只有几十 KB
	_, err := zw.Write(bytes.Repeat([]byte("A"), 64<<20))
	if err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if src.Len() > 1<<20 {
		t.Fatalf("压缩体本身过大, 用例无效: %d", src.Len())
	}
	out, err := decodeOne("gzip", src.Bytes())
	if err == nil {
		t.Fatalf("压缩炸弹未被拦截, 解出 %d 字节", len(out))
	}
	if len(out) > maxDecodedBytes {
		t.Fatalf("解压输出越界: %d > %d", len(out), maxDecodedBytes)
	}
}

func Test_decodeOne_normal_gzip_still_works(t *testing.T) {
	var src bytes.Buffer
	zw := gzip.NewWriter(&src)
	_, _ = zw.Write([]byte("hello netloom"))
	_ = zw.Close()
	out, err := decodeOne("gzip", src.Bytes())
	if err != nil || string(out) != "hello netloom" {
		t.Fatalf("正常 gzip 被误伤: out=%q err=%v", out, err)
	}
}
