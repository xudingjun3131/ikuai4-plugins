package protocol

// MCP/REST 管理面：处理器开关、命中统计、密钥版本、协议描述、QUIC 策略、在线加解密诊断。

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Manager struct {
	Reg     *Registry
	Keys    *KeyStore
	Streams *StreamRegistry
	SpecDir string
}

func NewManager(dataDir string, reg *Registry, keys *KeyStore, streams *StreamRegistry) *Manager {
	return &Manager{
		Reg: reg, Keys: keys, Streams: streams,
		SpecDir: filepath.Join(dataDir, "protocol", "specs"),
	}
}

func sendJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v any) error {
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func (m *Manager) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/protocol/overview", m.overview)
	mux.HandleFunc("/api/protocol/handlers", m.handlers)
	mux.HandleFunc("/api/protocol/handlers/", m.handlerAction)
	mux.HandleFunc("/api/protocol/keys", m.keys)
	mux.HandleFunc("/api/protocol/streams", m.streams)
	mux.HandleFunc("/api/protocol/streams/", m.streamAction)
	mux.HandleFunc("/api/protocol/specs", m.specs)
	mux.HandleFunc("/api/protocol/quic", m.quic)
	mux.HandleFunc("/api/protocol/capabilities", m.capabilities)
	mux.HandleFunc("/api/protocol/crypto", m.crypto)
}

func (m *Manager) overview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		sendJSON(w, 405, map[string]any{"error": "method not allowed"})
		return
	}
	sendJSON(w, 200, map[string]any{
		"ok":         true,
		"handlers":   m.Reg.Stats(),
		"streams":    m.Streams.Stats(),
		"keys":       m.Keys.List(),
		"quic":       LoadStreamConfig(filepath.Dir(m.SpecDir)).QUIC,
		"capabilities": []string{
			"rsa-pkcs1v15", "aes-cbc", "aes-ecb", "aes-gcm", "des-cbc", "3des-cbc",
			"sm4-cbc", "sm4-ecb", "rc4", "xor", "md5", "sha1", "sha256",
			"hmac-md5", "hmac-sha1", "hmac-sha256", "pbkdf2", "base64", "hex",
		},
	})
}

func (m *Manager) handlers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		sendJSON(w, 405, map[string]any{"error": "method not allowed"})
		return
	}
	sendJSON(w, 200, map[string]any{"handlers": m.Reg.Stats()})
}

func (m *Manager) handlerAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		sendJSON(w, 405, map[string]any{"error": "method not allowed"})
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/api/protocol/handlers/")
	parts := strings.Split(strings.Trim(name, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		sendJSON(w, 400, map[string]any{"error": "handler name required"})
		return
	}
	if len(parts) == 2 && parts[1] == "reset" {
		m.Reg.ResetStats(parts[0])
		sendJSON(w, 200, map[string]any{"ok": true, "reset": parts[0]})
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := readJSON(r, &body); err != nil {
		sendJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	ok := m.Reg.SetEnabled(parts[0], body.Enabled)
	sendJSON(w, 200, map[string]any{"ok": ok, "name": parts[0], "enabled": body.Enabled})
}

func (m *Manager) keys(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		sendJSON(w, 200, map[string]any{"keys": m.Keys.List()})
	case http.MethodPut, http.MethodPost:
		var body struct {
			Scope   string `json:"scope"`
			Name    string `json:"name"`
			Value   string `json:"value"`
			TTLSec  int    `json:"ttlSec"`
		}
		if err := readJSON(r, &body); err != nil || body.Name == "" {
			sendJSON(w, 400, map[string]any{"error": "invalid key payload"})
			return
		}
		e := m.Keys.Set(body.Scope, body.Name, body.Value, time.Duration(body.TTLSec)*time.Second)
		sendJSON(w, 200, map[string]any{"ok": true, "entry": e})
	case http.MethodDelete:
		var body struct {
			Scope string `json:"scope"`
			Name  string `json:"name"`
		}
		if err := readJSON(r, &body); err != nil || body.Name == "" {
			sendJSON(w, 400, map[string]any{"error": "invalid key payload"})
			return
		}
		m.Keys.Delete(body.Scope, body.Name)
		sendJSON(w, 200, map[string]any{"ok": true})
	default:
		sendJSON(w, 405, map[string]any{"error": "method not allowed"})
	}
}

func (m *Manager) streams(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		sendJSON(w, 405, map[string]any{"error": "method not allowed"})
		return
	}
	sendJSON(w, 200, map[string]any{"streams": m.Streams.Stats()})
}

func (m *Manager) streamAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		sendJSON(w, 405, map[string]any{"error": "method not allowed"})
		return
	}
	name := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/protocol/streams/"), "/")
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := readJSON(r, &body); err != nil {
		sendJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	ok := m.Streams.SetEnabled(name, body.Enabled)
	sendJSON(w, 200, map[string]any{"ok": ok, "name": name, "enabled": body.Enabled})
}

