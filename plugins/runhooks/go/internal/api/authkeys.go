package api

// [apikey] v1.1.49.9: MCP/REST API key auth for the LAN control-plane
// listener. Trust model:
//   - Loopback API server (existing): unchanged — bound 127.0.0.1, reached
//     only by OpenResty proxy (session validated there, X-Plugin-Proxy: 1)
//     and local service.sh calls.
//   - LAN API server (-api-lan-addr): wrapped in lanKeyAuth — firmware-proxy
//     header passes through, else a valid `Authorization: Bearer <key>` /
//     `X-API-Key` is required. No fail-open: zero keys ⇒ 401 with a hint to
//     create one in the toolbox (matches the zero-auth concern documented in
//     service.sh's web bind decision).
//   - Key management endpoints (/api/auth/keys*) reject API-key-authed
//     requests: a leaked capture key must never be able to mint new keys.

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"

	"github.com/GitterBois/runhooks/internal/apikey"
)

type ctxKeyAuth int

const ctxAuthedByAPIKey ctxKeyAuth = 1

// PresentedAPIKey extracts the key from X-API-Key or `Authorization: Bearer`.
func PresentedAPIKey(r *http.Request) string {
	if h := strings.TrimSpace(r.Header.Get("X-API-Key")); h != "" {
		return h
	}
	auth := r.Header.Get("Authorization")
	if len(auth) > 7 && strings.EqualFold(auth[:7], "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

// trustedByProxyOrLoopback reports whether the request arrived through the
// firmware plugin proxy (session already validated by OpenResty) or from
// loopback — the engine's existing implicit trust boundary.
func trustedByProxyOrLoopback(r *http.Request) bool {
	if r.Header.Get("X-Plugin-Proxy") == "1" {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	return host == "127.0.0.1" || host == "::1"
}

// lanKeyAuth gates every LAN-listener request: proxy header, health probe, or
// valid API key; everything else is 401. Key-authed requests carry a context
// marker so key-management handlers can refuse them (no self-minting).
func lanKeyAuth(keys *apikey.Store, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			next.ServeHTTP(w, r)
			return
		}
		if trustedByProxyOrLoopback(r) {
			next.ServeHTTP(w, r)
			return
		}
		if k := PresentedAPIKey(r); k != "" {
			if keys == nil {
				writeJSON(w, http.StatusUnauthorized, map[string]any{
					"error": "invalid api key",
				})
				return
			}
			if _, ok := keys.Verify(k); ok {
				ctx := context.WithValue(r.Context(), ctxAuthedByAPIKey, true)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": "invalid api key",
			})
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="netloom"`)
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error": "api key required",
			"hint":  "在插件页 运维工具箱-服务与端口 生成 API 密钥（或经固件代理 /plugin_proxy/runhooks/ 访问）；请求头 Authorization: Bearer <key> 或 X-API-Key: <key>",
		})
	})
}

// authedByAPIKey reports whether the request was authenticated with an API
// key (as opposed to proxy session / loopback trust).
func authedByAPIKey(r *http.Request) bool {
	v, ok := r.Context().Value(ctxAuthedByAPIKey).(bool)
	return ok && v
}

// guardKeyManagement rejects API-key-authed callers: a leaked capture key
// must not be able to mint or revoke keys. Management stays with the human
// admin via the firmware session (proxy) or local access.
func guardKeyManagement(w http.ResponseWriter, r *http.Request) bool {
	if trustedByProxyOrLoopback(r) {
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte(`{"error":"api key management requires the plugin UI session (proxy) or local access"}`))
	return false
}

func authKeysCollection(keys *apikey.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if keys == nil {
			http.Error(w, "api keys unavailable", http.StatusServiceUnavailable)
			return
		}
		if !guardKeyManagement(w, r) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{"keys": keys.List()})
		case http.MethodPost:
			var body struct {
				Name string `json:"name"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
				return
			}
			k, plain, err := keys.Create(body.Name)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSON(w, http.StatusCreated, map[string]any{
				"key":   k.Redacted(),
				"token": plain, // shown exactly once
			})
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

func authKeysItemHandler(keys *apikey.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !guardKeyManagement(w, r) {
			return
		}
		id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/auth/keys/"), "/")
		if id == "" || strings.Contains(id, "/") {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodDelete {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := keys.Revoke(id); err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
