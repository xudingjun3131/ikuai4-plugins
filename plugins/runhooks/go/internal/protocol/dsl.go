package protocol

// 协议描述层：用配置描述「匹配 → 解码 → 改写 → 重编码 → 重签名」流水线，
// 让新增一款私有加密 App 尽量只写 JSON 协议描述，不必重编引擎。

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"github.com/dop251/goja"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type CodecSpec struct {
	Codec      string `json:"codec,omitempty"` // raw/base64/base64url/hex
	Key        string `json:"key,omitempty"`
	KeyEncoding string `json:"keyEncoding,omitempty"` // raw/base64/hex
	IV         string `json:"iv,omitempty"`
	IVEncoding string `json:"ivEncoding,omitempty"`
	KeyFrom    *KeyRef `json:"keyFrom,omitempty"`
	Cipher     string `json:"cipher,omitempty"` // aes-cbc/aes-ecb/aes-gcm/des-cbc/3des-cbc/sm4-cbc/sm4-ecb/rc4/xor
	Plugin     string `json:"plugin,omitempty"` // 自定义 CodecPlugin 名称
}

type KeyRef struct {
	Scope string `json:"scope"`
	Name  string `json:"name"`
}

type MutateSpec struct {
	JSON    map[string]any `json:"json,omitempty"`
	Remove  []string       `json:"remove,omitempty"`
	Replace []struct {
		From string `json:"from"`
		To   string `json:"to"`
	} `json:"replace,omitempty"`
}

type ResignSpec struct {
	Algo   string `json:"algo,omitempty"` // md5/sha1/sha256/hmac-md5/hmac-sha1/hmac-sha256
	Key    string `json:"key,omitempty"`
	Header string `json:"header,omitempty"`
	Format string `json:"format,omitempty"` // hex/base64
}

type Spec struct {
	Name     string      `json:"name"`
	Enabled  bool        `json:"enabled"`
	Priority int         `json:"priority,omitempty"`
	Phase    string      `json:"phase,omitempty"` // request/response/both
	Match    MatchSpec   `json:"match"`
	Decode   *CodecSpec  `json:"decode,omitempty"`
	Mutate   *MutateSpec `json:"mutate,omitempty"`
	Encode   *CodecSpec  `json:"encode,omitempty"`
	Resign      *ResignSpec `json:"resign,omitempty"`
	Signer      string      `json:"signer,omitempty"`     // 已注册 Signer 插件名
	KeyProvider string      `json:"keyProvider,omitempty"` // 已注册 KeyProvider 插件名
	ExtractKey  *ExtractKey `json:"extractKey,omitempty"`  // 从响应 JSON 字段提取会话密钥入 KeyStore
	ScriptHook  string      `json:"scriptHook,omitempty"`  // Goja 受限 JS body 变换（可使用 crypto 原语）
}

// ExtractKey 支持多轮握手/动态密钥：从响应 JSON 的指定字段提取密钥写入 KeyStore。
type ExtractKey struct {
	Scope string `json:"scope"`
	Name  string `json:"name"`
	Field string `json:"field"`
}

type SpecHandler struct {
	spec Spec
	ks   *KeyStore
	ext *ExtensionRegistry
}

func NewSpecHandler(spec Spec, ks *KeyStore) *SpecHandler {
	return &SpecHandler{spec: spec, ks: ks}
}

func (s *SpecHandler) SetExtensions(ext *ExtensionRegistry) { s.ext = ext }

func (s *SpecHandler) Name() string                  { return s.spec.Name }
func (s *SpecHandler) Priority() int                 { return s.spec.Priority }
func (s *SpecHandler) Enabled() bool                 { return s.spec.Enabled }
func (s *SpecHandler) SetEnabled(v bool)             { s.spec.Enabled = v }
func (s *SpecHandler) Match(req *http.Request) bool  { return s.spec.Match.Match(req) }

