package rules

// 内置规则集: 全新数据目录首次启动时自动写入 rules.json(已存在不覆盖,
// 用户删掉的规则不会被复活); 已装机可用 POST /api/rules/load-defaults
// 或规则面板的「内置规则」按钮随时载入。
//
// 选型原则: 服务"抓包 + 改包再转发"这条主线, 不改变网络的可见性
// (故意不放 host_block —— 抓包分析时看到什么比屏蔽什么更重要)。
// 全部默认停用；只有被启用需求组选中才生效，面板不提供独立开关。

// DefaultRules 返回内置规则(深拷贝, 调用方改不会影响下一份)。
func DefaultRules() []Rule {
	out := make([]Rule, len(builtinRules))
	copy(out, builtinRules)
	return out
}

var builtinRules = []Rule{
	// ---- 请求头: 让"改包"这门手艺能真正用上 ----
	{
		// 禁用缓存: 抓包不再吃 304, 每次都是真响应(改内容替换时尤其重要,
		// 否则浏览器拿本地缓存根本不发请求)
		ID: "builtin-no-cache",
		// [compat-400] 默认关闭: 这条 Match{} 命中所有请求, 会把
		// Cache-Control/Pragma: no-cache 发给上游并删掉条件请求头, 部分站点
		// (mail.163.com 实锤) 对这种请求头组合直接回 400。需要去 304 时手动启用。
		Enabled: false,
		Type:    TypeHeader,
		Match:   Match{},
		Header: &HeaderMut{
			Phase:  "request",
			Set:    map[string]string{"Cache-Control": "no-cache", "Pragma": "no-cache"},
			Remove: []string{"If-None-Match", "If-Modified-Since"},
		},
	},
	{
		// 关键: hook 层拿到的是上游返回的原始字节, 响应带 gzip/br 时
		// 「内容替换」的明文字符串匹配不上。让上游返回明文, 替换才生效。
		ID: "builtin-accept-encoding",
		// [compat-400] 默认关闭且已冗余: 引擎 response 阶段已透明解码→替换→
		// 按原编码重编码(见 rules/hooks.go), 不再需要靠强制 identity 让上游回明文。
		// 强制 identity 会让上游按未压缩路径响应, 是部分站点 400 的另一诱因。
		Enabled: false,
		Type:    TypeHeader,
		Match:   Match{},
		Header: &HeaderMut{
			Phase: "request",
			Set:   map[string]string{"Accept-Encoding": "identity"},
		},
	},

	// ---- 响应头: 调试网页/接口时的两把钳子 ----
	{
		// 放宽 CORS: 把抓到的接口拉进自己的页面里调试
		ID:      "builtin-cors",
		Enabled: false,
		Type:    TypeHeader,
		Match:   Match{},
		Header: &HeaderMut{
			Phase: "response",
			Set: map[string]string{
				"Access-Control-Allow-Origin":  "*",
				"Access-Control-Allow-Methods": "*",
				"Access-Control-Allow-Headers": "*",
			},
		},
	},
	{
		// 摘掉 CSP / X-Frame-Options: 抓到的响应能嵌进 iframe 自审
		ID:      "builtin-strip-csp",
		Enabled: false,
		Type:    TypeHeader,
		Match:   Match{},
		Header: &HeaderMut{
			Phase:  "response",
			Remove: []string{"Content-Security-Policy", "Content-Security-Policy-Report-Only", "X-Frame-Options"},
		},
	},

	// ---- 高亮: 138 条流量里一眼分出主次 ----
	{
		ID:      "builtin-hl-api",
		Enabled: false,
		Type:    TypeHighlight,
		Match:   Match{Path: "^/api/"},
		Highlight: &Highlight{
			Color: "#3b82f6",
			Label: "API",
		},
	},
	{
		ID:      "builtin-hl-telemetry-clarity",
		Enabled: false,
		Type:    TypeHighlight,
		Match:   Match{Host: "*.clarity.ms"},
		Highlight: &Highlight{
			Color: "#ef4444",
			Label: "遥测",
		},
	},
	{
		ID:      "builtin-hl-telemetry-ga",
		Enabled: false,
		Type:    TypeHighlight,
		Match:   Match{Host: "*.google-analytics.com"},
		Highlight: &Highlight{
			Color: "#ef4444",
			Label: "遥测",
		},
	},
	{
		ID:      "builtin-hl-telemetry-gtm",
		Enabled: false,
		Type:    TypeHighlight,
		Match:   Match{Host: "*.googletagmanager.com"},
		Highlight: &Highlight{
			Color: "#ef4444",
			Label: "遥测",
		},
	},
	{
		ID:      "builtin-hl-telemetry-dc",
		Enabled: false,
		Type:    TypeHighlight,
		Match:   Match{Host: "*.doubleclick.net"},
		Highlight: &Highlight{
			Color: "#ef4444",
			Label: "遥测",
		},
	},
	{
		ID:      "builtin-hl-static",
		Enabled: false,
		Type:    TypeHighlight,
		Match:   Match{Path: `\.(js|mjs|css|png|jpe?g|gif|svg|webp|ico|woff2?|ttf|map)(\?|$)`},
		Highlight: &Highlight{
			Color: "#6b7280",
			Label: "静态",
		},
	},
}

// IsBuiltinID 报告 id 是否为内置规则(面板可据此给个"内置"角标)。
func IsBuiltinID(id string) bool {
	return len(id) > 8 && id[:8] == "builtin-"
}