func (m *Manager) specs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		entries, _ := os.ReadDir(m.SpecDir)
		var names []string
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
				names = append(names, e.Name())
			}
		}
		sendJSON(w, 200, map[string]any{"specs": names})
	case http.MethodPost:
		var spec Spec
		if err := readJSON(r, &spec); err != nil || spec.Name == "" {
			sendJSON(w, 400, map[string]any{"error": "invalid spec"})
			return
		}
		if err := SaveSpec(m.SpecDir, spec); err != nil {
			sendJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		m.Reg.Register(NewSpecHandler(spec, m.Keys))
		sendJSON(w, 200, map[string]any{"ok": true, "name": spec.Name})
	default:
		sendJSON(w, 405, map[string]any{"error": "method not allowed"})
	}
}

func (m *Manager) quic(w http.ResponseWriter, r *http.Request) {
	dir := filepath.Dir(m.SpecDir)
	switch r.Method {
	case http.MethodGet:
		sendJSON(w, 200, map[string]any{"quic": LoadStreamConfig(dir).QUIC})
	case http.MethodPut, http.MethodPost:
		cfg := LoadStreamConfig(dir)
		if err := readJSON(r, &cfg.QUIC); err != nil {
			sendJSON(w, 400, map[string]any{"error": err.Error()})
			return
		}
		if err := SaveStreamConfig(dir, cfg); err != nil {
			sendJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		sendJSON(w, 200, map[string]any{"ok": true, "quic": cfg.QUIC})
	default:
		sendJSON(w, 405, map[string]any{"error": "method not allowed"})
	}
}

func (m *Manager) capabilities(w http.ResponseWriter, r *http.Request) {
	sendJSON(w, 200, map[string]any{
		"ciphers": []string{"aes-cbc", "aes-ecb", "aes-gcm", "des-cbc", "3des-cbc", "sm4-cbc", "sm4-ecb", "rc4", "xor"},
		"hashes":  []string{"md5", "sha1", "sha256", "hmac-md5", "hmac-sha1", "hmac-sha256", "pbkdf2"},
		"rsa":     []string{"pkcs1v15-encrypt", "pkcs1v15-decrypt", "pkcs1v15-sign", "pkcs1v15-verify", "512-bit-supported"},
		"codecs":  []string{"raw", "base64", "base64url", "hex"},
		"streams": []string{"tcp", "udp", "quic-policy", "length-prefix-frames"},
	})
}

func (m *Manager) crypto(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		sendJSON(w, 405, map[string]any{"error": "method not allowed"})
		return
	}
	var body struct {
		Op      string `json:"op"` // hash/hmac/encrypt/decrypt
		Algo    string `json:"algo"`
		Data    string `json:"data"`
		DataEnc string `json:"dataEnc,omitempty"` // raw/base64/hex
		Key     string `json:"key,omitempty"`
		KeyEnc  string `json:"keyEnc,omitempty"`
		IV      string `json:"iv,omitempty"`
		IVEnc   string `json:"ivEnc,omitempty"`
		OutEnc  string `json:"outEnc,omitempty"` // base64/hex/raw
	}
	if err := readJSON(r, &body); err != nil {
		sendJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	data, err := decodeStr(body.Data, body.DataEnc)
	if err != nil {
		sendJSON(w, 400, map[string]any{"error": "data: " + err.Error()})
		return
	}
	key, err := decodeStr(body.Key, body.KeyEnc)
	if err != nil {
		sendJSON(w, 400, map[string]any{"error": "key: " + err.Error()})
		return
	}
	iv, err := decodeStr(body.IV, body.IVEnc)
	if err != nil {
		sendJSON(w, 400, map[string]any{"error": "iv: " + err.Error()})
		return
	}
	var out []byte
	switch strings.ToLower(body.Op) {
	case "hash":
		out, err = Hash(body.Algo, data)
	case "hmac":
		out, err = HMACHash(body.Algo, key, data)
	case "encrypt":
		out, err = SymmetricTransform(body.Algo, key, iv, data, false)
	case "decrypt":
		out, err = SymmetricTransform(body.Algo, key, iv, data, true)
	case "rsa-encrypt":
		out, err = RSAEncryptPKCS1(key, data)
	case "rsa-decrypt":
		out, err = RSADecryptPKCS1(key, data)
	default:
		err = os.ErrInvalid
	}
	if err != nil {
		sendJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	enc := base64.StdEncoding.EncodeToString(out)
	if strings.EqualFold(body.OutEnc, "hex") {
		enc = outToHex(out)
	} else if strings.EqualFold(body.OutEnc, "raw") {
		enc = string(out)
	}
	sendJSON(w, 200, map[string]any{"ok": true, "result": enc, "length": len(out)})
}

func outToHex(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = digits[v>>4]
		out[i*2+1] = digits[v&0xf]
	}
	return string(out)
}
