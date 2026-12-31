package store

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
)

// Store is a thread-safe in-memory ring buffer of Flows (CaptureSink).
// When full, Add drops the oldest flow. CapturePaused skips Add only;
// Update/Get/List/Clear still work while paused.
type Store struct {
	mu     sync.RWMutex
	max    int
	order  []FlowID
	byID   map[FlowID]*Flow
	paused atomic.Bool
	seq    atomic.Uint64
	hist   *History

	subMu  sync.RWMutex
	subs   map[uint64]EventHandler
	subSeq atomic.Uint64

	maxBytes  int64 // [perf-opt P0-a] 环缓冲 body/payload 累计字节预算(0=不限)
	usedBytes int64

	// 只代理/记录模式持久化回调。置状态前先写盘；写盘失败则不切状态，API 以 500 暴露。
	pausePersist func(bool) error
}

// SetCapturePausedPersistence installs the callback used by SetCapturePausedWithError.
func (s *Store) SetCapturePausedPersistence(fn func(bool) error) {
	s.pausePersist = fn
}

// SetCapturePausedWithError persists the requested state before changing the
// runtime switch. If persistence fails, the old runtime state is preserved.
func (s *Store) SetCapturePausedWithError(paused bool) error {
	if s.pausePersist != nil {
		if err := s.pausePersist(paused); err != nil {
			return err
		}
	}
	s.paused.Store(paused)
	p := paused
	s.publish(Event{Type: EventCapturePaused, Paused: &p})
	return nil
}

// [perf-opt P0-a] SetByteBudget 设置环缓冲的 body/payload 累计字节上限。
// 置 0 表示只按条数淘汰(旧行为)。设置时立即按新预算淘汰已有条目。
func (s *Store) SetByteBudget(n int64) {
	if n < 0 {
		n = 0
	}
	s.mu.Lock()
	s.maxBytes = n
	s.evictLocked()
	s.mu.Unlock()
}

// Bytes 报告当前环缓冲内 body/payload 累计字节(受 mu 保护)。
func (s *Store) Bytes() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.usedBytes
}

// [perf-opt P0-b] ListMeta 返回仅含元数据的浅快照: 不复制 Body/Headers/WSFrames,
// 供 /api/flows 精简 DTO 与筛选使用。调用方必须只读(Headers/Tags 与 store 共享)。
// 详情端点仍走 Get() 的完整 cloneFlow。
func (s *Store) ListMeta(filter Filter) []Flow {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Flow, 0, len(s.order))
	for _, id := range s.order {
		f := s.byID[id]
		if f == nil {
			continue
		}
		if !matchFilter(f, filter) {
			continue
		}
		cp := *f
		cp.Request.Body = nil
		cp.Response.Body = nil
		cp.WSFrames = nil
		out = append(out, cp)
	}
	return out
}

func flowBytes(f Flow) int64 {
	n := int64(len(f.Request.Body) + len(f.Response.Body))
	for i := range f.WSFrames {
		n += int64(len(f.WSFrames[i].Payload))
	}
	// headers map / 结构体 / tags 的保守固定开销：全是小 body 时预算也不能失效。
	n += int64(len(f.Request.Headers)+len(f.Response.Headers)) * 128
	n += 1024
	return n
}

// hasSubscribers 供 Add/Update 判断是否需要构造完整快照(无订阅者时省一次深拷贝)。
func (s *Store) hasSubscribers() bool {
	s.subMu.RLock()
	n := len(s.subs)
	s.subMu.RUnlock()
	return n > 0
}

func (s *Store) SetHistory(h *History) { s.hist = h }

// New returns a Store that retains at most maxFlows entries.
// maxFlows < 1 is treated as 1.
func New(maxFlows int) *Store {
	if maxFlows < 1 {
		maxFlows = 1
	}
	return &Store{
		max:  maxFlows,
		byID: make(map[FlowID]*Flow, maxFlows),
	}
}

// Add inserts a flow. If CapturePaused, returns ("", false) without storing.
// On success assigns ID if empty, may evict the oldest when at capacity.
func (s *Store) Add(f Flow) (FlowID, bool) {
	if s.paused.Load() {
		return "", false
	}
	s.mu.Lock()
	if f.ID == "" {
		f.ID = FlowID(fmt.Sprintf("%d", s.seq.Add(1)))
	}
	if f.Tags != nil {
		f.Tags = append([]string(nil), f.Tags...)
	}
	cp := f
	// [perf-opt P0-a] 先记账再淘汰, 保证新 flow 自身也计入预算判断。
	s.usedBytes += flowBytes(cp)
	s.evictLocked()
	s.byID[cp.ID] = &cp
	s.order = append(s.order, cp.ID)
	id := cp.ID
	s.mu.Unlock()
	// [perf-opt] history 只需元数据, 传 store 内的值即可(historyMeta 在副本上剥离 body)。
	if s.hist != nil {
		_ = s.hist.Append(cp)
	}
	// [perf-opt P1-d] 无 SSE 订阅者时不必 clone 一份完整 body 再丢弃。
	if s.hasSubscribers() {
		notify := cloneFlow(&cp)
		s.publish(Event{Type: EventFlowAdded, Flow: &notify})
	}
	return id, true
}

