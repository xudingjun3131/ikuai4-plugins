package main

import (
	"errors"
	"testing"
)

func TestTrafficTakeoverRetryOnlyAfterFailedApply(t *testing.T) {
	a := &App{}
	if a.trafficTakeoverRetryPending() {
		t.Fatal("新实例不应有重试")
	}
	a.noteTrafficTakeoverResult(false, errors.New("startup apply failed"))
	if !a.trafficTakeoverRetryPending() {
		t.Fatal("自动 apply 失败后未进入重试")
	}
	a.noteTrafficTakeoverResult(false, nil)
	if a.trafficTakeoverRetryPending() {
		t.Fatal("成功后仍保留重试")
	}

	a.noteTrafficTakeoverResult(false, errors.New("startup apply failed"))
	a.clearTrafficTakeoverRetry() // 人工 remove 的最终决定权
	if a.trafficTakeoverRetryPending() {
		t.Fatal("人工 remove 后仍被周期任务复活")
	}

	a.noteTrafficTakeoverResult(true, errors.New("remove for TUN failed"))
	if a.trafficTakeoverRetryPending() {
		t.Fatal("TUN 的 remove 失败不应变成自动 apply 重试")
	}
}
