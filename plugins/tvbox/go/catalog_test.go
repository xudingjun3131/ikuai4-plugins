package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func timeNow() time.Time { return time.Now() }
func hourDur() time.Duration { return time.Hour }

func newTestCatalog(t *testing.T, srcs []*Source, st State) *Catalog {
	t.Helper()
	c := &Catalog{dataDir: t.TempDir(), index: map[string]*Source{}, state: st}
	c.sources = srcs
	c.rebuildIndexLocked()
	return c
}

func TestPickVodPrefersDirectConfig(t *testing.T) {
	srcs := []*Source{
		{ID: "child", Kind: "vod", Status: "ok", Sites: 80, ParentID: "p", Name: "多仓/子源"},
		{ID: "multi", Kind: "vod", Status: "ok", RepoCount: 5, Name: "多仓"},
		{ID: "bad", Kind: "vod", Status: "fail", Name: "坏的"},
		{ID: "live", Kind: "live", Status: "ok", Channels: 10, Name: "直播"},
		{ID: "direct", Kind: "vod", Status: "ok", Sites: 37, Name: "直连"},
	}
	if got := pickVod(srcs); got == nil || got.ID != "direct" {
		t.Fatalf("应优先选择直连点播源，实际 %+v", got)
	}
	// 没有直连源时退回可用子源
	if got := pickVod(srcs[:3]); got == nil || got.ID != "child" {
		t.Fatalf("无直连应退回子源，实际 %+v", got)
	}
}

func TestPickLivePrefersCCTVIPv4(t *testing.T) {
	srcs := []*Source{
		{ID: "a", Kind: "live", Status: "ok", Channels: 30, Name: "地方频道 · IPv4 直播", Group: "IPv4 直播"},
		{ID: "b", Kind: "live", Status: "ok", Channels: 7, Name: "央视频道 · IPv4 直播", Group: "IPv4 直播"},
		{ID: "c", Kind: "live", Status: "fail", Name: "坏直播"},
	}
	if got := pickLive(srcs); got == nil || got.ID != "b" {
		t.Fatalf("应优先选择 IPv4 央视，实际 %+v", got)
	}
}

func TestSetActiveValidation(t *testing.T) {
	srcs := []*Source{
		{ID: "vodok", Kind: "vod", Status: "ok", Sites: 10, Name: "点播好"},
		{ID: "vodmulti", Kind: "vod", Status: "ok", RepoCount: 3, Name: "多仓"},
		{ID: "vodbad", Kind: "vod", Status: "fail", Name: "坏点播"},
		{ID: "liveok", Kind: "live", Status: "ok", Channels: 5, Name: "直播好"},
		{ID: "livezero", Kind: "live", Status: "ok", Channels: 0, Name: "空直播"},
	}
	c := newTestCatalog(t, srcs, State{RefreshHours: 12, AutoRefresh: true})
	if err := c.SetActive("vod", "vodok"); err != nil {
		t.Fatalf("合法点播源应可选中: %v", err)
	}
	if c.State().ActiveVod != "vodok" {
		t.Fatalf("activeVod 未写入: %+v", c.State())
	}
	if err := c.SetActive("vod", "vodmulti"); err == nil {
		t.Fatalf("多仓父入口不应允许直接设为当前")
	}
	if err := c.SetActive("vod", "vodbad"); err == nil {
		t.Fatalf("失效源不应允许设为当前")
	}
	if err := c.SetActive("vod", "liveok"); err == nil {
		t.Fatalf("类型不匹配应拒绝")
	}
	if err := c.SetActive("live", "livezero"); err == nil {
		t.Fatalf("无频道直播源应拒绝")
	}
	if err := c.SetActive("live", "liveok"); err != nil {
		t.Fatalf("合法直播源应可选中: %v", err)
	}
	// 设置持久化
	b, err := os.ReadFile(filepath.Join(c.dataDir, "state.json"))
	if err != nil {
		t.Fatalf("state.json 未落盘: %v", err)
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil || st.ActiveVod != "vodok" || st.ActiveLive != "liveok" {
		t.Fatalf("state.json 内容异常: %s", b)
	}
}

func TestSetSettingsValidation(t *testing.T) {
	c := newTestCatalog(t, nil, defaultState())
	if err := c.SetSettings(0, true); err == nil {
		t.Fatalf("刷新间隔 0 应被拒绝")
	}
	if err := c.SetSettings(6, true); err != nil {
		t.Fatalf("6 小时应允许: %v", err)
	}
	if st := c.State(); st.RefreshHours != 6 || !st.AutoRefresh {
		t.Fatalf("设置未生效: %+v", st)
	}
}

func TestRefreshDue(t *testing.T) {
	c := newTestCatalog(t, []*Source{{ID: "x", Kind: "live", Status: "ok"}}, State{RefreshHours: 12, AutoRefresh: true})
	if !c.RefreshDue(timeNow()) {
		t.Fatalf("从未刷新时应到期")
	}
	c.mu.Lock()
	c.state.LastRefresh = timeNow().Add(-13 * hourDur()).Unix()
	c.mu.Unlock()
	if !c.RefreshDue(timeNow()) {
		t.Fatalf("超过 12 小时应到期")
	}
	c.mu.Lock()
	c.state.LastRefresh = timeNow().Add(-1 * hourDur()).Unix()
	c.state.AutoRefresh = false
	c.mu.Unlock()
	if c.RefreshDue(timeNow()) {
		t.Fatalf("关闭自动刷新后不应到期")
	}
}
