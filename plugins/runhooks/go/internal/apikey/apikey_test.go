package apikey

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCreateVerifyRoundtrip(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	k, plain, err := s.Create("ai-client")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(plain, Prefix) || len(plain) < 40 {
		t.Fatalf("plain format: %q", plain)
	}
	if k.ID == "" || k.Name != "ai-client" {
		t.Fatalf("entry: %+v", k)
	}
	got, ok := s.Verify(plain)
	if !ok || got.ID != k.ID || got.LastUsedAt == nil {
		t.Fatalf("verify: ok=%v entry=%+v", ok, got)
	}
	if _, ok := s.Verify(plain + "0"); ok {
		t.Fatal("tampered key accepted")
	}
	if _, ok := s.Verify("not-a-key"); ok {
		t.Fatal("non-prefixed key accepted")
	}
}

func TestRevokeAndPersistAcrossReload(t *testing.T) {
	dir := t.TempDir()
	s, _ := NewStore(dir)
	_, plain, err := s.Create("probe")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Verify(plain); !ok {
		t.Fatal("verify before revoke")
	}
	keys := s.List()
	if len(keys) != 1 || keys[0].Name != "probe" {
		t.Fatalf("list: %+v", keys)
	}
	if err := s.Revoke(keys[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Verify(plain); ok {
		t.Fatal("revoked key still verifies")
	}
	// Reopen from disk: revocation persists.
	s2, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.Verify(plain); ok {
		t.Fatal("revived after reload")
	}
	if s2.Active() != 0 {
		t.Fatalf("active=%d", s2.Active())
	}
	// A fresh key in the reloaded store verifies.
	_, plain2, err := s2.Create("ai")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.Verify(plain2); !ok {
		t.Fatal("fresh key not verified")
	}
	if _, ok := s2.Verify(plain); ok {
		t.Fatal("cross-store verify leaked")
	}
}

func TestRedactionNeverLeaksHash(t *testing.T) {
	s, _ := NewStore(t.TempDir())
	_, plain, _ := s.Create("x")
	out := s.List()
	if len(out) != 1 {
		t.Fatalf("list=%+v", out)
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), plain) || strings.Contains(string(b), "hash") {
		t.Fatalf("redaction leak: %s", b)
	}
}

func TestCreateRejectsEmptyNameDefaults(t *testing.T) {
	s, _ := NewStore(t.TempDir())
	k, _, err := s.Create("   ")
	if err != nil || k.Name != "default" {
		t.Fatalf("default name: %+v err=%v", k, err)
	}
}
