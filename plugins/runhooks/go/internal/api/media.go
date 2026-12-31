package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxMediaSegmentBytes  = int64(64 << 20)
	mediaCacheLimitBytes  = int64(512 << 20)
	maxMediaManifestBytes = int64(4 << 20)
)

var (
	mediaNamePattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	mediaRangePattern = regexp.MustCompile(`^bytes=([0-9]*)-([0-9]*)$`)
)

// MediaManifest maps a contiguous virtual byte stream to independently cached segments.
type MediaManifest struct {
	Size        int64          `json:"size"`
	ContentType string         `json:"contentType"`
	Segments    []MediaSegment `json:"segments"`
}

// MediaSegment describes the post-strip bytes exposed at Offset. Path is intentionally
// accepted only by the file-backed media handler for local fixtures, never by the API.
type MediaSegment struct {
	URL    string `json:"url,omitempty"`
	Path   string `json:"path,omitempty"`
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"`
	Strip  int64  `json:"strip"`
	SHA256 string `json:"sha256,omitempty"`
}

type mediaStore struct {
	dataDir    string
	client     *http.Client
	cacheLimit int64

	accessMu sync.Mutex
	fetchMu  sync.Mutex
	fetching map[string]*mediaFetchCall
}

type mediaFetchCall struct {
	done chan struct{}
	path string
	err  error
}

func newMediaStore(dataDir string) *mediaStore {
	return &mediaStore{
		dataDir:    dataDir,
		client:     &http.Client{Timeout: 60 * time.Second},
		cacheLimit: mediaCacheLimitBytes,
		fetching:   make(map[string]*mediaFetchCall),
	}
}

// NewMediaServer serves virtual media without control-plane authentication. Callers
// must bind it to a trusted LAN address; manifest management remains on NewMux.
func NewMediaServer(addr, dataDir string) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           newMediaStore(dataDir),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
}

func (s *mediaStore) manifestPath(name string) string {
	return filepath.Join(s.dataDir, "media", "manifests", name+".json")
}

func (s *mediaStore) cachePath(segment MediaSegment) string {
	source := segment.URL
	if source == "" {
		source = "file://" + segment.Path
	}
	key := sha256.Sum256([]byte(source + "\x00" + strconv.FormatInt(segment.Strip, 10)))
	return filepath.Join(s.dataDir, "media", "cache", hex.EncodeToString(key[:])+".seg")
}

type mediaAccessWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *mediaAccessWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *mediaAccessWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseWriter.Write(data)
	w.bytes += int64(n)
	return n, err
}

func (s *mediaStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	access := &mediaAccessWriter{ResponseWriter: w, status: http.StatusOK}
	w = access
	defer s.recordMediaAccess(r, access)
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := r.URL.Query().Get("nl_target")
	if !mediaNamePattern.MatchString(name) {
		http.Error(w, "invalid or missing nl_target", http.StatusBadRequest)
		return
	}
	manifest, err := s.loadManifest(name, false)
	if err != nil {
		if os.IsNotExist(err) {
			http.Error(w, "manifest not found", http.StatusNotFound)
		} else {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	start, end, ranged, err := mediaRequestRange(r, manifest.Size)
	if err != nil {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", manifest.Size))
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}

	var parts []mediaReadPart
	if r.Method == http.MethodGet {
		parts, err = s.readParts(r.Context(), manifest.Segments, start, end+1)
		if err != nil {
			http.Error(w, "media segment: "+err.Error(), http.StatusBadGateway)
			return
		}
	}

	contentType := manifest.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
	status := http.StatusOK
	if ranged {
		status = http.StatusPartialContent
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, manifest.Size))
	}
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	for _, part := range parts {
		if err := part.writeTo(w); err != nil {
			return // headers are already committed; close the response on short reads.
		}
	}
}

