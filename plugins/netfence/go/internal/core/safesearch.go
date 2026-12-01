package core

// SafeSearchTarget 实现「强制安全搜索」的 DNS CNAME 重写目标。
// 调研依据: AdguardTeam/AdGuardHome ★38998 的 "Enforce safe search"、
// hagezi/dns-blocklists README 的 "Safesearch not supported" 分类
// (第 16 项, 专门封禁跳过安全搜索的搜索引擎域名)。
//
// 做法: 命中域名时不转发给上游, 直接返回 CNAME 指向该搜索引擎的强制安全
// 域名(Google/Bing/YouTube/DuckDuckGo 官方提供的 restricted/strict 端点)。
// 只改 DNS 应答, 不需要透明代理、不需要解密 TLS, 与插件的静态用户态约束一致。
// 默认关闭(controls.json), 开启前不影响任何解析。
func SafeSearchTarget(domain string) (string, bool) {
	d := normalizeDomain(domain)
	t, ok := safeSearchTargets[d]
	return t, ok
}

func SafeSearchTargets() map[string]string {
	out := make(map[string]string, len(safeSearchTargets))
	for k, v := range safeSearchTargets {
		out[k] = v
	}
	return out
}

var safeSearchTargets = map[string]string{
	"google.com":               "forcesafesearch.google.com",
	"www.google.com":           "forcesafesearch.google.com",
	"youtube.com":              "restrict.youtube.com",
	"www.youtube.com":          "restrict.youtube.com",
	"m.youtube.com":            "restrict.youtube.com",
	"youtube-nocookie.com":     "restrict.youtube.com",
	"www.youtube-nocookie.com": "restrict.youtube.com",
	"bing.com":                 "strict.bing.com",
	"www.bing.com":             "strict.bing.com",
	"duckduckgo.com":           "safe.duckduckgo.com",
	"www.duckduckgo.com":       "safe.duckduckgo.com",
}
