package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GitterBois/runhooks/internal/apikey"
	"github.com/GitterBois/runhooks/internal/store"
)

func newKeyDeps(t *testing.T) (Deps, string) {
	keys, err := apikey.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, plain, err := keys.Create("test")
	if err != nil {
		t.Fatal(err)
	}
	return Deps{Store: store.New(5), Keys: keys, Version: "test"}, plain
}

func TestLanKeyAuthGatesEverything(t *testing.T) {
	d, plain := newKeyDeps(t)
	lan := NewLanServer("127.0.0.1:0", d).Handler

	// No key → 401 with hint.
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/flows", nil)
	req.RemoteAddr = "192.168.9.55:1234"
	lan.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized || !strings.Contains(rr.Body.String(), "api key required") {
		t.Fatalf("no key: %d %s", rr.Code, rr.Body.String())
	}
	// Invalid key → 401.
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/flows", nil)
	req.RemoteAddr = "192.168.9.55:1234"
	req.Header.Set("Authorization", "Bearer nlk_deadbeef")
	lan.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("bad key: %d", rr.Code)
	}
	// Valid Bearer key → 200.
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/flows", nil)
	req.RemoteAddr = "192.168.9.55:1234"
	req.Header.Set("Authorization", "Bearer "+plain)
	lan.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("bearer: %d %s", rr.Code, rr.Body.String())
	}
	// Valid X-API-Key.
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/flows", nil)
	req.RemoteAddr = "192.168.9.55:1234"
	req.Header.Set("X-API-Key", plain)
	lan.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("x-api-key: %d", rr.Code)
	}
	// Health exempt (probe without key).
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.RemoteAddr = "192.168.9.55:1234"
	lan.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("health: %d", rr.Code)
	}
	// Firmware proxy header passes without key (session validated upstream).
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/flows", nil)
	req.RemoteAddr = "127.0.0.1:4444"
	req.Header.Set("X-Plugin-Proxy", "1")
	lan.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("proxy header: %d", rr.Code)
	}
}

func TestLanKeyMgmtRefusesAPIKeyCaller(t *testing.T) {
	keys, err := apikey.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, plain, _ := keys.Create("leak")
	d := Deps{Keys: keys, Version: "test"}
	lan := NewLanServer("127.0.0.1:0", d).Handler

	// Key-authed remote call to mint another key → 403.
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/keys", strings.NewReader(`{"name":"more"}`))
	req.RemoteAddr = "192.168.9.55:1234"
	req.Header.Set("X-API-Key", plain)
	req.Header.Set("Content-Type", "application/json")
	lan.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("key mint via key: %d %s", rr.Code, rr.Body.String())
	}
	// Same for revoke.
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/auth/keys/zz", nil)
	req.RemoteAddr = "192.168.9.55:1234"
	req.Header.Set("X-API-Key", plain)
	lan.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("key revoke via key: %d", rr.Code)
	}
}

func TestKeyManagementViaLoopbackAndProxy(t *testing.T) {
	keys, err := apikey.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := Deps{Keys: keys, Version: "test"}
	lan := NewLanServer("127.0.0.1:0", d).Handler

	// Loopback POST (service.sh-style local) → 201 with token once.
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/keys", strings.NewReader(`{"name":"hermes"}`))
	req.RemoteAddr = "127.0.0.1:9999"
	lan.ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rr.Code, rr.Body.String())
	}
	var created struct {
		Key   map[string]any `json:"key"`
		Token string         `json:"token"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Token == "" {
		t.Fatal("no plaintext token returned")
	}
	// The minted key grants LAN access to other endpoints.
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/flows", nil)
	req.RemoteAddr = "192.168.9.55:1234"
	req.Header.Set("X-API-Key", created.Token)
	lan.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("minted key rejected: %d", rr.Code)
	}
	// List works via proxy header.
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/auth/keys", nil)
	req.RemoteAddr = "127.0.0.1:4444"
	req.Header.Set("X-Plugin-Proxy", "1")
	lan.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "hermes") {
		t.Fatalf("list: %d %s", rr.Code, rr.Body.String())
	}
	// Revoke via DELETE.
	id, _ := created.Key["id"].(string)
	if id == "" {
		t.Fatalf("no id: %s", rr.Body.String())
	}
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/auth/keys/"+id, nil)
	req.RemoteAddr = "127.0.0.1:4444"
	lan.ServeHTTP(rr, req)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d", rr.Code)
	}
}

func TestLoopbackServerUnchangedWithoutKey(t *testing.T) {
	// Loopback server: everything allowed as before, key endpoints reachable.
	keys, _ := apikey.NewStore(t.TempDir())
	mux := NewMux(Deps{Keys: keys, Version: "test"})
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/flows", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("loopback flows: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	mgmtReq := httptest.NewRequest(http.MethodGet, "/api/auth/keys", nil)
	mgmtReq.RemoteAddr = "127.0.0.1:4444"
	mux.ServeHTTP(rr, mgmtReq)
	if rr.Code != http.StatusOK {
		t.Fatalf("mgmt: %d %s", rr.Code, rr.Body.String())
	}
}
