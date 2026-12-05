package main

import (
	"testing"
	"time"
)

func TestWatchdogTickInterval(t *testing.T) {
	cases := []struct {
		env  string
		want time.Duration
	}{
		{"", 2 * time.Second},
		{"1", 1 * time.Second},
		{"5", 5 * time.Second},
		{"60", 60 * time.Second},
		{"0", 2 * time.Second},   // 越界回落
		{"61", 2 * time.Second},  // 越界回落
		{"abc", 2 * time.Second}, // 非法回落
		{"-3", 2 * time.Second},  // 负数回落
	}
	for _, c := range cases {
		t.Setenv("OC_WD_TICK", c.env)
		if got := watchdogTickInterval(); got != c.want {
			t.Fatalf("env=%q: got %v want %v", c.env, got, c.want)
		}
	}
}
