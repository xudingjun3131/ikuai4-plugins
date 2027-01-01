package protocol

// 原生协议处理器注册表：netloom 从「HTTP 观测台」升级为「全功能解密改写平台」的核心。
// 每个私有加密协议（UPM / AES / SM4 / 私有 TCP 帧等）以独立 Handler 接入，
// 按 host/path/方法精确匹配、按优先级排序，带 panic 隔离与连续失败熔断，
// 单个处理器异常不影响代理主链路与其它需求组。

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type RequestAction int

const (
	RequestContinue RequestAction = iota
	RequestDrop
	RequestRespond
)

type ResponseAction int

const (
	ResponseContinue ResponseAction = iota
	ResponseDrop
)

// Handler 是单个私有协议的原生解密/改写处理器。实现必须并发安全。
type Handler interface {
	Name() string
	Priority() int
	Enabled() bool
	Match(*http.Request) bool
	OnRequest(*http.Request) (*http.Request, *http.Response, RequestAction)
	OnResponse(*http.Response) (*http.Response, ResponseAction)
}

// Stat 是单个处理器的运行统计。
type Stat struct {
	Name         string    `json:"name"`
	Enabled      bool      `json:"enabled"`
	Hits         uint64    `json:"hits"`
	Mutated      uint64    `json:"mutated"`
	Errors       uint64    `json:"errors"`
	Panics       uint64    `json:"panics"`
	CircuitOpen  bool      `json:"circuitOpen"`
	LastHit      time.Time `json:"lastHit,omitempty"`
	LastError    string    `json:"lastError,omitempty"`
	AvgLatencyMs float64   `json:"avgLatencyMs"`
	MaxRPS       int       `json:"maxRps,omitempty"`
	MaxInFlight  int       `json:"maxInFlight,omitempty"`
	Rejected     uint64    `json:"rejected"`
	totalLatency int64
}

type handlerLimit struct {
	maxRPS      int
	maxInFlight int
	count       int
	window      time.Time
	inFlight    int
	rejected    uint64
}

type circuit struct {
	failures int
	openUntil time.Time
}

// Registry 管理所有原生处理器，带熔断与热启停。
type Registry struct {
	mu       sync.RWMutex
	handlers []Handler
	stats    map[string]*Stat
	circuits map[string]*circuit
	errorLimit int
	cooldown   time.Duration
	limits     map[string]*handlerLimit
}

func NewRegistry() *Registry {
	return &Registry{
		stats:      map[string]*Stat{},
		circuits:   map[string]*circuit{},
		errorLimit: 5,
		cooldown:   60 * time.Second,
	}
}

func (r *Registry) Register(h Handler) {
	if h == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	name := h.Name()
	for i, old := range r.handlers {
		if old.Name() == name {
			r.handlers[i] = h
			sort.SliceStable(r.handlers, func(a, b int) bool {
				return r.handlers[a].Priority() > r.handlers[b].Priority()
			})
			return
		}
	}
	r.handlers = append(r.handlers, h)
	sort.SliceStable(r.handlers, func(a, b int) bool {
		return r.handlers[a].Priority() > r.handlers[b].Priority()
	})
	if _, ok := r.stats[name]; !ok {
		r.stats[name] = &Stat{Name: name, Enabled: h.Enabled()}
	}
}

func (r *Registry) SetEnabled(name string, enabled bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, h := range r.handlers {
		if h.Name() == name {
			if setter, ok := h.(interface{ SetEnabled(bool) }); ok {
				setter.SetEnabled(enabled)
			}
			if st := r.stats[name]; st != nil {
				st.Enabled = enabled
			}
			if !enabled {
				delete(r.circuits, name)
				if st := r.stats[name]; st != nil {
					st.CircuitOpen = false
				}
			}
			return true
		}
	}
	return false
}

