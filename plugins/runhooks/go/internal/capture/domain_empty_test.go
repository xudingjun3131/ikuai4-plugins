package capture

import (
	"os"
	"path/filepath"
	"testing"
)

// admin 2026-12-14：only + 空名单 = 一个域名都不选 = 不记录任何流，
// 不再因为 len(Domains)==0 而放开成全选。
func TestAttributOnlyEmptyDomainsRecordsNothing(t *testing.T) {
	dir := t.TempDir()
	devicesPath := filepath.Join(dir, "devices.json")
	if err := os.WriteFile(devicesPath, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := NewPolicy(dir, devicesPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Set(Config{Enabled: true, DomainMode: "only", Domains: nil}); err != nil {
		t.Fatal(err)
	}
	f := flow()
	if p.Attribut(&f) {
		t.Fatal("only + 空名单 仍记录了流（退回全选）")
	}
}
