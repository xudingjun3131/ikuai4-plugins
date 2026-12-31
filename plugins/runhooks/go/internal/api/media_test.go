package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GitterBois/runhooks/internal/store"
)

func TestMediaManifestPinnedImportAndRanges(t *testing.T) {
	dir := t.TempDir()
	mux := NewMux(Deps{Version: "test", DataDir: dir, Store: store.New(1)})
	manifest := MediaManifest{
		Size: 7, ContentType: "video/mp2t",
		Segments: []MediaSegment{
			{URL: "https://cache.invalid/pilot/0", Offset: 0, Size: 3},
			{URL: "https://cache.invalid/pilot/1", Offset: 3, Size: 4},
		},
	}
	body, _ := json.Marshal(manifest)
	put := httptest.NewRecorder()
	mux.ServeHTTP(put, httptest.NewRequest(http.MethodPut, "/api/media/manifests/pilot", bytes.NewReader(body)))
	if put.Code != http.StatusOK {
		t.Fatalf("manifest PUT = %d: %s", put.Code, put.Body.String())
	}
	for index, content := range [][]byte{[]byte("abc"), []byte("DEFG")} {
		rr := httptest.NewRecorder()
		path := fmt.Sprintf("/api/media/manifests/pilot/segments/%d/content", index)
		mux.ServeHTTP(rr, httptest.NewRequest(http.MethodPut, path, bytes.NewReader(content)))
		if rr.Code != http.StatusOK {
			t.Fatalf("import %d = %d: %s", index, rr.Code, rr.Body.String())
		}
	}
	list := httptest.NewRecorder()
	mux.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/api/media/manifests", nil))
	if list.Code != http.StatusOK || list.Body.String() != "{\"manifests\":[\"pilot\"]}\n" {
		t.Fatalf("manifest list = %d %s", list.Code, list.Body.String())
	}
	get := httptest.NewRecorder()
	mux.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/media/manifests/pilot", nil))
	var persisted MediaManifest
	if err := json.Unmarshal(get.Body.Bytes(), &persisted); err != nil || persisted.Size != 7 || len(persisted.Segments) != 2 {
		t.Fatalf("manifest persistence: %+v, err=%v", persisted, err)
	}

	// A fresh store proves the imported cache survives handler reconstruction and
	// needs no origin server (cache.invalid is intentionally non-routable).
	media := newMediaStore(dir)
	for _, tc := range []struct {
		name, target, rangeHeader, want, contentRange string
		status                                        int
	}{
		{name: "query across segments", target: "/videos/a.ts?nl_target=pilot&start=1&end=6", want: "bcDEF", status: 200},
		{name: "header across segments", target: "/videos/a.ts?nl_target=pilot", rangeHeader: "bytes=2-4", want: "cDE", status: 206, contentRange: "bytes 2-4/7"},
		{name: "suffix", target: "/videos/a.ts?nl_target=pilot", rangeHeader: "bytes=-3", want: "EFG", status: 206, contentRange: "bytes 4-6/7"},
		{name: "full", target: "/videos/a.ts?nl_target=pilot", want: "abcDEFG", status: 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tc.target, nil)
			if tc.rangeHeader != "" {
				r.Header.Set("Range", tc.rangeHeader)
			}
			w := httptest.NewRecorder()
			media.ServeHTTP(w, r)
			if w.Code != tc.status || w.Body.String() != tc.want {
				t.Fatalf("status/body = %d %q, want %d %q; headers=%v", w.Code, w.Body.String(), tc.status, tc.want, w.Header())
			}
			if tc.contentRange != "" && w.Header().Get("Content-Range") != tc.contentRange {
				t.Fatalf("Content-Range = %q, want %q", w.Header().Get("Content-Range"), tc.contentRange)
			}
		})
	}
	head := httptest.NewRecorder()
	headRequest := httptest.NewRequest(http.MethodHead, "/videos/a.ts?nl_target=pilot", nil)
	headRequest.Header.Set("Range", "bytes=0-2")
	media.ServeHTTP(head, headRequest)
	if head.Code != 206 || head.Header().Get("Content-Length") != "3" || head.Body.Len() != 0 {
		t.Fatalf("HEAD = %d, headers=%v, body=%q", head.Code, head.Header(), head.Body.String())
	}
	invalid := httptest.NewRecorder()
	badRequest := httptest.NewRequest(http.MethodGet, "/videos/a.ts?nl_target=pilot", nil)
	badRequest.Header.Set("Range", "bytes=99-100")
	media.ServeHTTP(invalid, badRequest)
	if invalid.Code != http.StatusRequestedRangeNotSatisfiable || invalid.Header().Get("Content-Range") != "bytes */7" {
		t.Fatalf("invalid range = %d, headers=%v", invalid.Code, invalid.Header())
	}

	accessLog := httptest.NewRecorder()
	media.mediaAccess(accessLog, httptest.NewRequest(http.MethodGet, "/api/media/access", nil))
	var logged struct {
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal(accessLog.Body.Bytes(), &logged); err != nil || len(logged.Entries) < 5 {
		t.Fatalf("media access log: %s, err=%v", accessLog.Body.String(), err)
	}

	media.cacheLimit = 1
	if err := media.pruneCache(""); err != nil {
		t.Fatal(err)
	}
	for _, segment := range manifest.Segments {
		if _, err := os.Stat(media.cachePath(segment)); err != nil {
			t.Fatalf("pinned segment evicted: %v", err)
		}
	}
}