func mediaRequestRange(r *http.Request, size int64) (start, end int64, ranged bool, err error) {
	start, end = 0, size-1
	query := r.URL.Query()
	if query.Has("start") {
		start, err = parseMediaOffset(query.Get("start"))
		if err != nil {
			return 0, 0, false, fmt.Errorf("invalid start")
		}
		endExclusive := size
		if query.Has("end") {
			endExclusive, err = parseMediaOffset(query.Get("end"))
			if err != nil {
				return 0, 0, false, fmt.Errorf("invalid end")
			}
		}
		end = min(endExclusive, size) - 1
		// The legacy media endpoint returns 200 for playlist start/end query
		// ranges. Only an explicit Range header selects 206/Content-Range.
	}
	if header := r.Header.Get("Range"); header != "" {
		match := mediaRangePattern.FindStringSubmatch(header)
		if match == nil || (match[1] == "" && match[2] == "") {
			return 0, 0, false, fmt.Errorf("invalid range")
		}
		if match[1] != "" {
			start, err = parseMediaOffset(match[1])
			if err != nil {
				return 0, 0, false, fmt.Errorf("invalid range")
			}
			if match[2] != "" {
				end, err = parseMediaOffset(match[2])
				if err != nil {
					return 0, 0, false, fmt.Errorf("invalid range")
				}
			}
		} else {
			suffix, parseErr := parseMediaOffset(match[2])
			if parseErr != nil {
				return 0, 0, false, fmt.Errorf("invalid range")
			}
			start = max(int64(0), size-suffix)
		}
		end = min(end, size-1)
		ranged = true
	}
	end = min(end, size-1)
	if start < 0 || start > end || start >= size {
		return 0, 0, false, fmt.Errorf("unsatisfiable range")
	}
	return start, end, ranged, nil
}

func parseMediaOffset(value string) (int64, error) {
	if value == "" {
		return 0, fmt.Errorf("empty offset")
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil || parsed < 0 {
		return 0, fmt.Errorf("invalid offset")
	}
	return parsed, nil
}

type mediaReadPart struct {
	path   string
	offset int64
	length int64
}

func (p mediaReadPart) writeTo(w io.Writer) error {
	file, err := os.Open(p.path)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Seek(p.offset, io.SeekStart); err != nil {
		return err
	}
	_, err = io.CopyN(w, file, p.length)
	return err
}

func (s *mediaStore) readParts(ctx context.Context, segments []MediaSegment, start, endExclusive int64) ([]mediaReadPart, error) {
	parts := make([]mediaReadPart, 0)
	for _, segment := range segments {
		segmentEnd := segment.Offset + segment.Size
		if segmentEnd <= start {
			continue
		}
		if segment.Offset >= endExclusive {
			break
		}
		from := max(start, segment.Offset)
		to := min(endExclusive, segmentEnd)
		path, err := s.ensureSegment(ctx, segment)
		if err != nil {
			return nil, err
		}
		parts = append(parts, mediaReadPart{path: path, offset: from - segment.Offset, length: to - from})
	}
	return parts, nil
}

func (s *mediaStore) ensureSegment(ctx context.Context, segment MediaSegment) (string, error) {
	return s.coordinateSegment(ctx, segment, func() (string, error) {
		path := s.cachePath(segment)
		valid, err := validMediaCache(path, segment)
		if err != nil {
			return "", err
		}
		if valid {
			now := time.Now()
			_ = os.Chtimes(path, now, now)
			return path, nil
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return "", err
		}

		raw, err := s.readSegmentSource(ctx, segment)
		if err != nil {
			return "", err
		}
		if segment.Strip > int64(len(raw)) {
			return "", fmt.Errorf("strip %d exceeds source size %d", segment.Strip, len(raw))
		}
		data := raw[segment.Strip:]
		if err := checkMediaSegment(data, segment); err != nil {
			return "", err
		}
		// An import may have pinned the same key while this origin read was running.
		if _, err := os.Stat(path + ".pin"); err == nil {
			if valid, cacheErr := validMediaCache(path, segment); cacheErr != nil {
				return "", cacheErr
			} else if valid {
				return path, nil
			}
		} else if !os.IsNotExist(err) {
			return "", err
		}
		if err := writeMediaFileAtomic(path, data); err != nil {
			return "", err
		}
		if err := s.pruneCache(path); err != nil {
			return "", err
		}
		return path, nil
	})
}

func (s *mediaStore) coordinateSegment(ctx context.Context, segment MediaSegment, fn func() (string, error)) (string, error) {
	key := s.cachePath(segment)
	s.fetchMu.Lock()
	if call, ok := s.fetching[key]; ok {
		s.fetchMu.Unlock()
		select {
		case <-call.done:
			return call.path, call.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	call := &mediaFetchCall{done: make(chan struct{})}
	s.fetching[key] = call
	s.fetchMu.Unlock()

	call.path, call.err = fn()
	s.fetchMu.Lock()
	delete(s.fetching, key)
	close(call.done)
	s.fetchMu.Unlock()
	return call.path, call.err
}

func (s *mediaStore) readSegmentSource(ctx context.Context, segment MediaSegment) ([]byte, error) {
	if segment.Path != "" {
		file, err := os.Open(segment.Path)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		return readMediaSegmentLimited(file)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, segment.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("origin returned %s", resp.Status)
	}
	return readMediaSegmentLimited(resp.Body)
}

func readMediaSegmentLimited(reader io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, maxMediaSegmentBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxMediaSegmentBytes {
		return nil, fmt.Errorf("source exceeds %d bytes", maxMediaSegmentBytes)
	}
	return data, nil
}

func validMediaCache(path string, segment MediaSegment) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() != segment.Size {
		return false, nil
	}
	if segment.SHA256 == "" {
		return true, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return false, err
	}
	return strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), segment.SHA256), nil
}

