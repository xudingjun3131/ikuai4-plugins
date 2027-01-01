package protocol

// 会话密钥仓库：按 设备 + 域名 + 名称 隔离保存私有密钥/公钥/会话 token，
// 支持版本轮换与持久化，避免「动态学习错密钥」导致全量鉴权失败。

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"crypto/sha256"
	"errors"
	"golang.org/x/crypto/pbkdf2"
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

// ExportEncrypted 将密钥仓库导出为 AES-256-GCM + PBKDF2 加密备份。
func (k *KeyStore) ExportEncrypted(passphrase string) (string, error) {
	k.mu.RLock()
	b, err := json.Marshal(k.data)
	k.mu.RUnlock()
	if err != nil { return "", err }
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil { return "", err }
	key := pbkdf2.Key([]byte(passphrase), salt, 100000, 32, sha256.New)
	block, err := aes.NewCipher(key)
	if err != nil { return "", err }
	gcm, err := cipher.NewGCM(block)
	if err != nil { return "", err }
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil { return "", err }
	ct := append(append([]byte(nil), salt...), gcm.Seal(nonce, nonce, b, salt)...)
	out := map[string]string{
		"format": "netloom-keys-v1", "kdf": "pbkdf2-sha256", "iterations": "100000",
		"cipher": "aes-256-gcm", "payload": base64.StdEncoding.EncodeToString(ct),
	}
	jb, _ := json.Marshal(out)
	return string(jb), nil
}

// ImportEncrypted 解密并合并加密备份（同名 key 按备份版本覆盖）。
func (k *KeyStore) ImportEncrypted(passphrase, blob string) error {
	var env struct {
		Format string `json:"format"`
		Payload string `json:"payload"`
	}
	if err := json.Unmarshal([]byte(blob), &env); err != nil { return err }
	if env.Format != "netloom-keys-v1" { return errors.New("unsupported key backup format") }
	ct, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil || len(ct) < 16+12 { return errors.New("invalid encrypted payload") }
	salt, nonce, data := ct[:16], ct[16:28], ct[28:]
	key := pbkdf2.Key([]byte(passphrase), salt, 100000, 32, sha256.New)
	block, err := aes.NewCipher(key)
	if err != nil { return err }
	gcm, err := cipher.NewGCM(block)
	if err != nil { return err }
	plain, err := gcm.Open(nil, nonce, data, salt)
	if err != nil { return err }
	var incoming map[string]KeyEntry
	if err := json.Unmarshal(plain, &incoming); err != nil { return err }
	k.mu.Lock()
	defer k.mu.Unlock()
	for keyID, e := range incoming { k.data[keyID] = e }
	k.save()
	return nil
}
