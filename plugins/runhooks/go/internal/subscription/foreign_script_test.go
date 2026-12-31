package subscription

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/GitterBois/runhooks/internal/proxy"
	"github.com/GitterBois/runhooks/internal/rules"
	pkgscript "github.com/GitterBois/runhooks/internal/script"
)

// [v1.7.2.32] 订阅清理 sub-*.js 只能删自己生成过的(script-gen.json 有记录):
// 需求组 Git 同步写入的 sub- 前缀脚本不是订阅产物, 不能被误删。
func TestApplyAllKeepsForeignSubScript(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	scope := proxy.NewScopeStore(filepath.Join(dir, "scope.json"), "")
	chain, err := rules.NewChain(dir)
	if err != nil {
		t.Fatal(err)
	}
	gallery := pkgscript.NewGallery(filepath.Join(dir, "scripts"))
	m, err := NewManager(dir, scope, chain, gallery, slog.Default())
	if err != nil {
		t.Fatal(err)
	}

	foreign := filepath.Join(dir, "scripts", "sub-sub-47976438-1.js")
	if err := os.WriteFile(foreign, []byte("// synced from git\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 触发一次 applyAll: 没有任何订阅, 也没有该文件的生成记录
	if err := m.SetActiveSubscriptions(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Fatalf("非订阅生成的 sub-*.js 被误删: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "subscriptions", "script-gen.json")); err != nil {
		t.Fatalf("script-gen.json 未写出: %v", err)
	}
}