func checkMediaSegment(data []byte, segment MediaSegment) error {
	if int64(len(data)) != segment.Size {
		return fmt.Errorf("post-strip size %d, want %d", len(data), segment.Size)
	}
	if segment.SHA256 != "" {
		actual := sha256.Sum256(data)
		if !strings.EqualFold(hex.EncodeToString(actual[:]), segment.SHA256) {
			return fmt.Errorf("sha256 mismatch")
		}
	}
	return nil
}

func (s *mediaStore) pruneCache(protect string) error {
	dir := filepath.Join(s.dataDir, "media", "cache")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	type cacheEntry struct {
		path    string
		size    int64
		modTime time.Time
	}
	var files []cacheEntry
	var total int64
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".seg") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if _, err := os.Stat(path + ".pin"); err == nil {
			continue // pinned imports do not consume the evictable LRU budget.
		} else if !os.IsNotExist(err) {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		files = append(files, cacheEntry{path: path, size: info.Size(), modTime: info.ModTime()})
		total += info.Size()
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].modTime.Equal(files[j].modTime) {
			return files[i].path < files[j].path
		}
		return files[i].modTime.Before(files[j].modTime)
	})
	for _, file := range files {
		if total <= s.cacheLimit {
			break
		}
		if file.path == protect {
			continue
		}
		if err := os.Remove(file.path); err != nil && !os.IsNotExist(err) {
			return err
		}
		total -= file.size
	}
	return nil
}

func (s *mediaStore) loadManifest(name string, management bool) (*MediaManifest, error) {
	data, err := os.ReadFile(s.manifestPath(name))
	if err != nil {
		return nil, err
	}
	var manifest MediaManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("invalid manifest: %w", err)
	}
	if err := validateMediaManifest(&manifest, management); err != nil {
		return nil, err
	}
	return &manifest, nil
}

