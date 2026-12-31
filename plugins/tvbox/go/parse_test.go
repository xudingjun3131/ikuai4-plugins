package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func readFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("读取夹具失败: %v", err)
	}
	return string(b)
}

func TestParseUserPage(t *testing.T) {
	cands := parseUserPage(readFixture(t, "user.php.html"))
	if len(cands) < 95 {
		t.Fatalf("期望解析出大量地址，实际 %d", len(cands))
	}
	var foundYYC bool
	seen := map[string]bool{}
	for _, c := range cands {
		if seen[c.URL] {
			t.Fatalf("出现重复 URL: %s", c.URL)
		}
		seen[c.URL] = true
		if strings.HasPrefix(c.URL, "#") || !strings.HasPrefix(c.URL, "http") {
			t.Fatalf("混入非 URL 条目: %q", c.URL)
		}
		if c.URL == "http://影视仓.com/" && c.Name == "影视仓" {
			foundYYC = true
		}
	}
	if !foundYYC {
		t.Fatalf("未解析到「影视仓」条目")
	}
}

func TestParseIPTVPage(t *testing.T) {
	cands := parseIPTVPage(readFixture(t, "iptv.html"))
	if len(cands) != 97 {
		t.Fatalf("iptv.clbug.com 应解析出 97 个分类链接，实际 %d", len(cands))
	}
	var haveCCTV bool
	groups := map[string]bool{}
	for _, c := range cands {
		if c.Name == "央视频道 · IPv4 直播" {
			haveCCTV = true
		}
		if !strings.HasPrefix(c.URL, "https://iptv.clbug.com/download.php?type=") || !strings.HasSuffix(c.URL, "&format=m3u") {
			t.Fatalf("下载链接形态异常: %s", c.URL)
		}
		groups[c.Group] = true
	}
	if !haveCCTV {
		t.Fatalf("未解析到「央视频道 · IPv4 直播」")
	}
	if !groups["IPv4 直播"] || !groups["FM 广播"] || !groups["国际频道·分类"] {
		t.Fatalf("分组缺失: %v", groups)
	}
}

func TestCleanJSONText(t *testing.T) {
	raw := "\ufeff// 仅供测试 https://a.b/c\n{\n \"spider\":\"https://x.y/j.jar\", // 行尾注释\n \"logo\":\"http://1.2.3.4/a/b.png\",\n /* 块注释 */\n \"sites\":[{\"key\":\"1\"}],\n \"lives\":[{\"url\":\"https://l.m/3.m3u\"}] // 尾注释\n}\n"
	clean := cleanJSONText([]byte(raw))
	var m map[string]any
	if err := json.Unmarshal([]byte(clean), &m); err != nil {
		t.Fatalf("清理后仍无法解析: %v; cleaned=%s", err, clean)
	}
	if m["spider"] != "https://x.y/j.jar" {
		t.Fatalf("字符串内的 // 被误删: %v", m["spider"])
	}
	if m["logo"] != "http://1.2.3.4/a/b.png" {
		t.Fatalf("url 中的 // 被误处理: %v", m["logo"])
	}
}

func TestClassifyContent(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		wantKind string
		wantStat string
		ctype    string
		check    func(t *testing.T, r probeResult)
	}{
		{
			name:     "带注释的点播配置",
			body:     "// 注释\n{\"sites\":[{\"key\":\"a\"},{\"key\":\"b\"}],\"lives\":[{\"url\":\"x\"}]}",
			wantKind: "vod", wantStat: "ok",
			check: func(t *testing.T, r probeResult) {
				if r.Sites != 2 || r.Lives != 1 {
					t.Fatalf("sites/lives=%d/%d", r.Sites, r.Lives)
				}
			},
		},
		{
			name:     "多仓配置",
			body:     `{"urls":[{"name":"子源A","url":"https://a.c/1.json"},{"name":"子源B","url":"https://b.c/2.json"}]}`,
			wantKind: "vod", wantStat: "ok",
			check: func(t *testing.T, r probeResult) {
				if r.RepoCount != 2 || len(r.Children) != 2 || r.Children[0].Name != "子源A" {
					t.Fatalf("多仓展开异常: %+v", r)
				}
			},
		},
		{
			name: "m3u 直播", body: "#EXTM3U\n#EXTINF:-1,CCTV1\nhttp://a/1.m3u8\n#EXTINF:-1,CCTV2\nhttp://a/2.m3u8\n",
			wantKind: "live", wantStat: "ok",
			check: func(t *testing.T, r probeResult) {
				if r.Channels != 2 {
					t.Fatalf("频道数=%d", r.Channels)
				}
			},
		},
		{
			name: "txt 直播", body: "央视频道,#genre#\nCCTV1,http://a/1.m3u8\nCCTV2,http://a/2.m3u8\n",
			wantKind: "live", wantStat: "ok",
			check: func(t *testing.T, r probeResult) {
				if r.Channels != 2 {
					t.Fatalf("频道数=%d", r.Channels)
				}
			},
		},
		{
			name: "单路 m3u8", body: "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-STREAM-INF:RES=1920x1080\nhttp://a/live.m3u8\n",
			wantKind: "", wantStat: "fail", check: nil,
		},
		{
			name: "HTML 页面", body: "<!DOCTYPE html><html><body>hello</body></html>",
			wantKind: "", wantStat: "fail", check: nil,
		},
		{
			name: "非配置 JSON", body: `{"list":[{"vod_id":1}]}`,
			wantKind: "", wantStat: "fail", check: nil,
		},
		{
			name: "图片伪装", body: "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x01\x00\x00\x00\x01\x00\x08\x06\x00\x00\x00\xff\xfe\xfa\xfb",
			wantKind: "", wantStat: "fail", ctype: "image/png",
			check: func(t *testing.T, r probeResult) {
				if !strings.Contains(r.Error, "图片") || strings.ContainsRune(r.Error, unicodeReplacement()) {
					t.Fatalf("图片伪装的失败原因不够友好: %q", r.Error)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := classifyContent([]byte(tc.body), false, "", tc.ctype)
			if r.Kind != tc.wantKind || r.Status != tc.wantStat {
				t.Fatalf("got kind=%q status=%q err=%q, want %q/%q", r.Kind, r.Status, r.Error, tc.wantKind, tc.wantStat)
			}
			if tc.check != nil {
				tc.check(t, r)
			}
		})
	}
}