// Update applies mut to the flow with id. Returns false if missing.
// Works while capture is paused.
func (s *Store) Update(id FlowID, mut func(*Flow)) bool {
	if mut == nil {
		return false
	}
	s.mu.Lock()
	f, ok := s.byID[id]
	if !ok {
		s.mu.Unlock()
		return false
	}
	before := flowBytes(*f)
	mut(f)
	if f.Tags != nil {
		f.Tags = append([]string(nil), f.Tags...)
	}
	s.usedBytes += flowBytes(*f) - before
	if s.usedBytes < 0 {
		s.usedBytes = 0
	}
	s.mu.Unlock()
	if s.hasSubscribers() {
		notify := cloneFlow(f)
		s.publish(Event{Type: EventFlowUpdated, Flow: &notify})
	}
	return true
}

// Get returns a copy of the flow, or false if missing.
func (s *Store) Get(id FlowID) (Flow, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	f, ok := s.byID[id]
	if !ok {
		return Flow{}, false
	}
	return cloneFlow(f), true
}

// List returns matching flows oldest-first (ring order).
func (s *Store) List(filter Filter) []Flow {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Flow, 0, len(s.order))
	for _, id := range s.order {
		f := s.byID[id]
		if f == nil {
			continue
		}
		if matchFilter(f, filter) {
			out = append(out, cloneFlow(f))
		}
	}
	return out
}

// Clear removes all flows.
func (s *Store) Clear() {
	s.mu.Lock()
	s.order = s.order[:0]
	clear(s.byID)
	s.usedBytes = 0
	s.mu.Unlock()
	s.publish(Event{Type: EventCleared})
}

// SetCapturePaused toggles whether Add accepts new flows.
func (s *Store) SetCapturePaused(paused bool) {
	_ = s.SetCapturePausedWithError(paused)
}

// CapturePaused reports whether Add is currently skipped.
func (s *Store) CapturePaused() bool {
	return s.paused.Load()
}

// Len returns the number of stored flows.
func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.order)
}

func (s *Store) evictLocked() {
	for len(s.order) > 0 && (len(s.order) >= s.max || (s.maxBytes > 0 && s.usedBytes > s.maxBytes)) {
		old := s.order[0]
		s.order = s.order[1:]
		if f := s.byID[old]; f != nil {
			s.usedBytes -= flowBytes(*f)
			if s.usedBytes < 0 {
				s.usedBytes = 0
			}
		}
		delete(s.byID, old)
	}
}

func cloneFlow(f *Flow) Flow {
	cp := *f
	cp.Attribution.RuleIDs = append([]string(nil), f.Attribution.RuleIDs...)
	cp.Attribution.SubscriptionIDs = append([]string(nil), f.Attribution.SubscriptionIDs...)
	if f.Tags != nil {
		cp.Tags = append([]string(nil), f.Tags...)
	}
	if f.Request.Body != nil {
		cp.Request.Body = append([]byte(nil), f.Request.Body...)
	}
	if f.Response.Body != nil {
		cp.Response.Body = append([]byte(nil), f.Response.Body...)
	}
	if f.Request.Headers != nil {
		cp.Request.Headers = cloneHeaders(f.Request.Headers)
	}
	if f.Response.Headers != nil {
		cp.Response.Headers = cloneHeaders(f.Response.Headers)
	}
	if f.WSFrames != nil {
		cp.WSFrames = cloneWSFrames(f.WSFrames)
	}
	return cp
}

func cloneWSFrames(in []WSFrame) []WSFrame {
	out := make([]WSFrame, len(in))
	for i := range in {
		out[i] = in[i]
		if in[i].Payload != nil {
			out[i].Payload = append([]byte(nil), in[i].Payload...)
		}
	}
	return out
}

func cloneHeaders(h map[string][]string) map[string][]string {
	out := make(map[string][]string, len(h))
	for k, v := range h {
		out[k] = append([]string(nil), v...)
	}
	return out
}