func validateMediaManifest(manifest *MediaManifest, management bool) error {
	if manifest.Size <= 0 {
		return fmt.Errorf("size must be positive")
	}
	if manifest.ContentType == "" {
		manifest.ContentType = "application/octet-stream"
	}
	if _, _, err := mime.ParseMediaType(manifest.ContentType); err != nil {
		return fmt.Errorf("invalid contentType: %w", err)
	}
	if len(manifest.Segments) == 0 {
		return fmt.Errorf("segments must not be empty")
	}
	var expectedOffset int64
	for index := range manifest.Segments {
		segment := &manifest.Segments[index]
		if segment.Offset != expectedOffset {
			return fmt.Errorf("segment %d offset %d, want %d", index, segment.Offset, expectedOffset)
		}
		if segment.Size <= 0 || segment.Size > maxMediaSegmentBytes {
			return fmt.Errorf("segment %d size must be between 1 and %d", index, maxMediaSegmentBytes)
		}
		if segment.Strip < 0 {
			return fmt.Errorf("segment %d strip must not be negative", index)
		}
		if management && segment.Path != "" {
			return fmt.Errorf("segment %d local path is not allowed", index)
		}
		if segment.Path == "" {
			if err := validateMediaURL(segment.URL); err != nil {
				return fmt.Errorf("segment %d: %w", index, err)
			}
		}
		if segment.SHA256 != "" {
			decoded, err := hex.DecodeString(segment.SHA256)
			if err != nil || len(decoded) != sha256.Size {
				return fmt.Errorf("segment %d sha256 must be 64 hex characters", index)
			}
		}
		if segment.Size > math.MaxInt64-expectedOffset {
			return fmt.Errorf("segment offsets overflow")
		}
		expectedOffset += segment.Size
	}
	if expectedOffset != manifest.Size {
		return fmt.Errorf("segment total %d, want %d", expectedOffset, manifest.Size)
	}
	return nil
}

func validateMediaURL(raw string) error {
	parsed, err := url.ParseRequestURI(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("url must be an absolute http/https URL")
	}
	return nil
}

