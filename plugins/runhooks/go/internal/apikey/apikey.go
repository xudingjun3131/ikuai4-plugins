// Package apikey manages engine API keys for MCP/REST bearer auth.
//
// v1.1.49.9: keys gate the LAN control-plane listener (-api-lan-addr). Only
// sha256 hashes are persisted (apikeys.json under the engine data dir); the
// plaintext is returned exactly once at creation and never stored. Key
// management (create/list/revoke) is not reachable with an API key itself —
// it requires the firmware proxy session or local access.
package apikey

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Prefix marks engine-issued keys; Verify rejects anything else early.
const Prefix = "nlk_"

// Key is one stored API key entry.
type Key struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Hash       string     `json:"hash"` // hex(sha256(plaintext))
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

// Redacted is the API-facing view — never exposes the hash.
type Redacted struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

// Redacted strips the secret material.
func (k Key) Redacted() Redacted {
	return Redacted{
		ID: k.ID, Name: k.Name, CreatedAt: k.CreatedAt,
		LastUsedAt: k.LastUsedAt, RevokedAt: k.RevokedAt,
	}
}

// Store is the apikeys.json backed key store (atomic writes).
type Store struct {
	mu   sync.Mutex
	path string
	keys []Key
}

// NewStore loads dataDir/apikeys.json (missing file = empty store).
func NewStore(dataDir string) (*Store, error) {
	s := &Store{path: filepath.Join(dataDir, "apikeys.json")}
	b, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, fmt.Errorf("apikey: read %s: %w", s.path, err)
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(b, &s.keys); err != nil {
		return nil, fmt.Errorf("apikey: parse %s: %w", s.path, err)
	}
	return s, nil
}

// newID returns a short random hex id (collision-safe for dozens of keys).
func newID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("k%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// Create mints a key named name and returns the stored entry plus the
// plaintext (shown once; only the sha256 hash is persisted).
func (s *Store) Create(name string) (Key, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "default"
	}
	if len(name) > 64 {
		name = name[:64]
	}
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return Key{}, "", fmt.Errorf("apikey: rand: %w", err)
	}
	plain := Prefix + hex.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(plain))
	k := Key{
		ID:        newID(),
		Name:      name,
		Hash:      hex.EncodeToString(sum[:]),
		CreatedAt: time.Now().UTC(),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys = append(s.keys, k)
	if err := s.saveLocked(); err != nil {
		return Key{}, "", err
	}
	return k, plain, nil
}

// List returns redacted copies (no hashes).
func (s *Store) List() []Redacted {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Redacted, 0, len(s.keys))
	for _, k := range s.keys {
		out = append(out, k.Redacted())
	}
	return out
}

// Revoke soft-deletes a key; Verify stops accepting it immediately.
func (s *Store) Revoke(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.keys {
		if s.keys[i].ID == id {
			if s.keys[i].RevokedAt == nil {
				now := time.Now().UTC()
				s.keys[i].RevokedAt = &now
				return s.saveLocked()
			}
			return nil
		}
	}
	return fmt.Errorf("apikey: %q not found", id)
}

// Verify checks a presented plaintext key (constant-time against every active
// hash) and, on success, stamps LastUsedAt (persist throttled to once a
// minute to avoid disk churn on chatty MCP clients).
func (s *Store) Verify(plain string) (Key, bool) {
	plain = strings.TrimSpace(plain)
	if !strings.HasPrefix(plain, Prefix) {
		return Key{}, false
	}
	sum := sha256.Sum256([]byte(plain))
	got := hex.EncodeToString(sum[:])
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.keys {
		k := &s.keys[i]
		if k.RevokedAt != nil {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(k.Hash), []byte(got)) == 1 {
			if k.LastUsedAt == nil || now.Sub(*k.LastUsedAt) >= time.Minute {
				t := now.UTC()
				k.LastUsedAt = &t
				if err := s.saveLocked(); err != nil {
					// last_used is best-effort; the key itself stays valid
					_ = err
				}
			}
			return *k, true
		}
	}
	return Key{}, false
}

// Active returns the number of non-revoked keys.
func (s *Store) Active() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for i := range s.keys {
		if s.keys[i].RevokedAt == nil {
			n++
		}
	}
	return n
}

// saveLocked persists s.keys; caller must hold s.mu.
func (s *Store) saveLocked() error {
	b, err := json.MarshalIndent(s.keys, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(s.path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
