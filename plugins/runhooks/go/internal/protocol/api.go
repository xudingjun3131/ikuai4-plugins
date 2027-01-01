package protocol

// MCP/REST 管理面：处理器开关与配额、命中统计、密钥版本与加密备份、协议描述、
// TCP/UDP 数据面、QUIC 接入点、扩展注册表、在线加解密诊断与内置管理页。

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
	Reg        *Registry
	Keys       *KeyStore
	Streams    *StreamRegistry
	QUIC       *QUICRegistry
	Extensions *ExtensionRegistry
	DataPlane  *DataPlane
	SpecDir    string
}

func NewManager(dataDir string, reg *Registry, keys *KeyStore, streams *StreamRegistry,
	quic *QUICRegistry, ext *ExtensionRegistry, dp *DataPlane) *Manager {
	return &Manager{
		Reg: reg, Keys: keys, Streams: streams, QUIC: quic, Extensions: ext, DataPlane: dp,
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
	mux.HandleFunc("/api/protocol/keys/export", m.keysExport)
	mux.HandleFunc("/api/protocol/keys/import", m.keysImport)
	mux.HandleFunc("/api/protocol/streams", m.streams)
	mux.HandleFunc("/api/protocol/streams/", m.streamAction)
	mux.HandleFunc("/api/protocol/dataplane", m.dataplane)
	mux.HandleFunc("/api/protocol/quic", m.quic)
	mux.HandleFunc("/api/protocol/quic/handlers", m.quicHandlers)
	mux.HandleFunc("/api/protocol/extensions", m.extensions)
	mux.HandleFunc("/api/protocol/specs", m.specs)
	mux.HandleFunc("/api/protocol/capabilities", m.capabilities)
	mux.HandleFunc("/api/protocol/crypto", m.crypto)
	mux.HandleFunc("/api/protocol/ui", m.ui)
}

func (m *Manager) overview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		sendJSON(w, 405, map[string]any{"error": "method not allowed"})
		return
	}
	quic := LoadStreamConfig(filepath.Dir(m.SpecDir)).QUIC
	if m.DataPlane != nil {
		quic = m.DataPlane.Config().QUIC
	}
	var dp any
	if m.DataPlane != nil {
		dp = m.DataPlane.Stats()
	}
	var ext any
	if m.Extensions != nil {
		ext = m.Extensions.List()
	}
	sendJSON(w, 200, map[string]any{
		"ok":           true,
		"handlers":     m.Reg.Stats(),
		"streams":      m.Streams.Stats(),
		"keys":         m.Keys.List(),
		"quic":         quic,
		"quicHandlers": m.QUIC.Stats(),
		"dataplane":    dp,
		"extensions":   ext,
		"capabilities": []string{
			"rsa-pkcs1v15", "aes-cbc", "aes-ecb", "aes-gcm", "des-cbc", "3des-cbc",
			"sm4-cbc", "sm4-ecb", "rc4", "xor", "md5", "sha1", "sha256",
			"hmac-md5", "hmac-sha1", "hmac-sha256", "pbkdf2", "base64", "hex",
			"tcp-stream", "udp-stream", "quic-plugin", "dsl-spec", "keys-encrypted-backup",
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
	if len(parts) == 2 && parts[1] == "limits" {
		var lim struct {
			MaxRPS      int `json:"maxRps"`
			MaxInFlight int `json:"maxInFlight"`
		}
		if err := readJSON(r, &lim); err != nil {
			sendJSON(w, 400, map[string]any{"error": err.Error()})
			return
		}
		ok := m.Reg.SetLimits(parts[0], lim.MaxRPS, lim.MaxInFlight)
		sendJSON(w, 200, map[string]any{"ok": ok, "name": parts[0], "maxRps": lim.MaxRPS, "maxInFlight": lim.MaxInFlight})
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
			Scope  string `json:"scope"`
			Name   string `json:"name"`
			Value  string `json:"value"`
			TTLSec int    `json:"ttlSec"`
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

func (m *Manager) keysExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		sendJSON(w, 405, map[string]any{"error": "method not allowed"})
		return
	}
	var body struct{ Passphrase string `json:"passphrase"` }
	if err := readJSON(r, &body); err != nil || body.Passphrase == "" {
		sendJSON(w, 400, map[string]any{"error": "passphrase required"})
		return
	}
	blob, err := m.Keys.ExportEncrypted(body.Passphrase)
	if err != nil {
		sendJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	sendJSON(w, 200, map[string]any{"ok": true, "backup": blob})
}

func (m *Manager) keysImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		sendJSON(w, 405, map[string]any{"error": "method not allowed"})
		return
	}
	var body struct {
		Passphrase string `json:"passphrase"`
		Backup     string `json:"backup"`
	}
	if err := readJSON(r, &body); err != nil || body.Passphrase == "" || body.Backup == "" {
		sendJSON(w, 400, map[string]any{"error": "passphrase and backup required"})
		return
	}
	if err := m.Keys.ImportEncrypted(body.Passphrase, body.Backup); err != nil {
		sendJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	sendJSON(w, 200, map[string]any{"ok": true})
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

func (m *Manager) dataplane(w http.ResponseWriter, r *http.Request) {
	if m.DataPlane == nil {
		sendJSON(w, 503, map[string]any{"error": "dataplane unavailable"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		sendJSON(w, 200, map[string]any{"ok": true, "config": m.DataPlane.Config(), "stats": m.DataPlane.Stats()})
	case http.MethodPut, http.MethodPost:
		var cfg DataPlaneConfig
		if err := readJSON(r, &cfg); err != nil {
			sendJSON(w, 400, map[string]any{"error": err.Error()})
			return
		}
		if err := m.DataPlane.SetConfig(cfg); err != nil {
			sendJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		sendJSON(w, 200, map[string]any{"ok": true, "config": m.DataPlane.Config(), "stats": m.DataPlane.Stats()})
	default:
		sendJSON(w, 405, map[string]any{"error": "method not allowed"})
	}
}

func (m *Manager) quicHandlers(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		sendJSON(w, 200, map[string]any{"handlers": m.QUIC.Stats()})
	case http.MethodPost:
		var body struct {
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
		}
		if err := readJSON(r, &body); err != nil || body.Name == "" {
			sendJSON(w, 400, map[string]any{"error": "name required"})
			return
		}
		ok := m.QUIC.SetEnabled(body.Name, body.Enabled)
		sendJSON(w, 200, map[string]any{"ok": ok, "name": body.Name, "enabled": body.Enabled})
	default:
		sendJSON(w, 405, map[string]any{"error": "method not allowed"})
	}
}

func (m *Manager) extensions(w http.ResponseWriter, r *http.Request) {
	if m.Extensions == nil {
		sendJSON(w, 503, map[string]any{"error": "extensions unavailable"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		sendJSON(w, 200, map[string]any{"ok": true, "extensions": m.Extensions.List()})
	case http.MethodPost:
		var body struct {
			Kind    string `json:"kind"` // keyProvider / signer / codec
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
		}
		if err := readJSON(r, &body); err != nil || body.Name == "" {
			sendJSON(w, 400, map[string]any{"error": "kind and name required"})
			return
		}
		ok := m.Extensions.SetEnabled(body.Kind, body.Name, body.Enabled)
		sendJSON(w, 200, map[string]any{"ok": ok, "kind": body.Kind, "name": body.Name, "enabled": body.Enabled})
	default:
		sendJSON(w, 405, map[string]any{"error": "method not allowed"})
	}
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
		if names == nil {
			names = []string{}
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
		h := NewSpecHandler(spec, m.Keys); h.SetExtensions(m.Extensions); m.Reg.Register(h)
		sendJSON(w, 200, map[string]any{"ok": true, "name": spec.Name})
	default:
		sendJSON(w, 405, map[string]any{"error": "method not allowed"})
	}
}

func (m *Manager) quic(w http.ResponseWriter, r *http.Request) {
	dir := filepath.Dir(m.SpecDir)
	switch r.Method {
	case http.MethodGet:
		if m.DataPlane != nil {
			sendJSON(w, 200, map[string]any{"quic": m.DataPlane.Config().QUIC})
			return
		}
		sendJSON(w, 200, map[string]any{"quic": LoadStreamConfig(dir).QUIC})
	case http.MethodPut, http.MethodPost:
		cfg := LoadStreamConfig(dir)
		if err := readJSON(r, &cfg.QUIC); err != nil {
			sendJSON(w, 400, map[string]any{"error": err.Error()})
			return
		}
		if m.DataPlane != nil {
			cur := m.DataPlane.Config()
			cur.QUIC = cfg.QUIC
			if err := m.DataPlane.SetConfig(cur); err != nil {
				sendJSON(w, 500, map[string]any{"error": err.Error()})
				return
			}
			sendJSON(w, 200, map[string]any{"ok": true, "quic": m.DataPlane.Config().QUIC})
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
	ext := []string{}
	if m.Extensions != nil {
		ext = m.Extensions.List()["codecs"]
	}
	sendJSON(w, 200, map[string]any{
		"ciphers": []string{"aes-cbc", "aes-ecb", "aes-gcm", "des-cbc", "3des-cbc", "sm4-cbc", "sm4-ecb", "rc4", "xor"},
		"hashes":  []string{"md5", "sha1", "sha256", "hmac-md5", "hmac-sha1", "hmac-sha256", "pbkdf2"},
		"rsa":     []string{"pkcs1v15-encrypt", "pkcs1v15-decrypt", "pkcs1v15-sign", "pkcs1v15-verify", "512-bit-supported"},
		"codecs":  append([]string{"raw", "base64", "base64url", "hex"}, ext...),
		"streams": []string{"tcp", "udp", "quic-plugin", "length-prefix-frames", "so-original-dst"},
		"management": []string{"handlers", "limits", "keys", "keys-encrypted-backup", "specs", "dataplane", "quic", "extensions", "crypto", "ui"},
	})
}

func (m *Manager) crypto(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		sendJSON(w, 405, map[string]any{"error": "method not allowed"})
		return
	}
	var body struct {
		Op      string `json:"op"` // hash/hmac/encrypt/decrypt/rsa-*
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

// HandleSpecs / HandleCrypto 导出给同进程 MCP 工具直接调用。
func (m *Manager) HandleSpecs(w http.ResponseWriter, r *http.Request) { m.specs(w, r) }
func (m *Manager) HandleCrypto(w http.ResponseWriter, r *http.Request) { m.crypto(w, r) }
