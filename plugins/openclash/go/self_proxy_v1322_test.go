package main

import (
	"errors"
	"strings"
	"testing"
)

// [v1.0.32.2] QA 台 1.0.32.1 报告: DIRECT 对照返回 503 且 body 只有
// {"message":"An error occurred in the delay test"}，要求补可读原因；且 503
// 不是预期 200，绝不能被当成「对照 200 -> 局部回环」判据或 PASS 依据。
func TestV1322_DescribeDirectDelay(t *testing.T) {
	cases := []struct {
		name string
		code int
		body string
		err  error
		want []string
		bad  []string
	}{
		{"200 正常", 200, `{"delay":9}`, nil,
			[]string{"code=200", "delay"}, []string{"非外网不通证据"}},
		{"503 解析 message", 503, `{"message":"An error occurred in the delay test"}`, nil,
			[]string{"code=503", "An error occurred in the delay test", "非外网不通证据", "不作独立对照"}, []string{}},
		{"503 裸 body 也降级可读", 503, `upstream reset`, nil,
			[]string{"code=503", "upstream reset", "非外网不通证据"}, []string{}},
		{"传输错误降级", 0, "", errors.New("dial tcp: connection refused"),
			[]string{"unavailable", "connection refused"}, []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := describeDirectDelay(c.code, []byte(c.body), c.err)
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Errorf("缺 %q: %s", w, got)
				}
			}
			for _, b := range c.bad {
				if strings.Contains(got, b) {
					t.Errorf("不该含 %q: %s", b, got)
				}
			}
		})
	}
}

// 自检失败诊断必须带回排除层后端全集与 attach 状态，避免又只剩空泛 EOF。
func TestV1322_SelfExcludeSummary(t *testing.T) {
	m := map[string]any{
		"backends":         "emark emark_range cgroup1",
		"process_attached": float64(1),
	}
	got := selfExcludeSummary(m)
	for _, w := range []string{"backends=emark emark_range cgroup1", "attached=1"} {
		if !strings.Contains(got, w) {
			t.Errorf("缺 %q: %s", w, got)
		}
	}
	if !strings.Contains(selfExcludeSummary(map[string]any{"backend": "emark"}), "backends=emark") {
		t.Error("旧 backend 单字段应仍能降级读出")
	}
	if selfExcludeSummary(nil) != "unknown" {
		t.Error("nil 应为 unknown")
	}
}
