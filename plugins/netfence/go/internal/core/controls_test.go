package core

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func Test_Controls_DefaultMissingFile(t *testing.T) {
	c, err := LoadControls(filepath.Join(t.TempDir(), "controls.json"))
	if err != nil {
		t.Fatal(err)
	}
	if c.SafeSearch || c.BlockBypass || len(c.ExtraBypassDomains) != 0 {
		t.Fatalf("缺文件时默认应全关: %+v", c)
	}
}

func Test_Controls_SaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "controls.json")
	in := Controls{SafeSearch: true, BlockBypass: true,
		ExtraBypassDomains: []string{"VPN.Example.COM", "vpn.example.com", "a.example.net"}}
	if err := SaveControls(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := LoadControls(path)
	if err != nil {
		t.Fatal(err)
	}
	if !out.SafeSearch || !out.BlockBypass {
		t.Fatalf("开关未持久化: %+v", out)
	}
	if len(out.ExtraBypassDomains) != 2 || out.ExtraBypassDomains[0] != "vpn.example.com" {
		t.Fatalf("域名未归一化/去重: %v", out.ExtraBypassDomains)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("原子写的 .tmp 文件未清理")
	}
}

func Test_Controls_RejectsInvalidDomains(t *testing.T) {
	// FQDN 末尾点会被归一化而不是拒绝(用户常从 DNS 日志里直接粘)
	ok := Controls{ExtraBypassDomains: []string{"trailing.com."}}
	n, err := ok.Normalize()
	if err != nil || len(n.ExtraBypassDomains) != 1 || n.ExtraBypassDomains[0] != "trailing.com" {
		t.Fatalf("FQDN 末尾点未归一化: %+v err=%v", n, err)
	}
	bad := []string{"bad/domain", "a..b.com", ".leading.com", "有中文.com", "a b.com"}
	for _, d := range bad {
		c := Controls{ExtraBypassDomains: []string{d}}
		if _, err := c.Normalize(); err == nil {
			t.Errorf("非法域名 %q 未被拒绝", d)
		}
		if err := SaveControls(filepath.Join(t.TempDir(), "controls.json"), c); err == nil {
			t.Errorf("非法域名 %q 被写盘", d)
		}
	}
	tooMany := make([]string, 513)
	for i := range tooMany {
		tooMany[i] = "x" + string(rune('a'+i%26)) + ".example" + string(rune('a'+i/26%26)) + ".com"
	}
	if _, err := (Controls{ExtraBypassDomains: tooMany}).Normalize(); err == nil {
		t.Error("超过 512 条未拒绝")
	}
}

func Test_Controls_InvalidJSONIsError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "controls.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadControls(path); err == nil {
		t.Error("坏 JSON 被静默吞掉, 会误把开关当默认全关")
	}
}

func Test_ControlsState_Concurrent(t *testing.T) {
	s := NewControlsState(Controls{})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				s.Set(Controls{SafeSearch: j%2 == 0, ExtraBypassDomains: []string{"a.example.com"}})
				_ = s.Get()
				_ = s.SafeSearchEnabled()
				_ = s.BlockBypassEnabled()
			}
		}()
	}
	wg.Wait()
	got := s.Get()
	got.ExtraBypassDomains = append(got.ExtraBypassDomains, "MUTATED.example.com")
	if s.Get().ExtraBypassDomains[len(s.Get().ExtraBypassDomains)-1] == "MUTATED.example.com" {
		t.Error("Get() 返回了内部 slice 引用(可被外部改坏)")
	}
}
