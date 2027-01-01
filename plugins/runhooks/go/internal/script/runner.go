// Package script runs sandboxed JS (goja) rewrite scripts as a ProxyHooks slot.
package script

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
	"github.com/GitterBois/runhooks/internal/protocol"

	"github.com/GitterBois/runhooks/internal/httpx"
	"github.com/GitterBois/runhooks/internal/proxy"
)

// Runner loads $DATA/scripts/*.js and implements proxy.ProxyHooks.
// Sandbox: only flow.request/response fields; no OS/network; timeout kills loops.
//
// [v1.1.8] v1.1.7 测试报告 §3.6 指出「脚本 100ms timeout / 异常静默跳过,
// 改包不生效但不报错」。现在每次 timeout / 加载失败 / 钩子抛错都记入环形
// 缓冲, 经 GET /api/diagnostics 暴露给运维台, 不再无声无息。
type Runner struct {
	mu      sync.RWMutex
	dir     string
	timeout time.Duration
	scripts []namedScript

	errMu sync.Mutex
	errs  []ScriptError
}

// ScriptError is one surfaced script failure (script name, phase, message,
// first/last timestamp and how many times it repeated consecutively).
type ScriptError struct {
	Script  string    `json:"script"`
	Phase   string    `json:"phase"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
	Count   int       `json:"count"`
}

const maxScriptErrors = 50

func (r *Runner) recordError(script, phase string, err error) {
	if err == nil {
		return
	}
	msg := err.Error()
	now := time.Now().UTC()
	r.errMu.Lock()
	defer r.errMu.Unlock()
	if n := len(r.errs); n > 0 {
		last := &r.errs[n-1]
		if last.Script == script && last.Phase == phase && last.Message == msg {
			last.Count++
			last.At = now
			return
		}
	}
	r.errs = append(r.errs, ScriptError{
		Script: script, Phase: phase, Message: msg, At: now, Count: 1,
	})
	if len(r.errs) > maxScriptErrors {
		r.errs = append([]ScriptError(nil), r.errs[len(r.errs)-maxScriptErrors:]...)
	}
}

// Errors returns the most recent surfaced script failures, newest first.
func (r *Runner) Errors() []ScriptError {
	r.errMu.Lock()
	defer r.errMu.Unlock()
	out := make([]ScriptError, len(r.errs))
	for i := range r.errs {
		out[len(out)-1-i] = r.errs[i]
	}
	return out
}

// ResetErrors clears the surfaced failures (DELETE /api/diagnostics).
func (r *Runner) ResetErrors() {
	r.errMu.Lock()
	r.errs = nil
	r.errMu.Unlock()
}

// Timeout reports the configured per-script execution budget.
func (r *Runner) Timeout() time.Duration {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.timeout
}

type namedScript struct {
	name       string
	src        string
	prog       *goja.Program // 预编译, 避免每个 flow 重新解析大脚本
	compileErr error
}

// NewRunner loads scripts from dataDir/scripts (creates dir if missing).
func NewRunner(dataDir string, timeout time.Duration) (*Runner, error) {
	if timeout <= 0 {
		timeout = 100 * time.Millisecond
	}
	r := &Runner{
		dir:     filepath.Join(dataDir, "scripts"),
		timeout: timeout,
	}
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return nil, fmt.Errorf("script: mkdir: %w", err)
	}
	if err := r.Reload(); err != nil {
		return nil, err
	}
	return r, nil
}

// Reload re-reads all *.js files from the scripts directory.
// [v1.7.2.34] 同时加载需求组私有脚本 <scriptsDir>/.groups/<groupID>/*.js
// (私有脚本不再放公共脚本目录, 但运行时仍要执行)。
func (r *Runner) Reload() error {
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		return fmt.Errorf("script: readdir: %w", err)
	}
	type scriptFile struct{ name, path string }
	var files []scriptFile
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".js") {
			continue
		}
		files = append(files, scriptFile{e.Name(), filepath.Join(r.dir, e.Name())})
	}
	if gents, err := os.ReadDir(filepath.Join(r.dir, groupScriptsDir)); err == nil {
		for _, ge := range gents {
			if !ge.IsDir() || !validGroupID(ge.Name()) {
				continue
			}
			pents, err := os.ReadDir(filepath.Join(r.dir, groupScriptsDir, ge.Name()))
			if err != nil {
				continue
			}
			for _, pe := range pents {
				if pe.IsDir() || !strings.HasSuffix(strings.ToLower(pe.Name()), ".js") {
					continue
				}
				files = append(files, scriptFile{pe.Name(), filepath.Join(r.dir, groupScriptsDir, ge.Name(), pe.Name())})
			}
		}
	}
	seen := make(map[string]bool, len(files))
	var list []namedScript
	for _, f := range files {
		if seen[f.name] {
			continue
		}
		seen[f.name] = true
		b, err := os.ReadFile(f.path)
		if err != nil {
			return fmt.Errorf("script: read %s: %w", f.name, err)
		}
		// [compile-cache] goja.Compile 一次, 之后每个 flow 用 RunProgram 复用字节码。
		// 订阅脚本可达数百 KB(BaiduCloud/kuwo), 每请求重新解析会在 100ms 预算内超时。
		prog, cerr := goja.Compile(f.name, string(b), false)
		list = append(list, namedScript{name: f.name, src: string(b), prog: prog, compileErr: cerr})
	}
	r.mu.Lock()
	r.scripts = list
	r.mu.Unlock()
	return nil
}

// OnRequest implements proxy.ProxyHooks.
func (r *Runner) OnRequest(req *http.Request) (*http.Request, *http.Response, proxy.RequestAction) {
	if req == nil {
		return req, nil, proxy.RequestContinue
	}
	r.mu.RLock()
	scripts := append([]namedScript(nil), r.scripts...)
	timeout := r.timeout
	r.mu.RUnlock()
	if len(scripts) == 0 {
		return req, nil, proxy.RequestContinue
	}
	fr, err := snapshotRequest(req)
	if err != nil {
		return req, nil, proxy.RequestContinue
	}
	original := cloneFlowReq(fr)
	for _, s := range scripts {
		if err := r.runPhase(s, "onRequest", fr, nil, timeout); err != nil {
			// 改写保持原文不生效, 但错误必须可见(测试报告 §3.6 静默跳过)。
			r.recordError(s.name, "onRequest", err)
			continue
		}
	}
	// [v1.1.8] 只有脚本真的改动了快照才回写: 否则会无谓重建头部、把
	// gzip 响应的 Content-Encoding 清掉, 让「无脚本生效」也破坏转发。
	if flowReqChanged(original, fr) {
		applyRequest(req, fr)
	}
	return req, nil, proxy.RequestContinue
}

// OnResponse implements proxy.ProxyHooks.
func (r *Runner) OnResponse(resp *http.Response) (*http.Response, proxy.ResponseAction) {
	if resp == nil {
		return resp, proxy.ResponseContinue
	}
	r.mu.RLock()
	scripts := append([]namedScript(nil), r.scripts...)
	timeout := r.timeout
	r.mu.RUnlock()
	if len(scripts) == 0 {
		return resp, proxy.ResponseContinue
	}
	var fr *flowReq
	if resp.Request != nil {
		fr, _ = snapshotRequest(resp.Request)
	}
	fs, err := snapshotResponse(resp)
	if err != nil {
		return resp, proxy.ResponseContinue
	}
	original := cloneFlowResp(fs)
	for _, s := range scripts {
		if err := r.runPhase(s, "onResponse", fr, fs, timeout); err != nil {
			r.recordError(s.name, "onResponse", err)
			continue
		}
	}
	if fs.bodyErr != nil {
		// 懒加载读取失败保持旧语义：不回写脚本快照，已读取的字节仍可由
		// readAllBody 重建的 reader 继续转发。
		return resp, proxy.ResponseContinue
	}
	if flowRespChanged(original, fs) {
		applyResponse(resp, fs)
	}
	return resp, proxy.ResponseContinue
}

func (r *Runner) runPhase(s namedScript, phase string, req *flowReq, resp *flowResp, timeout time.Duration) error {
	vm := goja.New()
	// Minimal sandbox: no require, no process — only flow object we inject.
	flowObj := vm.NewObject()
	if req != nil {
		_ = flowObj.Set("request", reqToJS(vm, req))
	}
	if resp != nil {
		_ = flowObj.Set("response", respToJS(vm, resp))
	}
	_ = vm.Set("flow", flowObj)
	protocol.MustInstallJS(vm)

	done := make(chan error, 1)
	go func() {
		if s.prog == nil {
			cerr := s.compileErr
			if cerr == nil {
				cerr = fmt.Errorf("预编译失败")
			}
			done <- fmt.Errorf("%s load: %w", s.name, cerr)
			return
		}
		_, err := vm.RunProgram(s.prog)
		if err != nil {
			done <- fmt.Errorf("%s load: %w", s.name, err)
			return
		}
		fn, ok := goja.AssertFunction(vm.Get(phase))
		if !ok {
			done <- nil // optional hook
			return
		}
		_, err = fn(goja.Undefined(), flowObj)
		done <- err
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			return err
		}
		// Pull mutations back from JS objects.
		if req != nil {
			if v := flowObj.Get("request"); v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
				jsToReq(vm, v.ToObject(vm), req)
			}
		}
		if resp != nil {
			if v := flowObj.Get("response"); v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
				jsToResp(vm, v.ToObject(vm), resp)
			}
		}
		return nil
	case <-timer.C:
		vm.Interrupt("script timeout")
		<-done // wait for goroutine exit after interrupt
		return fmt.Errorf("%s: timeout", s.name)
	}
}

type flowReq struct {
	Method  string
	URL     string
	Headers map[string]string
	Body    string
}

type flowResp struct {
	Status  int
	Headers map[string]string
	Body    string

	// body 是按需加载的：脚本只读 URL/headers 时，转发体必须继续流式下发，
	// 不能在 JS 执行前先 io.ReadAll。bodyLoaded 表示 JS 已读或已写 body；
	// originalBody 只在真正读取原响应时保存，用于区分「读过」与「改过」。
	bodyLoaded   bool
	bodyReplaced bool
	originalBody string
	bodyErr      error
	loadBody     func() error
}

func (f *flowResp) ensureBody() error {
	if f == nil {
		return nil
	}
	if f.bodyLoaded {
		return f.bodyErr
	}
	f.bodyLoaded = true
	if f.loadBody == nil {
		f.originalBody = f.Body
		return nil
	}
	if err := f.loadBody(); err != nil {
		f.bodyErr = err
		return err
	}
	return nil
}

func cloneFlowReq(f *flowReq) *flowReq {
	if f == nil {
		return nil
	}
	out := *f
	out.Headers = cloneHeaders(f.Headers)
	return &out
}

func cloneFlowResp(f *flowResp) *flowResp {
	if f == nil {
		return nil
	}
	out := *f
	out.Headers = cloneHeaders(f.Headers)
	out.loadBody = nil // 比较快照不能再次消费原响应流
	return &out
}

func cloneHeaders(h map[string]string) map[string]string {
	out := make(map[string]string, len(h))
	for k, v := range h {
		out[k] = v
	}
	return out
}

func sameHeaders(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func flowReqChanged(a, b *flowReq) bool {
	if a == nil || b == nil {
		return false
	}
	return a.Method != b.Method || a.URL != b.URL || a.Body != b.Body || !sameHeaders(a.Headers, b.Headers)
}

func flowRespChanged(a, b *flowResp) bool {
	if a == nil || b == nil {
		return false
	}
	if a.Status != b.Status || !sameHeaders(a.Headers, b.Headers) {
		return true
	}
	if b.bodyReplaced {
		return true
	}
	if b.bodyLoaded {
		return b.originalBody != b.Body
	}
	// 兼容直接构造 flowResp 的旧测试/调用；真正的懒加载快照在这里 Body 为空。
	return a.Body != b.Body
}

func snapshotRequest(req *http.Request) (*flowReq, error) {
	body, err := readAllBody(&req.Body)
	if err != nil {
		return nil, err
	}
	u := ""
	if req.URL != nil {
		u = req.URL.String()
	}
	return &flowReq{
		Method:  req.Method,
		URL:     u,
		Headers: flatHeaders(req.Header),
		Body:    string(body),
	}, nil
}

func snapshotResponse(resp *http.Response) (*flowResp, error) {
	fs := &flowResp{
		Status:  resp.StatusCode,
		Headers: flatHeaders(resp.Header),
	}
	// 脚本拿到的 response.body 是按需属性。只有 JS 实际读取/改写 body 时，
	// 才将完整响应读入内存；只检查 URL/headers 的脚本不得阻断流式转发。
	fs.loadBody = func() error {
		b, err := readAllBody(&resp.Body)
		fs.Body = string(b)
		fs.originalBody = fs.Body
		return err
	}
	return fs, nil
}

func readAllBody(body *io.ReadCloser) ([]byte, error) {
	if body == nil || *body == nil {
		return nil, nil
	}
	b, err := io.ReadAll(*body)
	_ = (*body).Close()
	*body = io.NopCloser(bytes.NewReader(b))
	return b, err
}

func flatHeaders(h http.Header) map[string]string {
	out := make(map[string]string, len(h))
	for k, vs := range h {
		if len(vs) > 0 {
			out[k] = vs[0]
		}
	}
	return out
}

func applyRequest(req *http.Request, fr *flowReq) {
	if fr == nil {
		return
	}
	if fr.Method != "" {
		req.Method = fr.Method
	}
	if fr.URL != "" && req.URL != nil {
		// [compat-400] 脚本只改 headers/body 时绝不能重建 URL: MITM 路径的
		// req.URL.String() 是 https://host:443/, 重建会把 req.Host 塞成带默认
		// 端口的 mail.163.com:443, 部分站点 nginx 直接回 400(mail.163.com 实锤)。
		// 只有脚本真的改了 URL 才回写, 且 Host 头一律剥掉 :443 / :80。
		if fr.URL != req.URL.String() {
			if u, err := http.NewRequest(fr.Method, fr.URL, nil); err == nil && u.URL != nil {
				// Preserve scheme/host for relative rewrites; full URL preferred.
				req.URL = u.URL
				if u.URL.Host != "" {
					h := u.URL.Host
					if host, port, err := net.SplitHostPort(h); err == nil &&
						((u.URL.Scheme == "https" && port == "443") || (u.URL.Scheme == "http" && port == "80")) {
						h = host
					}
					req.Host = h
				}
			}
		}
	}
	req.Header = make(http.Header)
	for k, v := range fr.Headers {
		req.Header.Set(k, v)
	}
	b := []byte(fr.Body)
	req.Body = io.NopCloser(bytes.NewReader(b))
	req.ContentLength = int64(len(b))
	// [v1.1.8] 脚本注入的是明文 body; 去掉残留的 Content-Encoding, 并统一
	// 重算 Content-Length / 清掉针对旧 body 的校验头(测试报告 §3.6 一致性风险)。
	httpx.StripContentEncoding(req.Header)
	httpx.NormalizeBodyHeaders(req.Header, len(b))
}

func applyResponse(resp *http.Response, fs *flowResp) {
	if fs == nil {
		return
	}
	if fs.Status > 0 {
		resp.StatusCode = fs.Status
		resp.Status = http.StatusText(fs.Status)
	}
	resp.Header = make(http.Header)
	for k, v := range fs.Headers {
		resp.Header.Set(k, v)
	}
	// 未读取/改写 body 时保留原转发流与原编码头，不能因为脚本只是改了 headers
	// 就把 gzip body 当作明文重算 Content-Length，否则客户端会按错误编码解析。
	if !fs.bodyLoaded {
		return
	}
	b := []byte(fs.Body)
	resp.Body = io.NopCloser(bytes.NewReader(b))
	resp.ContentLength = int64(len(b))
	// [v1.1.8] 同上: 脚本改写后 body 是明文, 头部必须自洽。
	httpx.StripContentEncoding(resp.Header)
	httpx.NormalizeBodyHeaders(resp.Header, len(b))
}

func reqToJS(vm *goja.Runtime, fr *flowReq) *goja.Object {
	o := vm.NewObject()
	_ = o.Set("method", fr.Method)
	_ = o.Set("url", fr.URL)
	_ = o.Set("body", fr.Body)
	h := vm.NewObject()
	for k, v := range fr.Headers {
		_ = h.Set(k, v)
	}
	_ = o.Set("headers", h)
	return o
}

func respToJS(vm *goja.Runtime, fs *flowResp) *goja.Object {
	o := vm.NewObject()
	_ = o.Set("status", fs.Status)
	// getter 只有在 JS 真正读取 body 时才消费响应流；setter 只写新值，
	// 不为「覆盖写」额外读取旧 body。两种路径都保留 resp.body 的字符串 API。
	_ = o.DefineAccessorProperty("body",
		vm.ToValue(func(goja.FunctionCall) goja.Value {
			if err := fs.ensureBody(); err != nil {
				panic(vm.ToValue(err.Error()))
			}
			return vm.ToValue(fs.Body)
		}),
		vm.ToValue(func(call goja.FunctionCall) goja.Value {
			fs.Body = call.Argument(0).String()
			fs.bodyLoaded = true
			fs.bodyReplaced = true
			return goja.Undefined()
		}),
		goja.FLAG_TRUE, goja.FLAG_TRUE)
	h := vm.NewObject()
	for k, v := range fs.Headers {
		_ = h.Set(k, v)
	}
	_ = o.Set("headers", h)
	return o
}

func jsToReq(vm *goja.Runtime, o *goja.Object, fr *flowReq) {
	if o == nil {
		return
	}
	if v := o.Get("method"); v != nil && !goja.IsUndefined(v) {
		fr.Method = v.String()
	}
	if v := o.Get("url"); v != nil && !goja.IsUndefined(v) {
		fr.URL = v.String()
	}
	if v := o.Get("body"); v != nil && !goja.IsUndefined(v) {
		fr.Body = v.String()
	}
	if v := o.Get("headers"); v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
		fr.Headers = jsHeaders(v.ToObject(vm))
	}
}

func jsToResp(vm *goja.Runtime, o *goja.Object, fs *flowResp) {
	if o == nil || fs == nil {
		return
	}
	if v := o.Get("status"); v != nil && !goja.IsUndefined(v) {
		fs.Status = int(v.ToInteger())
	}
	// 脚本没触碰 body 时不能通过属性 getter 把它加载回来；读取/改写后
	// 再回拉最终值，保留兼容的 resp.body 字符串语义。
	if fs.bodyLoaded {
		if v := o.Get("body"); v != nil && !goja.IsUndefined(v) {
			next := v.String()
			if next != fs.Body {
				fs.Body = next
				fs.bodyReplaced = true
			}
		}
	}
	if v := o.Get("headers"); v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
		fs.Headers = jsHeaders(v.ToObject(vm))
	}
}

func jsHeaders(o *goja.Object) map[string]string {
	out := make(map[string]string)
	if o == nil {
		return out
	}
	for _, k := range o.Keys() {
		v := o.Get(k)
		if v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
			out[k] = v.String()
		}
	}
	return out
}
