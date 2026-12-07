package store

import (
 "fmt"
 "runtime"
 "testing"
)

func optBig(n int) Flow {
 rb := make([]byte, 1<<20); sb := make([]byte, 1<<20)
 rb[0], sb[0] = byte(n), byte(n+1)
 return Flow{ID: FlowID(fmt.Sprint(n)), State: StateDone,
  Request: Message{Method:"GET", URL:"https://x.example/a", Body:rb, Size:1<<20},
  Response: Message{Status:200, Body:sb, Size:1<<20}}
}
func ta() uint64 { var m runtime.MemStats; runtime.ReadMemStats(&m); return m.TotalAlloc }

// [perf-opt P0-a] 字节预算必须淘汰最旧，稳态不超预算。
func Test_Store_ByteBudget_Evicts(t *testing.T) {
 s := New(100)
 s.SetByteBudget(3 << 20) // 3MiB
 for i:=0;i<5;i++ { _, _ = s.Add(optBig(i)) }
 if got := s.Bytes(); got > 3<<20 {
  t.Fatalf("字节预算未生效: used=%d > %d", got, int64(3<<20))
 }
 if s.Len() > 2 { t.Fatalf("未按字节淘汰: Len=%d", s.Len()) }
}

// [perf-opt P0-b] 列表元数据快照不得复制 body。
func Test_ListMeta_ZeroCopy(t *testing.T) {
 s := New(500)
 for i:=0;i<200;i++ { _, _ = s.Add(optBig(i)) }
 a0 := ta(); list := s.ListMeta(Filter{}); d := ta()-a0
 if len(list) != 200 { t.Fatalf("len=%d", len(list)) }
 for _, f := range list {
  if f.Request.Body != nil || f.Response.Body != nil { t.Fatal("ListMeta 不应含 body") }
 }
 if d > 1<<20 { t.Fatalf("ListMeta 分配 %d B (应 <1MiB)", d) }
}

// [perf-opt P1-d] 无订阅者时 Add 不应额外 clone 一份完整 body。
func Test_Add_NoSubscribers_NoClone(t *testing.T) {
 s := New(500)
 a0 := ta(); _, _ = s.Add(optBig(1)); d := ta()-a0
 // store 内 1 份 2MiB；优化前还会 clone 一份 notify → ~4MiB
 if d > 3<<20 { t.Fatalf("Add 单条分配 %d B (应 <3MiB)", d) }
}

// [perf-opt P0-a] 生产默认 128MiB 预算下稳态必须封顶，不随累计流量单调增长。
func Test_Store_ByteBudget_CapsSteadyState(t *testing.T) {
 const budget = 128 << 20
 s := New(5000)
 s.SetByteBudget(budget)
 for i:=0;i<400;i++ { _, _ = s.Add(optBig(i)) } // 400 × 2MiB = 800MiB 累计
 if got := s.Bytes(); got > budget {
  t.Fatalf("稳态越界: used=%d > %d", got, int64(budget))
 }
 if s.Len() > 64 { t.Fatalf("未按预算淘汰: Len=%d", s.Len()) }
}
