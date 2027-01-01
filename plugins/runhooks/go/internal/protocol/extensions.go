package protocol

// 协议接入点注册表：KeyProvider / Signer / CodecPlugin / StatefulHandler。
// 供新增 App 以「注册一个实现」的方式接入，无需改动引擎核心。

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// KeyProvider 从登录/响应里动态提取会话密钥并写入 KeyStore。
type KeyProvider interface {
	Name() string
	Enabled() bool
	SetEnabled(bool)
	Match(host, path string) bool
	Provide(ctx context.Context, body []byte, headers http.Header, ks *KeyStore) (scope, name, value string, ttl time.Duration, err error)
}

// Signer 在 body 改写后按 App 特有算法重算签名头/签名字段。
type Signer interface {
	Name() string
	Enabled() bool
	SetEnabled(bool)
	Match(host, path string) bool
	Sign(body []byte, headers http.Header, ks *KeyStore) error
}

// CodecPlugin 自定义编解码器，DSL 的 codec 字段可直接引用其 Name。
type CodecPlugin interface {
	Name() string
	Enabled() bool
	SetEnabled(bool)
	Decode([]byte) ([]byte, error)
	Encode([]byte) ([]byte, error)
}

type ExtensionRegistry struct {
	mu      sync.RWMutex
	keys    []KeyProvider
	signers []Signer
	codecs  []CodecPlugin
}

func NewExtensionRegistry() *ExtensionRegistry { return &ExtensionRegistry{} }

func (e *ExtensionRegistry) RegisterKeyProvider(p KeyProvider) {
	e.mu.Lock(); defer e.mu.Unlock()
	for i, old := range e.keys { if old.Name() == p.Name() { e.keys[i] = p; return } }
	e.keys = append(e.keys, p)
}
func (e *ExtensionRegistry) RegisterSigner(s Signer) {
	e.mu.Lock(); defer e.mu.Unlock()
	for i, old := range e.signers { if old.Name() == s.Name() { e.signers[i] = s; return } }
	e.signers = append(e.signers, s)
}
func (e *ExtensionRegistry) RegisterCodec(c CodecPlugin) {
	e.mu.Lock(); defer e.mu.Unlock()
	for i, old := range e.codecs { if old.Name() == c.Name() { e.codecs[i] = c; return } }
	e.codecs = append(e.codecs, c)
}

func (e *ExtensionRegistry) MatchKeyProvider(host, path string) KeyProvider {
	e.mu.RLock(); defer e.mu.RUnlock()
	for _, p := range e.keys { if p.Enabled() && p.Match(host, path) { return p } }
	return nil
}
func (e *ExtensionRegistry) MatchSigner(host, path string) Signer {
	e.mu.RLock(); defer e.mu.RUnlock()
	for _, s := range e.signers { if s.Enabled() && s.Match(host, path) { return s } }
	return nil
}
func (e *ExtensionRegistry) Codec(name string) CodecPlugin {
	e.mu.RLock(); defer e.mu.RUnlock()
	for _, c := range e.codecs { if c.Enabled() && c.Name() == name { return c } }
	return nil
}

func (e *ExtensionRegistry) List() map[string][]string {
	e.mu.RLock(); defer e.mu.RUnlock()
	keys, signers, codecs := []string{}, []string{}, []string{}
	for _, p := range e.keys { keys = append(keys, p.Name()) }
	for _, s := range e.signers { signers = append(signers, s.Name()) }
	for _, c := range e.codecs { codecs = append(codecs, c.Name()) }
	return map[string][]string{"keyProviders": keys, "signers": signers, "codecs": codecs}
}

func (e *ExtensionRegistry) SetEnabled(kind, name string, v bool) bool {
	e.mu.Lock(); defer e.mu.Unlock()
	switch kind {
	case "keyProvider":
		for _, p := range e.keys { if p.Name() == name { p.SetEnabled(v); return true } }
	case "signer":
		for _, s := range e.signers { if s.Name() == name { s.SetEnabled(v); return true } }
	case "codec":
		for _, c := range e.codecs { if c.Name() == name { c.SetEnabled(v); return true } }
	}
	return false
}
