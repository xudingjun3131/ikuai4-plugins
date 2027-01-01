package protocol

// 会话密钥仓库：按 设备 + 域名 + 名称 隔离保存私有密钥/公钥/会话 token，
// 支持版本轮换与持久化，避免「动态学习错密钥」导致全量鉴权失败。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type KeyEntry struct {
	Scope     string    `json:"scope"`
	Name      string    `json:"name"`
	Value     string    `json:"value"`
	Version   int       `json:"version"`
	UpdatedAt time.Time `json:"updatedAt"`
	ExpiresAt time.Time `json:"expiresAt,omitempty"`
}

type KeyStore struct {
	mu   sync.RWMutex
	file string
	data map[string]KeyEntry
}

func NewKeyStore(dataDir string) *KeyStore {
	ks := &KeyStore{
		file: filepath.Join(dataDir, "protocol_keys.json"),
		data: map[string]KeyEntry{},
	}
	if b, err := os.ReadFile(ks.file); err == nil {
		_ = json.Unmarshal(b, &ks.data)
	}
	return ks
}

func keyOf(scope, name string) string { return scope + "|" + name }

func (k *KeyStore) Get(scope, name string) (KeyEntry, bool) {
	k.mu.RLock()
	defer k.mu.RUnlock()
	e, ok := k.data[keyOf(scope, name)]
	if ok && !e.ExpiresAt.IsZero() && time.Now().After(e.ExpiresAt) {
		return KeyEntry{}, false
	}
	return e, ok
}

func (k *KeyStore) Set(scope, name, value string, ttl time.Duration) KeyEntry {
	k.mu.Lock()
	defer k.mu.Unlock()
	old := k.data[keyOf(scope, name)]
	e := KeyEntry{
		Scope: scope, Name: name, Value: value,
		Version: old.Version + 1, UpdatedAt: time.Now(),
	}
	if ttl > 0 {
		e.ExpiresAt = time.Now().Add(ttl)
	}
	k.data[keyOf(scope, name)] = e
	k.save()
	return e
}

func (k *KeyStore) Delete(scope, name string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.data, keyOf(scope, name))
	k.save()
}

func (k *KeyStore) List() []KeyEntry {
	k.mu.RLock()
	defer k.mu.RUnlock()
	out := make([]KeyEntry, 0, len(k.data))
	for _, e := range k.data {
		out = append(out, e)
	}
	return out
}

func (k *KeyStore) save() {
	b, err := json.MarshalIndent(k.data, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(k.file, b, 0600)
}
