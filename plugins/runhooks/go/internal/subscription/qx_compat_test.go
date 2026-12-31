package subscription

import (
	"strings"
	"testing"
)

// [qx-compat] admin 2026-12-14: https://yfamilys.com/quantumultx 下 439 个资源全扫。
// 以下夹具逐字取自线上 .conf（保留 BOM 与形态），锁死无段头模块片段的各类写法。
// 扫描器见 TestQXScan（QX_DIR 指向下载的原文目录）。

func qxAssert(t *testing.T, raw string, wantSkipped int, wantKinds ...string) *Parsed {
	t.Helper()
	p := Parse(raw, FormatAuto)
	if p.Skipped != wantSkipped {
		t.Fatalf("skipped=%d want %d, warnings=%v", p.Skipped, wantSkipped, p.Warnings)
	}
	return p
}

func TestQXCompatBodianRejectPlaceholder(t *testing.T) {
	raw := "\ufeff" + `#!name=波点音乐

^http:\/\/bd-api\.kuwo\.cn\/api\/service\/resource\/musicResource\/.+ _ reject
^https:\/\/bodiancdn\.kuwo\.cn\/.+\.mp4 _ reject
`
	p := qxAssert(t, raw, 0)
	if len(p.Rewrites) != 2 {
		t.Fatalf("rewrites=%+v want 2", p.Rewrites)
	}
	for _, rw := range p.Rewrites {
		if rw.Kind != "reject" {
			t.Fatalf("kind=%q want reject", rw.Kind)
		}
	}
}

func TestQXCompatSpaceSeparatedRules(t *testing.T) {
	raw := "\ufeff" + `#!name= 屏蔽iOS更新

DOMAIN mesu.apple.com url REJECT
DOMAIN gdmf.apple.com url REJECT
`
	p := qxAssert(t, raw, 0)
	if len(p.Rules) != 2 {
		t.Fatalf("rules=%+v want 2", p.Rules)
	}
	for _, r := range p.Rules {
		if r.Type != "DOMAIN" || r.Policy != "REJECT" {
			t.Fatalf("rule=%+v want DOMAIN/REJECT", r)
		}
	}
	raw2 := "\ufeff" + `#!name=番茄小说

DOMAIN p6-ad-sign.byteimg.com REJECT
DOMAIN-SUFFIX byteimg.com DIRECT
`
	p2 := qxAssert(t, raw2, 0)
	if len(p2.Rules) != 2 {
		t.Fatalf("rules=%+v want 2", p2.Rules)
	}
}

func TestQXCompatHostnameAndBlockComment(t *testing.T) {
	raw := "\ufeff" + `#!name=MultiSearch

/*
自用 请根据需求自行修改
*/
hostname = api.21jingji.com service.4gtv.tv
hostname=yfamilys.com,www.google.com
^https?://www\.google\.com/search\?q=.*$ url 302 https://yfamilys.com/shadowrocket
`
	p := qxAssert(t, raw, 0)
	if len(p.MitmHosts) != 4 {
		t.Fatalf("MitmHosts=%v want 4", p.MitmHosts)
	}
	if len(p.Rewrites) != 1 || p.Rewrites[0].Kind != "redirect" {
		t.Fatalf("rewrites=%+v want 1 redirect", p.Rewrites)
	}
}

func TestQXCompatRegexWithSpaces(t *testing.T) {
	// AdBlock.conf L150: 正则里含空格(x-oss-process 参数), 不能按 Fields 取 action
	raw := "\ufeff" + `#!name= NoAd

^https?:\/\/cube\.elemecdn\.com\/[\w\/]+\.jpeg\?x-oss-process=image\/resize m_fill w_\d{3} h_\d{4}\/format webp\/ url reject
`
	p := qxAssert(t, raw, 0)
	if len(p.Rewrites) != 1 || p.Rewrites[0].Kind != "reject" {
		t.Fatalf("rewrites=%+v want 1 reject", p.Rewrites)
	}
}

func TestQXCompatScriptSegmentGenericAndRewrite(t *testing.T) {
	raw := `#!name =NodeLinkCheck
[Script]
generic script-path=https://raw.githubusercontent.com/example/NodeLinkCheck.js, tag=代理链路检测
`
	p := qxAssert(t, raw, 0)
	if len(p.Scripts) != 1 || !strings.Contains(p.Scripts[0].URL, "NodeLinkCheck.js") {
		t.Fatalf("scripts=%+v want 1", p.Scripts)
	}
	raw2 := `#!name=丁香医考
[Script]
^http[s]?:\/\/exam.dxy.cn url script-response-body https://raw.githubusercontent.com/example/dXyk.js
hostname = exam.dxy.cn
`
	p2 := qxAssert(t, raw2, 0)
	if len(p2.Rewrites) != 1 || p2.Rewrites[0].Kind != "script-response-body" {
		t.Fatalf("rewrites=%+v", p2.Rewrites)
	}
	if len(p2.MitmHosts) != 1 || p2.MitmHosts[0] != "exam.dxy.cn" {
		t.Fatalf("MitmHosts=%v", p2.MitmHosts)
	}
}

func TestQXCompatNonSubscriptionFilesGetOneClearWarning(t *testing.T) {
	js := `// 节点信息查询
const BASE_URL = "https://example.com";
var city0 = "x";
function onResponse(flow){ $done(null); }
`
	p := Parse(js, FormatAuto)
	if p.Skipped != 1 || len(p.Warnings) != 1 {
		t.Fatalf("skipped=%d warnings=%v want 1 clear warning", p.Skipped, p.Warnings)
	}
	if !strings.Contains(p.Warnings[0], "不是订阅配置") {
		t.Fatalf("warning=%q", p.Warnings[0])
	}
	task := `{
  "name": "yfamily task",
  "task": ["9 9 * * * https://example.com/movie.js, tag=热映电影"]
}`
	p2 := Parse(task, FormatAuto)
	if p2.Skipped != 1 || !strings.Contains(p2.Warnings[0], "不是订阅配置") {
		t.Fatalf("task warnings=%v", p2.Warnings)
	}
}