func decodeStr(s, enc string) ([]byte, error) {
	switch strings.ToLower(enc) {
	case "base64":
		return base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	case "hex":
		return hex.DecodeString(strings.TrimSpace(s))
	default:
		return []byte(s), nil
	}
}

func (s *SpecHandler) resolveKey(c *CodecSpec) ([]byte, []byte, error) {
	if c == nil {
		return nil, nil, nil
	}
	keyStr, ivStr := c.Key, c.IV
	keyEnc, ivEnc := c.KeyEncoding, c.IVEncoding
	if c.KeyFrom != nil && s.ks != nil {
		if e, ok := s.ks.Get(c.KeyFrom.Scope, c.KeyFrom.Name); ok {
			keyStr = e.Value
			if keyEnc == "" {
				keyEnc = "base64"
			}
		}
	}
	key, err := decodeStr(keyStr, keyEnc)
	if err != nil {
		return nil, nil, fmt.Errorf("key: %w", err)
	}
	iv, err := decodeStr(ivStr, ivEnc)
	if err != nil {
		return nil, nil, fmt.Errorf("iv: %w", err)
	}
	return key, iv, nil
}

func (s *SpecHandler) applyBody(body []byte, c *CodecSpec, decrypt bool) ([]byte, error) {
	if c == nil {
		return body, nil
	}
	out := body
	var err error
	if decrypt {
		out, err = CodecTransform(c.Codec, out, true)
		if err != nil {
			return nil, err
		}
	}
	if c.Cipher != "" {
		key, iv, err := s.resolveKey(c)
		if err != nil {
			return nil, err
		}
		out, err = SymmetricTransform(c.Cipher, key, iv, out, decrypt)
		if err != nil {
			return nil, err
		}
	}
	if !decrypt {
		out, err = CodecTransform(c.Codec, out, false)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *SpecHandler) mutate(body []byte) ([]byte, bool, error) {
	m := s.spec.Mutate
	if m == nil {
		return body, false, nil
	}
	orig := append([]byte(nil), body...)
	for _, r := range m.Replace {
		if r.From != "" {
			body = bytes.ReplaceAll(body, []byte(r.From), []byte(r.To))
		}
	}
	if len(m.JSON) > 0 || len(m.Remove) > 0 {
		var obj map[string]any
		if err := json.Unmarshal(body, &obj); err == nil && obj != nil {
			for k, v := range m.JSON {
				obj[k] = v
			}
			for _, k := range m.Remove {
				delete(obj, k)
			}
			if b, err := json.Marshal(obj); err == nil {
				body = b
			}
		}
	}
	return body, !bytes.Equal(orig, body), nil
}

func (s *SpecHandler) resign(body []byte, headers http.Header, target *http.Request) error {
	if s.spec.Signer != "" && s.ext != nil {
		if signer := s.ext.MatchSigner(target.URL.Hostname(), target.URL.Path); signer != nil {
			if err := signer.Sign(body, headers, s.ks); err != nil {
				return err
			}
		}
	}
	r := s.spec.Resign
	if r == nil || r.Header == "" {
		return nil
	}
	key, _ := decodeStr(r.Key, "base64")
	var sum []byte
	var err error
	if strings.HasPrefix(strings.ToLower(r.Algo), "hmac-") {
		sum, err = HMACHash(strings.TrimPrefix(strings.ToLower(r.Algo), "hmac-"), key, body)
	} else {
		sum, err = Hash(r.Algo, body)
	}
	if err != nil {
		return err
	}
	val := hex.EncodeToString(sum)
	if strings.EqualFold(r.Format, "base64") {
		val = base64.StdEncoding.EncodeToString(sum)
	}
	if headers != nil {
		headers.Set(r.Header, val)
	}
	return nil
}

func (s *SpecHandler) runScriptHook(body []byte, headers http.Header) ([]byte, error) {
	vm := goja.New()
	if err := InstallJS(vm); err != nil { return nil, err }
	_ = vm.Set("body", string(body))
	_ = vm.Set("headers", headers)
	if _, err := vm.RunString("var __nlHook = function(body, headers){" + s.spec.ScriptHook + "\nreturn body;}; body = __nlHook(body, headers);"); err != nil { return nil, err }
	return []byte(vm.Get("body").String()), nil
}

func (s *SpecHandler) extractKey(body []byte) {
	e := s.spec.ExtractKey
	if e == nil || e.Field == "" || s.ks == nil { return }
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil { return }
	if v, ok := obj[e.Field]; ok && v != nil {
		s.ks.Set(e.Scope, e.Name, fmt.Sprint(v), 0)
	}
}

func (s *SpecHandler) handle(body []byte, headers http.Header, target *http.Request) ([]byte, bool, error) {
	plain, err := s.applyBody(body, s.spec.Decode, true)
	if err != nil {
		return body, false, err
	}
	mutatedBody, changed, err := s.mutate(plain)
	if err != nil {
		return body, false, err
	}
	if changed {
		plain = mutatedBody
	}
	out, err := s.applyBody(plain, s.spec.Encode, false)
	if err != nil {
		return body, false, err
	}
	if s.spec.ScriptHook != "" {
		var err error
		out, err = s.runScriptHook(out, headers)
		if err != nil {
			return body, false, err
		}
	}
	if err := s.resign(out, headers, target); err != nil {
		return body, false, err
	}
	return out, changed || !bytes.Equal(body, out), nil
}

func (s *SpecHandler) OnRequest(req *http.Request) (*http.Request, *http.Response, RequestAction) {
	if s.spec.Phase != "request" && s.spec.Phase != "both" {
		return req, nil, RequestContinue
	}
	if req.Body == nil || req.Body == http.NoBody {
		return req, nil, RequestContinue
	}
	body, err := io.ReadAll(io.LimitReader(req.Body, 4<<20))
	_ = req.Body.Close()
	if err != nil || len(body) == 0 {
		return req, nil, RequestContinue
	}
	out, changed, err := s.handle(body, req.Header, req)
	if err != nil || !changed {
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
		return req, nil, RequestContinue
	}
	req.Body = io.NopCloser(bytes.NewReader(out))
	req.ContentLength = int64(len(out))
	req.Header.Set("Content-Length", strconv.Itoa(len(out)))
	return req, nil, RequestContinue
}

func (s *SpecHandler) OnResponse(resp *http.Response) (*http.Response, ResponseAction) {
	if (s.spec.Phase != "response" && s.spec.Phase != "both") || resp == nil || resp.Request == nil {
		return resp, ResponseContinue
	}
	if resp.Body == nil || resp.Body == http.NoBody {
		return resp, ResponseContinue
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	_ = resp.Body.Close()
	if err != nil || len(body) == 0 {
		return resp, ResponseContinue
	}
	s.extractKey(body)
	out, changed, err := s.handle(body, resp.Header, resp.Request)
	if err != nil || !changed {
		resp.Body = io.NopCloser(bytes.NewReader(body))
		resp.ContentLength = int64(len(body))
		return resp, ResponseContinue
	}
	resp.Body = io.NopCloser(bytes.NewReader(out))
	resp.ContentLength = int64(len(out))
	resp.Header.Set("Content-Length", strconv.Itoa(len(out)))
	resp.Header.Del("Content-Encoding")
	return resp, ResponseContinue
}

// LoadSpecs 从目录加载所有 *.json 协议描述并注册到注册表。
func LoadSpecs(dir string, reg *Registry, ks *KeyStore, ext *ExtensionRegistry) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil
	}
	var loaded []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var spec Spec
		if err := json.Unmarshal(b, &spec); err != nil || spec.Name == "" {
			continue
		}
		h := NewSpecHandler(spec, ks); h.SetExtensions(ext); reg.Register(h)
		loaded = append(loaded, spec.Name)
	}
	return loaded, nil
}

func SaveSpec(dir string, spec Spec) error {
	if spec.Name == "" {
		return fmt.Errorf("spec name required")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, sanitize(spec.Name)+".json"), b, 0644)
}

func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, s)
}
