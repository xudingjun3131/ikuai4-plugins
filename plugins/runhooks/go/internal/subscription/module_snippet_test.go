package subscription

import (
	"strings"
	"testing"
)

// [module-snippet] admin 2026-12-14: https://yfamilys.com/rewrite/BaiduCloud.conf
// 逐字复刻线上原文(含 UTF-8 BOM 与转义反斜杠), 不手抄、不改转义层数。
const yfamilyBaiduCloudRaw = "\ufeff" + `#!name=百度云加速

#!desc=百度云倍速播放

#!homepage=https://yfamilys.com

#!author=NobyDa

#!icon=https://raw.githubusercontent.com/deezertidal/private/main/icons/baiducloud.png





hostname =pan.baidu.com





https:\/\/pan\.baidu\.com\/rest\/2\.0\/membership\/user url script-response-body https://raw.githubusercontent.com/NobyDa/Script/master/Surge/JS/BaiduCloud.js

`

func TestParseYFamilyModuleSnippetAuto(t *testing.T) {
	p := Parse(yfamilyBaiduCloudRaw, FormatAuto)
	if p.Format != string(FormatSurge) {
		t.Fatalf("format=%s want surge (无段头重写模块不能再判 list)", p.Format)
	}
	if p.Skipped != 0 {
		t.Fatalf("skipped=%d want 0, warnings=%v", p.Skipped, p.Warnings)
	}
	if len(p.Warnings) != 0 {
		t.Fatalf("warnings=%v want empty", p.Warnings)
	}
	foundHost := false
	for _, h := range p.MitmHosts {
		if h == "pan.baidu.com" {
			foundHost = true
		}
	}
	if !foundHost {
		t.Fatalf("MitmHosts=%v 缺 pan.baidu.com", p.MitmHosts)
	}
	foundRewrite, foundScript := false, false
	for _, rw := range p.Rewrites {
		if rw.Kind == "script-response-body" && strings.Contains(rw.Raw, "pan") {
			foundRewrite = true
		}
	}
	for _, sc := range p.Scripts {
		if strings.Contains(sc.URL, "BaiduCloud.js") {
			foundScript = true
		}
	}
	if !foundRewrite {
		t.Fatalf("Rewrites=%+v 缺 script-response-body", p.Rewrites)
	}
	if !foundScript {
		t.Fatalf("Scripts=%+v 缺 BaiduCloud.js", p.Scripts)
	}
	a := Adapt(p)
	if len(a.Scope.Domains) == 0 {
		t.Fatalf("Adapt 未产出解密域名: %+v", a.Scope)
	}
}

// 回归: 普通域名列表不得被新判定误伤(仍走 list)。
func TestModuleSnippetDetectionDoesNotBreakPlainList(t *testing.T) {
	cases := []string{
		"example.com\n",
		"DOMAIN,a.com\nDOMAIN-SUFFIX,b.com\n",
		"# 注释里提到 script-response-body 也不该改判\nDOMAIN,a.com\n",
	}
	for _, c := range cases {
		if got := DetectFormat(c); got != FormatList {
			t.Fatalf("DetectFormat(%q)=%s want list", c, got)
		}
	}
	_ = yfamilyBaiduCloudRaw
}
