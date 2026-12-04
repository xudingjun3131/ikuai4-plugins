package core

import "testing"

// [v1.2.1] 同名应用后加载覆盖先加载, 不再在列表里出现重复行、旧域名索引不残留。
func Test_AppID_Add_sameAppOverrides(t *testing.T) {
	a := NewAppID()
	before := len(a.List())
	a.Add(AppSignature{App: "抖音", Category: CatVideo, Domains: []string{"douyin.com", "douyinvod.com"}})
	if got := len(a.List()); got != before {
		t.Fatalf("same-name Add must replace, list size %d -> %d", before, got)
	}
	// 新特征生效
	if app, _ := a.Classify("v.douyin.com"); app != "抖音" {
		t.Errorf("override not applied: %q", app)
	}
	// 旧特征里独有的域名(byteimg.com 只在默认内置里)应被移除
	if app, _ := a.Classify("x.byteimg.com"); app != "" {
		t.Errorf("stale domain index survived override: %q", app)
	}
	// 同名覆盖不污染其他应用
	if app, _ := a.Classify("www.bilibili.com"); app != "B站" {
		t.Errorf("unrelated app polluted: %q", app)
	}
}

func Test_AppID_Add_differentAppsCoexist(t *testing.T) {
	a := &AppID{exact: map[string]AppSignature{}}
	a.Add(AppSignature{App: "A应用", Category: CatWork, Domains: []string{"a.example"}})
	a.Add(AppSignature{App: "B应用", Category: CatGame, Domains: []string{"b.example"}})
	if len(a.List()) != 2 {
		t.Fatalf("expect 2 sigs, got %d", len(a.List()))
	}
	if app, _ := a.Classify("a.example"); app != "A应用" {
		t.Error("A lost")
	}
	if app, _ := a.Classify("b.example"); app != "B应用" {
		t.Error("B lost")
	}
}

// 模拟引擎 Reload 路径: 内置 + 种子文件同名条目加载后列表不重复。
func Test_AppID_seedFileNoDuplicates(t *testing.T) {
	a := NewAppID()
	n := len(a.List())
	for _, s := range defaultSignatures() {
		a.Add(s) // 与种子文件同名同内容, 应全部幂等覆盖
	}
	if len(a.List()) != n {
		t.Fatalf("reload seed duplicated: %d -> %d", n, len(a.List()))
	}
}