func (s *mediaStore) manifestsCollection(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	entries, err := os.ReadDir(filepath.Join(s.dataDir, "media", "manifests"))
	if err != nil && !os.IsNotExist(err) {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	names := make([]string, 0)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".json")
		if mediaNamePattern.MatchString(name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	writeJSON(w, http.StatusOK, map[string]any{"manifests": names})
}

func (s *mediaStore) manifestsItem(w http.ResponseWriter, r *http.Request) {
	remainder := strings.TrimPrefix(r.URL.Path, "/api/media/manifests/")
	parts := strings.Split(remainder, "/")
	if len(parts) == 4 && parts[1] == "segments" && parts[3] == "content" {
		s.importSegment(w, r, parts[0], parts[2])
		return
	}
	if len(parts) != 1 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	name := parts[0]
	if !mediaNamePattern.MatchString(name) {
		http.Error(w, "invalid manifest name", http.StatusBadRequest)
		return
	}
	switch r.Method {
	case http.MethodGet:
		manifest, err := s.loadManifest(name, true)
		if err != nil {
			s.writeManifestReadError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, manifest)
	case http.MethodPut:
		body := http.MaxBytesReader(w, r.Body, maxMediaManifestBytes)
		decoder := json.NewDecoder(body)
		decoder.DisallowUnknownFields()
		var manifest MediaManifest
		if err := decoder.Decode(&manifest); err != nil {
			http.Error(w, "invalid json: "+err.Error(), http.StatusBadRequest)
			return
		}
		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			http.Error(w, "invalid json: trailing value", http.StatusBadRequest)
			return
		}
		if err := validateMediaManifest(&manifest, true); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		data, err := json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		data = append(data, '\n')
		if err := writeMediaFileAtomic(s.manifestPath(name), data); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, manifest)
	case http.MethodDelete:
		if err := os.Remove(s.manifestPath(name)); err != nil {
			if os.IsNotExist(err) {
				http.Error(w, "manifest not found", http.StatusNotFound)
			} else {
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "GET, PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *mediaStore) writeManifestReadError(w http.ResponseWriter, err error) {
	if os.IsNotExist(err) {
		http.Error(w, "manifest not found", http.StatusNotFound)
	} else {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *mediaStore) importSegment(w http.ResponseWriter, r *http.Request, name, rawIndex string) {
	if r.Method != http.MethodPut {
		w.Header().Set("Allow", "PUT")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !mediaNamePattern.MatchString(name) {
		http.Error(w, "invalid manifest name", http.StatusBadRequest)
		return
	}
	index, err := strconv.Atoi(rawIndex)
	if err != nil || index < 0 {
		http.Error(w, "invalid segment index", http.StatusBadRequest)
		return
	}
	manifest, err := s.loadManifest(name, true)
	if err != nil {
		s.writeManifestReadError(w, err)
		return
	}
	if index >= len(manifest.Segments) {
		http.Error(w, "segment index out of range", http.StatusBadRequest)
		return
	}
	segment := manifest.Segments[index]
	if r.ContentLength > maxMediaSegmentBytes {
		http.Error(w, "segment content exceeds 64MiB", http.StatusRequestEntityTooLarge)
		return
	}
	body := http.MaxBytesReader(w, r.Body, maxMediaSegmentBytes)
	data, err := io.ReadAll(body)
	if err != nil {
		status := http.StatusBadRequest
		if _, ok := err.(*http.MaxBytesError); ok {
			status = http.StatusRequestEntityTooLarge
		}
		http.Error(w, "invalid segment content: "+err.Error(), status)
		return
	}
	if int64(len(data)) != segment.Size {
		http.Error(w, fmt.Sprintf("content size %d, want %d", len(data), segment.Size), http.StatusBadRequest)
		return
	}
	if err := s.pinSegment(r.Context(), segment, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name": name, "index": index, "size": segment.Size, "pinned": true,
	})
}

func (s *mediaStore) pinSegment(ctx context.Context, segment MediaSegment, data []byte) error {
	_, err := s.coordinateSegment(ctx, segment, func() (string, error) {
		if err := checkMediaSegment(data, segment); err != nil {
			return "", err
		}
		path := s.cachePath(segment)
		if err := writeMediaFileAtomic(path, data); err != nil {
			return "", err
		}
		if err := writeMediaFileAtomic(path+".pin", []byte("pinned\n")); err != nil {
			return "", err
		}
		return path, nil
	})
	return err
}

func (s *mediaStore) recordMediaAccess(r *http.Request, access *mediaAccessWriter) {
	entry, err := json.Marshal(map[string]any{
		"time": time.Now().UTC().Format(time.RFC3339Nano), "remote": r.RemoteAddr,
		"method": r.Method, "path": r.URL.Path, "target": r.URL.Query().Get("nl_target"),
		"start": r.URL.Query().Get("start"), "end": r.URL.Query().Get("end"),
		"range": r.Header.Get("Range"), "userAgent": r.Header.Get("User-Agent"),
		"status": access.status, "bytes": access.bytes,
	})
	if err != nil {
		return
	}
	s.accessMu.Lock()
	defer s.accessMu.Unlock()
	path := filepath.Join(s.dataDir, "media", "access.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	if info, err := os.Stat(path); err == nil && info.Size() > 1<<20 {
		_ = os.Truncate(path, 0)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = file.Write(append(entry, '\n'))
	_ = file.Close()
}

func (s *mediaStore) mediaAccess(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.accessMu.Lock()
	data, err := os.ReadFile(filepath.Join(s.dataDir, "media", "access.jsonl"))
	s.accessMu.Unlock()
	if err != nil && !os.IsNotExist(err) {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if len(data) > 128<<10 {
		data = data[len(data)-(128<<10):]
		if index := strings.IndexByte(string(data), '\n'); index >= 0 {
			data = data[index+1:]
		}
	}
	entries := make([]json.RawMessage, 0)
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line != "" && json.Valid([]byte(line)) {
			entries = append(entries, json.RawMessage(line))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func writeMediaFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".media-*.tmp")
	if err != nil {
		return err
	}
	temporary := file.Name()
	complete := false
	defer func() {
		if !complete {
			_ = file.Close()
			_ = os.Remove(temporary)
		}
	}()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		return err
	}
	complete = true
	return nil
}