func (r *Registry) Stats() []Stat {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Stat, 0, len(r.stats))
	for _, st := range r.stats {
		cp := *st
		if st.Hits > 0 {
			cp.AvgLatencyMs = float64(st.totalLatency) / float64(st.Hits) / float64(time.Millisecond)
		}
		if c := r.circuits[st.Name]; c != nil && time.Now().Before(c.openUntil) {
			cp.CircuitOpen = true
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (r *Registry) ResetStats(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if name == "" {
		r.stats = map[string]*Stat{}
		r.circuits = map[string]*circuit{}
		return
	}
	delete(r.stats, name)
	delete(r.circuits, name)
}

// SetLimits 为单个处理器设置配额（0 表示不限制），防止重型加解密吃满 CPU。
func (r *Registry) SetLimits(name string, maxRPS, maxInFlight int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	found := false
	for _, h := range r.handlers {
		if h.Name() == name { found = true; break }
	}
	if !found { return false }
	if r.limits == nil { r.limits = map[string]*handlerLimit{} }
	l := r.limits[name]
	if l == nil { l = &handlerLimit{}; r.limits[name] = l }
	l.maxRPS, l.maxInFlight = maxRPS, maxInFlight
	if st := r.stats[name]; st != nil { st.MaxRPS, st.MaxInFlight = maxRPS, maxInFlight }
	return true
}

// allow 做令牌桶 + 并发配额检查；通过时占用 inFlight，调用方必须 release。
func (r *Registry) allow(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.limits[name]
	if l == nil || (l.maxRPS <= 0 && l.maxInFlight <= 0) { return true }
	now := time.Now()
	if l.maxRPS > 0 {
		if now.Sub(l.window) >= time.Second { l.window, l.count = now, 0 }
		if l.count >= l.maxRPS {
			l.rejected++
			if st := r.stats[name]; st != nil { st.Rejected++ }
			return false
		}
		l.count++
	}
	if l.maxInFlight > 0 && l.inFlight >= l.maxInFlight {
		l.rejected++
		if st := r.stats[name]; st != nil { st.Rejected++ }
		if l.maxRPS > 0 { l.count-- }
		return false
	}
	l.inFlight++
	return true
}

func (r *Registry) release(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l := r.limits[name]; l != nil && l.inFlight > 0 { l.inFlight-- }
}

func (r *Registry) circuitOpen(name string) bool {
	r.mu.RLock()
	c := r.circuits[name]
	open := c != nil && time.Now().Before(c.openUntil)
	r.mu.RUnlock()
	return open
}

func (r *Registry) record(name string, start time.Time, mutated bool, err error, panicked bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.stats[name]
	if st == nil {
		st = &Stat{Name: name}
		r.stats[name] = st
	}
	atomic.AddUint64(&st.Hits, 1)
	if mutated {
		atomic.AddUint64(&st.Mutated, 1)
	}
	st.totalLatency += time.Since(start).Nanoseconds()
	st.LastHit = time.Now()
	c := r.circuits[name]
	if c == nil {
		c = &circuit{}
		r.circuits[name] = c
	}
	if err != nil || panicked {
		atomic.AddUint64(&st.Errors, 1)
		if panicked {
			atomic.AddUint64(&st.Panics, 1)
		}
		if err != nil {
			st.LastError = err.Error()
		} else {
			st.LastError = "panic recovered"
		}
		c.failures++
		if c.failures >= r.errorLimit {
			c.openUntil = time.Now().Add(r.cooldown)
			c.failures = 0
			st.CircuitOpen = true
		}
	} else {
		c.failures = 0
		st.CircuitOpen = false
		st.LastError = ""
	}
}

func (r *Registry) matching(req *http.Request) []Handler {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []Handler
	for _, h := range r.handlers {
		if !h.Enabled() || r.circuitOpen(h.Name()) {
			continue
		}
		if h.Match(req) {
			out = append(out, h)
		}
	}
	return out
}

// OnRequest 顺序执行命中的原生处理器；发生 panic 时隔离并熔断，不中断代理。
func (r *Registry) OnRequest(req *http.Request) (*http.Request, *http.Response, RequestAction) {
	if req == nil {
		return req, nil, RequestContinue
	}
	for _, h := range r.matching(req) {
		if !r.allow(h.Name()) { continue }
		start := time.Now()
		mutated := false
		var err error
		var panicked bool
		func() {
			defer func() {
				if p := recover(); p != nil {
					panicked = true
					err = fmt.Errorf("panic: %v", p)
				}
			}()
			nreq, resp, action := h.OnRequest(req)
			if nreq != nil && nreq != req {
				req = nreq
				mutated = true
			}
			if resp != nil || action != RequestContinue {
				mutated = true
			}
		}()
		r.release(h.Name())
		r.record(h.Name(), start, mutated, err, panicked)
	}
	return req, nil, RequestContinue
}

// OnResponse 逆序执行命中的原生处理器。
func (r *Registry) OnResponse(resp *http.Response) (*http.Response, ResponseAction) {
	if resp == nil || resp.Request == nil {
		return resp, ResponseContinue
	}
	hs := r.matching(resp.Request)
	for i := len(hs) - 1; i >= 0; i-- {
		h := hs[i]
		if !r.allow(h.Name()) { continue }
		start := time.Now()
		mutated := false
		var err error
		var panicked bool
		func() {
			defer func() {
				if p := recover(); p != nil {
					panicked = true
					err = fmt.Errorf("panic: %v", p)
				}
			}()
			nresp, action := h.OnResponse(resp)
			if nresp != nil && nresp != resp {
				resp = nresp
				mutated = true
			}
			if action != ResponseContinue {
				mutated = true
			}
		}()
		r.release(h.Name())
		r.record(h.Name(), start, mutated, err, panicked)
	}
	return resp, ResponseContinue
}

// MatchSpec 是配置驱动的通用匹配器（host/path/方法/请求头）。
type MatchSpec struct {
	Hosts   []string          `json:"hosts,omitempty"`
	Paths   []string          `json:"paths,omitempty"`
	Methods []string          `json:"methods,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

func (m MatchSpec) Match(req *http.Request) bool {
	if req == nil || req.URL == nil {
		return false
	}
	host := strings.ToLower(req.URL.Hostname())
	if len(m.Hosts) > 0 {
		ok := false
		for _, h := range m.Hosts {
			h = strings.ToLower(h)
			if h == host || (strings.HasPrefix(h, "*.") && strings.HasSuffix(host, h[1:])) || strings.Contains(host, h) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if len(m.Methods) > 0 {
		ok := false
		for _, meth := range m.Methods {
			if strings.EqualFold(meth, req.Method) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if len(m.Paths) > 0 {
		ok := false
		for _, p := range m.Paths {
			if matched, err := regexp.MatchString(p, req.URL.Path); err == nil && matched {
				ok = true
				break
			}
			if p == req.URL.Path || strings.HasPrefix(req.URL.Path, strings.TrimSuffix(p, "*")) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	for k, v := range m.Headers {
		if !strings.EqualFold(req.Header.Get(k), v) {
			return false
		}
	}
	return len(m.Hosts)+len(m.Paths)+len(m.Methods)+len(m.Headers) > 0
}
