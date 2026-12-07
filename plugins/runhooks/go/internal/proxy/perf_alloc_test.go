package proxy

import (
 "bytes"
 "io"
 "runtime"
 "testing"
)

func allocOf(f func()) uint64 {
 var a,b runtime.MemStats
 runtime.ReadMemStats(&a); f(); runtime.ReadMemStats(&b)
 return b.TotalAlloc - a.TotalAlloc
}

// [perf-opt P0-c] 大 body 捕获路径的瞬时分配应受控(优化前 ~6MiB)。
func Test_snapshotBodyEx_LargeBody_BoundedAlloc(t *testing.T) {
 body := bytes.Repeat([]byte("X"), 12<<20)
 var fwd io.ReadCloser
 var cap_ []byte
 d := allocOf(func() {
  var err error
  fwd, cap_, _, _, _, err = snapshotBodyEx(io.NopCloser(bytes.NewReader(body)), 1<<20, int64(len(body)))
  if err != nil { t.Fatal(err) }
 })
 n, _ := io.Copy(io.Discard, fwd)
 if n != 12<<20 { t.Fatalf("forward %d", n) }
 if len(cap_) != 1<<20 { t.Fatalf("cap %d", len(cap_)) }
 if d > 4<<20 { t.Fatalf("大 body 捕获分配 %d B (应 <4MiB)", d) }
}