func TestResolveRef(t *testing.T) {
	base := "https://qist.wyfc.qzz.io/fty.json"
	cases := map[string]string{
		"./jar/fan.txt;md5;abc":        "https://qist.wyfc.qzz.io/jar/fan.txt;md5;abc",
		"./spider.jar;md5;551f":        "https://qist.wyfc.qzz.io/spider.jar;md5;551f",
		"https://cdn.x/a.jar;md5;z":    "https://cdn.x/a.jar;md5;z",
		"http://cdn.x/a.jar":           "http://cdn.x/a.jar",
		"csp_DouDouGuard":              "csp_DouDouGuard",
		"/abs/jar.jar;md5;q":           "https://qist.wyfc.qzz.io/abs/jar.jar;md5;q",
		"../up/x.jar":                  "https://qist.wyfc.qzz.io/up/x.jar",
	}
	for in, want := range cases {
		if got := resolveRef(in, base); got != want {
			t.Errorf("resolveRef(%q)=%q want %q", in, got, want)
		}
	}
}

func TestBuildTVBoxConfig(t *testing.T) {
	raw := []byte(`{
	  // 注释
	  "spider": "./jar/spider.jar;md5;deadbeef",
	  "wallpaper": "./wall.jpg",
	  "sites": [{"key":"s1","name":"站点1","type":1,"api":"https://api.example.com/vod/"}],
	  "lives": [{"name":"源自带直播","type":0,"url":"./live.txt"}]
	}`)
	cfgURL := "https://example.com/tv/conf.json"

	out, err := buildTVBoxConfig(raw, cfgURL, "聚合直播 · 测试", "http://192.168.9.1:19093/tvbox/live.m3u")
	if err != nil {
		t.Fatalf("build 失败: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("产物不是合法 JSON: %v", err)
	}
	if m["spider"] != "https://example.com/tv/jar/spider.jar;md5;deadbeef" {
		t.Fatalf("spider 未绝对化: %v", m["spider"])
	}
	if m["wallpaper"] != "https://example.com/tv/wall.jpg" {
		t.Fatalf("wallpaper 未绝对化: %v", m["wallpaper"])
	}
	lives := m["lives"].([]any)
	if len(lives) != 1 {
		t.Fatalf("lives 应被替换为单条，实际 %d", len(lives))
	}
	live := lives[0].(map[string]any)
	if live["url"] != "http://192.168.9.1:19093/tvbox/live.m3u" || live["name"] != "聚合直播 · 测试" {
		t.Fatalf("lives 内容异常: %v", live)
	}
	if len(m["sites"].([]any)) != 1 {
		t.Fatalf("sites 丢失")
	}

	// 不传 liveURL 时保留原 lives 并绝对化
	out2, err := buildTVBoxConfig(raw, cfgURL, "", "")
	if err != nil {
		t.Fatalf("build2 失败: %v", err)
	}
	var m2 map[string]any
	_ = json.Unmarshal(out2, &m2)
	orig := m2["lives"].([]any)[0].(map[string]any)
	if orig["url"] != "https://example.com/tv/live.txt" {
		t.Fatalf("原 lives.url 未绝对化: %v", orig["url"])
	}
}

func unicodeReplacement() rune { return 0xFFFD }

func TestIDNAHost(t *testing.T) {
	cases := map[string]string{
		"影视仓.com":        "xn--5mqx81b535a.com",
		"www.影视仓.com":    "www.xn--5mqx81b535a.com",
		"宝盒接口.top:8080": "xn--6orr3pi6g9uu.top:8080",
		"example.com":     "example.com",
	}
	for in, want := range cases {
		if got := idnaHost(in); got != want {
			t.Errorf("idnaHost(%q)=%q want %q", in, got, want)
		}
	}
}