func TestMediaRemoteStripAndPersistentCache(t *testing.T) {
	var requests atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Accept-Encoding") != "identity" {
			t.Errorf("Accept-Encoding = %q", r.Header.Get("Accept-Encoding"))
		}
		switch r.URL.Path {
		case "/a":
			_, _ = w.Write([]byte("xxxxxHELLO"))
		case "/b":
			_, _ = w.Write([]byte("yyWORLD"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer origin.Close()
	dir := t.TempDir()
	segments := []MediaSegment{
		{URL: origin.URL + "/a", Offset: 0, Size: 5, Strip: 5},
		{URL: origin.URL + "/b", Offset: 5, Size: 5, Strip: 2},
	}
	manifest := MediaManifest{Size: 10, ContentType: "video/mp2t", Segments: segments}
	data, _ := json.Marshal(manifest)
	if err := os.MkdirAll(filepath.Join(dir, "media", "manifests"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "media", "manifests", "remote.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	media := newMediaStore(dir)
	for attempt := 0; attempt < 2; attempt++ {
		w := httptest.NewRecorder()
		media.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/?nl_target=remote&start=3&end=9", nil))
		if w.Code != 200 || w.Body.String() != "LOWORL" {
			t.Fatalf("attempt %d = %d %q: %s", attempt, w.Code, w.Body.String(), w.Body.String())
		}
		// Reconstructing the store must reuse on-disk cache on the second pass.
		media = newMediaStore(dir)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("origin requests = %d, want 2 (persistent cache)", got)
	}
}

func TestMediaManifestValidationAndLRU(t *testing.T) {
	dir := t.TempDir()
	mux := NewMux(Deps{Version: "test", DataDir: dir, Store: store.New(1)})
	invalid := MediaManifest{Size: 4, Segments: []MediaSegment{{Path: "/etc/passwd", Offset: 0, Size: 4}}}
	body, _ := json.Marshal(invalid)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/media/manifests/bad", bytes.NewReader(body)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("local path accepted: %d %s", w.Code, w.Body.String())
	}
	invalid.Segments[0].Path = ""
	invalid.Segments[0].URL = "https://cache.invalid/bad"
	invalid.Segments[0].Offset = 1
	body, _ = json.Marshal(invalid)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/media/manifests/bad", bytes.NewReader(body)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad offset accepted: %d %s", w.Code, w.Body.String())
	}

	media := newMediaStore(dir)
	media.cacheLimit = 3
	cacheDir := filepath.Join(dir, "media", "cache")
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(cacheDir, "old.seg")
	newer := filepath.Join(cacheDir, "new.seg")
	pinned := filepath.Join(cacheDir, "pinned.seg")
	for path, content := range map[string][]byte{old: []byte("aa"), newer: []byte("bb"), pinned: []byte("cc")} {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-time.Hour)
	_ = os.Chtimes(old, past, past)
	if err := os.WriteFile(pinned+".pin", []byte("pinned\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := media.pruneCache(newer); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("oldest unpinned entry was not evicted: %v", err)
	}
	if _, err := os.Stat(pinned); err != nil {
		t.Fatalf("pinned entry evicted: %v", err)
	}
}
