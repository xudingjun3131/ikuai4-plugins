package script

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

// [v1.7.2.34] 需求组私有脚本与公共脚本库分离:
// - AddGroup 写 .groups/<groupID>/ 下, 公共 ListInstalled / Read(公共) 看不到
// - ReadAny / HasScript / PrivateOwner / RemoveAny 可跨公共+私有查找
// - MigrateOwnedToPrivate 把历史遗留在公共目录的组脚本迁入私有目录(幂等)
// - Runner.Reload 同时加载私有脚本(运行时仍执行)
func TestGalleryGroupScriptsSeparation(t *testing.T) {
	dataDir := t.TempDir()
	dir := filepath.Join(dataDir, "scripts")
	g := NewGallery(dir)

	if _, err := g.Add("public.js", "// public\n"); err != nil {
		t.Fatalf("Add public: %v", err)
	}
	if _, err := g.AddGroup("grp-demo123456", "secret.js", "// secret\n"); err != nil {
		t.Fatalf("AddGroup: %v", err)
	}

	pub := g.ListInstalled()
	if len(pub) != 1 || pub[0] != "public.js" {
		t.Fatalf("public ListInstalled = %v, want only public.js", pub)
	}
	if _, err := g.Read("secret.js"); err == nil {
		t.Fatalf("private script must not be readable via public Read")
	}
	if src, err := g.ReadGroup("grp-demo123456", "secret.js"); err != nil || src != "// secret\n" {
		t.Fatalf("ReadGroup = %q, %v", src, err)
	}
	if src, err := g.ReadAny("secret.js"); err != nil || src != "// secret\n" {
		t.Fatalf("ReadAny private = %q, %v", src, err)
	}
	if src, err := g.ReadAny("public.js"); err != nil || src != "// public\n" {
		t.Fatalf("ReadAny public = %q, %v", src, err)
	}
	if owner := g.PrivateOwner("secret.js"); owner != "grp-demo123456" {
		t.Fatalf("PrivateOwner = %q", owner)
	}
	if !g.HasScript("secret.js") || !g.HasScript("public.js") || g.HasScript("missing.js") {
		t.Fatalf("HasScript wrong: secret=%v public=%v missing=%v", g.HasScript("secret.js"), g.HasScript("public.js"), g.HasScript("missing.js"))
	}
	if got := g.ListGroupInstalled("grp-demo123456"); len(got) != 1 || got[0] != "secret.js" {
		t.Fatalf("ListGroupInstalled = %v", got)
	}

	// Runner.Reload 必须同时加载公共脚本与私有脚本
	r, err := NewRunner(dataDir, time.Second)
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	if err := r.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	got := append([]string(nil), r.ListInstalled()...)
	sort.Strings(got)
	if len(got) != 2 || got[0] != "public.js" || got[1] != "secret.js" {
		t.Fatalf("runner scripts = %v, want [public.js secret.js]", got)
	}

	if err := g.RemoveGroup("grp-demo123456", "secret.js"); err != nil {
		t.Fatalf("RemoveGroup: %v", err)
	}
	if g.HasScript("secret.js") {
		t.Fatalf("secret.js should be gone after RemoveGroup")
	}
	if err := g.RemoveAny("public.js"); err != nil {
		t.Fatalf("RemoveAny public: %v", err)
	}
	if len(g.ListInstalled()) != 0 {
		t.Fatalf("public dir should be empty, got %v", g.ListInstalled())
	}
}

func TestMigrateOwnedToPrivate(t *testing.T) {
	dir := t.TempDir()
	g := NewGallery(dir)
	for _, n := range []string{"a.js", "b.js", "keep.js"} {
		if _, err := g.Add(n, "// "+n+"\n"); err != nil {
			t.Fatalf("Add %s: %v", n, err)
		}
	}
	// 已有私有副本的同名文件: 迁移应保留私有并删掉公共副本
	if _, err := g.AddGroup("grp-owner111", "b.js", "// b private\n"); err != nil {
		t.Fatalf("AddGroup b: %v", err)
	}

	moved := g.MigrateOwnedToPrivate("grp-owner111", []string{"a.js", "b.js", "notexist.js"})
	sort.Strings(moved)
	if len(moved) != 2 || moved[0] != "a.js" || moved[1] != "b.js" {
		t.Fatalf("moved = %v, want [a.js b.js]", moved)
	}
	pub := g.ListInstalled()
	if len(pub) != 1 || pub[0] != "keep.js" {
		t.Fatalf("public after migration = %v, want [keep.js]", pub)
	}
	if src, err := g.ReadGroup("grp-owner111", "a.js"); err != nil || src != "// a.js\n" {
		t.Fatalf("a.js private = %q, %v", src, err)
	}
	if src, err := g.ReadGroup("grp-owner111", "b.js"); err != nil || src != "// b private\n" {
		t.Fatalf("b.js private should keep existing private copy: %q, %v", src, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "b.js")); !os.IsNotExist(err) {
		t.Fatalf("duplicate public b.js should be removed")
	}
	// 幂等: 再次迁移无动作
	if again := g.MigrateOwnedToPrivate("grp-owner111", []string{"a.js", "b.js"}); len(again) != 0 {
		t.Fatalf("second migration should be no-op, got %v", again)
	}
}
