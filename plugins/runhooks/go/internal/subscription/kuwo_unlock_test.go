package subscription

import (
	"strings"
	"testing"
)

// [kuwo] admin 2026-12-14: https://yfamilys.com/rewrite/kuwo-unlock.conf
// 线上原文逐字复刻(含重复元数据头与 Surge [Script] 正则), 不手抄转义层数。
const kuwoUnlockRaw = `#!name=酷我音乐会员

#!desc=酷我音乐会员解锁

#!homepage=https://yfamilys.com

#!author=yingzi

#!icon=https://raw.githubusercontent.com/deezertidal/private/main/icons/kuwosvip.png


#!name=酷我音乐会员

#!desc=酷我音乐会员解锁

#!homepage=https://yfamilys.com

#!author=yingzi

#!icon=https://raw.githubusercontent.com/deezertidal/private/main/icons/kuwosvip.png


[Rule]
USER-AGENT,KWPlayer*,PROXY
HOST-SUFFIX,kuwo.cn,PROXY

[Script]
http-response ^(?!.*img).*?kuwo\.cn(/vip|/openapi)?(/enc|/audi.tion|/v[\d]/(user/vip\?(vers|apiVersion|platform|op\=ui|_t)|theme\?op=gd|sysinfo\?op=getRePayAndDoPayBoxNew|api(/pay)?/((user/personal/)?user/info|payInfo/kwplayer/payMiniBar|advert/(myPage|iListen|album))|album/(adBar|myRec/vipMusic))|/kuwopay/vip-tab/setting|/(audioApi/)?a\.p($|\?op\=getvip|.*?ptype\=vip)|/mobi\.s\?f\=kwxs|/music\.pay\?newver\=3$|/(EcomResource|(Mobile)?Ad)Serv(er|ice)) script-path=https://kw.sub-domain.workers.dev/kw.js, requires-body=true, timeout=60, tag=酷我音乐, img-url=https://file.napi.ltd/Static/Image/KuWo.png

[Mitm]
hostname = *.kuwo.cn`

func TestParseKuwoUnlockSurge(t *testing.T) {
	p := Parse(kuwoUnlockRaw, FormatAuto)
	if p.Format != string(FormatSurge) {
		t.Fatalf("format=%s want surge", p.Format)
	}
	if p.Skipped != 0 {
		t.Fatalf("skipped=%d want 0, warnings=%v", p.Skipped, p.Warnings)
	}
	if len(p.Warnings) != 0 {
		t.Fatalf("warnings=%v want empty", p.Warnings)
	}
	// HOST-SUFFIX 别名应转成 DOMAIN-SUFFIX 并产出解密域名
	foundDomain := false
	for _, r := range p.Rules {
		if r.Type == "DOMAIN-SUFFIX" && r.Value == "kuwo.cn" {
			foundDomain = true
		}
	}
	if !foundDomain {
		t.Fatalf("HOST-SUFFIX 别名未生效, rules=%+v", p.Rules)
	}
	// [Script] 的 Surge 写法必须产出脚本与 script-response-body 改写
	foundScript, foundRewrite := false, false
	for _, sc := range p.Scripts {
		if strings.Contains(sc.URL, "kw.js") {
			foundScript = true
		}
	}
	for _, rw := range p.Rewrites {
		if rw.Kind == "script-response-body" && strings.Contains(rw.Value, "kw.js") {
			foundRewrite = true
		}
	}
	if !foundScript || !foundRewrite {
		t.Fatalf("Script 段未解析: scripts=%+v rewrites=%+v", p.Scripts, p.Rewrites)
	}
	// [Mitm] hostname 仍在
	foundHost := false
	for _, h := range p.MitmHosts {
		if strings.Contains(h, "kuwo.cn") {
			foundHost = true
		}
	}
	if !foundHost {
		t.Fatalf("MitmHosts=%v 缺 kuwo.cn", p.MitmHosts)
	}
	a := Adapt(p)
	foundWildcard := false
	for _, d := range a.Scope.Domains {
		if d == "*.kuwo.cn" {
			foundWildcard = true
		}
	}
	if !foundWildcard {
		t.Fatalf("解密域名缺 *.kuwo.cn(dedup 后应为 1 个): %+v", a.Scope)
	}
}
