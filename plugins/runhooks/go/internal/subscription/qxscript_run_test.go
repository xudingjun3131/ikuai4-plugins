package subscription

import (
	"testing"

	"github.com/dop251/goja"
)

// [P0 regression] 转换结果必须能被 goja 编译并执行: 之前 URL 守卫的 return 写在
// 顶层导致 Illegal return statement, 整段脚本从未执行(订阅脚本全是摆设)。
func TestConvertedScriptRunsInGoja(t *testing.T) {
	js, warns := ConvertQXScript(`$done({body: "SCRIPT_RAN"});`, "response-body", `^https://pan\.baidu\.com/`)
	if len(warns) != 0 {
		t.Fatalf("warns=%v", warns)
	}
	run := func(url string) string {
		vm := goja.New()
		flow := vm.NewObject()
		req := vm.NewObject()
		_ = req.Set("url", url)
		_ = flow.Set("request", req)
		_ = flow.Set("response", vm.NewObject())
		_ = vm.Set("flow", flow)
		if _, err := vm.RunString(js); err != nil {
			t.Fatalf("goja 编译失败: %v\n%s", err, js)
		}
		fn, ok := goja.AssertFunction(vm.Get("onResponse"))
		if !ok {
			t.Fatal("onResponse 未定义")
		}
		if _, err := fn(goja.Undefined(), flow); err != nil {
			t.Fatalf("onResponse 执行失败: %v", err)
		}
		resp := flow.Get("response")
		if resp == nil || goja.IsUndefined(resp) || goja.IsNull(resp) {
			return ""
		}
		body := resp.ToObject(vm).Get("body")
		if body == nil || goja.IsUndefined(body) || goja.IsNull(body) {
			return ""
		}
		return body.String()
	}
	if got := run("https://pan.baidu.com/rest/2.0/membership/user"); got != "SCRIPT_RAN" {
		t.Fatalf("匹配 URL 未被改写: body=%q", got)
	}
	if got := run("https://example.com/other"); got == "SCRIPT_RAN" {
		t.Fatal("非匹配 URL 的入口守卫没拦住")
	}
}

// 无 pattern 的脚本同样要能编译执行(不能残留顶层 return)。
func TestConvertedScriptNoPatternRunsInGoja(t *testing.T) {
	js, _ := ConvertQXScript(`$done({body: "OK"});`, "response-body", "")
	vm := goja.New()
	flow := vm.NewObject()
	_ = flow.Set("response", vm.NewObject())
	_ = vm.Set("flow", flow)
	if _, err := vm.RunString(js); err != nil {
		t.Fatalf("goja 编译失败: %v\n%s", err, js)
	}
}

// 真实 BaiduCloud.conf 里的转义 pattern 转成守卫后仍能匹配线上 URL。
func TestConvertedScriptRealPatternMatches(t *testing.T) {
	pattern := `https:\/\/pan\.baidu\.com\/rest\/2\.0\/membership\/user`
	js, _ := ConvertQXScript(`$done({body: "OK"});`, "response-body", pattern)
	vm := goja.New()
	flow := vm.NewObject()
	req := vm.NewObject()
	_ = req.Set("url", "https://pan.baidu.com/rest/2.0/membership/user")
	_ = flow.Set("request", req)
	_ = flow.Set("response", vm.NewObject())
	_ = vm.Set("flow", flow)
	if _, err := vm.RunString(js); err != nil {
		t.Fatalf("goja 编译失败: %v\n%s", err, js)
	}
	fn, _ := goja.AssertFunction(vm.Get("onResponse"))
	if _, err := fn(goja.Undefined(), flow); err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	resp := flow.Get("response")
	var got string
	if resp != nil && !goja.IsUndefined(resp) && !goja.IsNull(resp) {
		if b := resp.ToObject(vm).Get("body"); b != nil && !goja.IsUndefined(b) {
			got = b.String()
		}
	}
	if got != "OK" {
		t.Fatalf("真实 pattern 未匹配, body=%q", got)
	}
}