func matchFilter(f *Flow, filter Filter) bool {
	// Legacy single fields (always AND).
	if filter.Method != "" && !strings.EqualFold(f.Request.Method, filter.Method) {
		return false
	}
	if filter.Status != 0 && f.Response.Status != filter.Status {
		return false
	}
	if filter.Host != "" {
		hay := strings.ToLower(hostOfURL(f.Request.URL) + " " + f.Domain + " " + f.Request.URL)
		if !strings.EqualFold(f.Domain, filter.Host) &&
			!strings.EqualFold(hostOfURL(f.Request.URL), filter.Host) &&
			!strings.Contains(hay, strings.ToLower(filter.Host)) {
			return false
		}
	}
	if filter.Q != "" {
		q := strings.ToLower(filter.Q)
		hay := strings.ToLower(f.Request.Method + " " + f.Request.URL + " " + f.Domain + " " + f.Error)
		if !strings.Contains(hay, q) {
			return false
		}
	}
	// 响应类型下拉：只看响应 Content-Type，不看请求 Accept 等头。
	if filter.RespType != "" && ResponseTypeOf(f.Response.Headers) != filter.RespType {
		return false
	}
	if filter.Device != "" {
		needle := strings.ToLower(filter.Device)
		hay := strings.ToLower(f.ClientAddr + " " + f.Attribution.Device.IP + " " + f.Attribution.Device.MAC + " " + f.Attribution.Device.Name)
		if !strings.Contains(hay, needle) {
			return false
		}
	}
	if filter.RuleID != "" {
		found := false
		for _, id := range f.Attribution.RuleIDs {
			if id == filter.RuleID {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if filter.SubscriptionID != "" {
		found := false
		for _, id := range f.Attribution.SubscriptionIDs {
			if id == filter.SubscriptionID {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if len(filter.Conds) == 0 {
		return true
	}
	op := filter.Op
	if op != CondOR {
		op = CondAND
	}
	if op == CondOR {
		for i := range filter.Conds {
			if matchCond(f, filter.Conds[i]) {
				return true
			}
		}
		return false
	}
	for i := range filter.Conds {
		if !matchCond(f, filter.Conds[i]) {
			return false
		}
	}
	return true
}

func matchCond(f *Flow, c Cond) bool {
	field := strings.ToLower(strings.TrimSpace(c.Field))
	op := strings.ToLower(strings.TrimSpace(c.Op))
	val := c.Value
	if op == "" {
		switch field {
		case "method", "status", "scheme", "protocol", "tag":
			op = "eq"
		default:
			op = "contains"
		}
	}
	var actual string
	switch field {
	case "host":
		actual = f.Domain
		if actual == "" {
			actual = hostOfURL(f.Request.URL)
		}
	case "method":
		actual = f.Request.Method
	case "status":
		if f.Response.Status == 0 {
			actual = ""
		} else {
			actual = fmt.Sprintf("%d", f.Response.Status)
		}
	case "q", "url":
		actual = f.Request.Method + " " + f.Request.URL + " " + f.Domain + " " + f.Error
	case "path":
		actual = pathOfURL(f.Request.URL)
	case "header":
		actual = headersFlat(f.Request.Headers) + " " + headersFlat(f.Response.Headers)
	case "tag":
		actual = strings.Join(f.Tags, " ")
	case "protocol":
		actual = f.Protocol
	case "scheme":
		actual = f.Scheme
	case "highlight":
		actual = f.HighlightColor + " " + f.HighlightLabel
	default:
		actual = f.Request.Method + " " + f.Request.URL + " " + f.Error
	}
	return cmpString(actual, op, val)
}

func cmpString(actual, op, want string) bool {
	switch op {
	case "eq", "=", "==":
		return strings.EqualFold(strings.TrimSpace(actual), strings.TrimSpace(want))
	case "neq", "!=", "ne":
		return !strings.EqualFold(strings.TrimSpace(actual), strings.TrimSpace(want))
	case "contains", "in", "":
		return strings.Contains(strings.ToLower(actual), strings.ToLower(want))
	default:
		return strings.Contains(strings.ToLower(actual), strings.ToLower(want))
	}
}

func headersFlat(h map[string][]string) string {
	if h == nil {
		return ""
	}
	var b strings.Builder
	for k, vv := range h {
		b.WriteString(k)
		b.WriteByte(':')
		b.WriteString(strings.Join(vv, ","))
		b.WriteByte(' ')
	}
	return b.String()
}

func pathOfURL(raw string) string {
	s := raw
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.Index(s, "/"); i >= 0 {
		s = s[i:]
	} else {
		return "/"
	}
	if j := strings.IndexAny(s, "?#"); j >= 0 {
		s = s[:j]
	}
	return s
}

func hostOfURL(raw string) string {
	// Accept absolute or host:port forms without full URL parse dependency.
	s := raw
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.IndexAny(s, "/?"); i >= 0 {
		s = s[:i]
	}
	return s
}
