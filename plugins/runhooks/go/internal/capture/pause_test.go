package capture

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPauseStore_DefaultProxyOnlyAndPersist(t *testing.T) {
	dir := t.TempDir()
	p, err := NewPauseStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Paused() {
		t.Fatal("缺省应为只代理(paused=true)")
	}
	if err := p.Set(false); err != nil {
		t.Fatal(err)
	}
	p2, err := NewPauseStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if p2.Paused() {
		t.Fatal("重启后未恢复记录模式")
	}
	if err := p2.Set(true); err != nil {
		t.Fatal(err)
	}
	p3, err := NewPauseStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !p3.Paused() {
		t.Fatal("重启后未恢复只代理模式")
	}
	if _, err := os.Stat(filepath.Join(dir, "capture_paused.json")); err != nil {
		t.Fatal(err)
	}
}
