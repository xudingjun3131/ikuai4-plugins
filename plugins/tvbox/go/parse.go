package main

import (
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// Candidate 是从来源页面解析出的一个候选地址。
type Candidate struct {
	Name     string
	URL      string
	Origin   string // user.php | iptv.clbug.com
	Group    string
	ParentID string // 多仓子源指向父源 ID
	Order    int
}

type probeResult struct {
	Kind        string // vod | live | ""
	Status      string // ok | fail
	Error       string
	Sites       int
	Lives       int
	Channels    int
	RepoCount   int
	Children    []repoChild
	LatencyMs   int64
	ContentType string
}

type repoChild struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

var (
	reUserRow  = regexp.MustCompile(`(?s)<tr[^>]*data-url="([^"]*)"[^>]*>(.*?)</tr>`)
	reTdName   = regexp.MustCompile(`(?s)class="td-name">(.*?)</td>`)
	reIPTVTok  = regexp.MustCompile(`(?s)<h2 class="section-title">(.*?)</h2>|<div class="card">`)
	reH3       = regexp.MustCompile(`(?s)<h3>(.*?)</h3>`)
	reIPTVLink = regexp.MustCompile(`href="download\.php\?type=([^&"]+)&category=([^&"]+)&format=m3u"`)
	reTags     = regexp.MustCompile(`<[^>]+>`)
	reSpaces   = regexp.MustCompile(`\s+`)
)

func stripTags(s string) string {
	s = reTags.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	return strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
}

// parseUserPage 解析 https://tvbox.clbug.com/user.php 的地址表。
func parseUserPage(page string) []Candidate {
	var out []Candidate
	seen := map[string]bool{}
	for _, m := range reUserRow.FindAllStringSubmatch(page, -1) {
		rawURL := strings.TrimSpace(html.UnescapeString(m[1]))
		if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
			continue // 公告行（#）
		}
		if strings.ContainsAny(rawURL, " \t\r\n") {
			continue
		}
		name := ""
		if nm := reTdName.FindStringSubmatch(m[2]); nm != nil {
			name = stripTags(nm[1])
		}
		if name == "" {
			name = rawURL
		}
		if seen[rawURL] {
			continue
		}
		seen[rawURL] = true
		out = append(out, Candidate{
			Name:   name,
			URL:    rawURL,
			Origin: "user.php",
			Group:  "tvbox.clbug.com 页面",
		})
	}
	return out
}

func iptvSectionLabel(section, typ string) string {
	switch {
	case strings.Contains(section, "IPv4"):
		return "IPv4 直播"
	case strings.Contains(section, "IPv6"):
		return "IPv6 直播"
	case strings.Contains(strings.ToUpper(section), "FM"), typ == "radio":
		return "FM 广播"
	case strings.Contains(section, "语言"):
		return "国际频道·语言"
	case strings.Contains(section, "分类"):
		return "国际频道·分类"
	}
	if section != "" {
		return section
	}
	return typ
}

// parseIPTVPage 解析 https://iptv.clbug.com/ 的分类 M3U 下载链接。
func parseIPTVPage(page string) []Candidate {
	var out []Candidate
	seen := map[string]bool{}
	section := ""
	locs := reIPTVTok.FindAllStringSubmatchIndex(page, -1)
	for i, loc := range locs {
		tok := page[loc[0]:loc[1]]
		if strings.HasPrefix(tok, "<h2") { // h2 标题
			inner := page[loc[2]:loc[3]]
			section = stripTags(inner)
			continue
		}
		// <div class="card"> 块：到下一个 token 起点为止
		blockEnd := len(page)
		if i+1 < len(locs) {
			blockEnd = locs[i+1][0]
		}
		if loc[1] >= blockEnd {
			continue
		}
		block := page[loc[1]:blockEnd]
		h3 := reH3.FindStringSubmatch(block)
		dl := reIPTVLink.FindStringSubmatch(block)
		if h3 == nil || dl == nil {
			continue
		}
		cat := stripTags(h3[1])
		typRaw, catRaw := dl[1], dl[2]
		url := "https://iptv.clbug.com/download.php?type=" + typRaw + "&category=" + catRaw + "&format=m3u"
		if seen[url] {
			continue
		}
		seen[url] = true
		typ := urlDecodeLoose(typRaw)
		label := iptvSectionLabel(section, typ)
		out = append(out, Candidate{
			Name:   cat + " · " + label,
			URL:    url,
			Origin: "iptv.clbug.com",
			Group:  label,
		})
	}
	return out
}

func urlDecodeLoose(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	dec, err := url.QueryUnescape(s)
	if err != nil {
		return s
	}
	return dec
}

// cleanJSONText 清理 TVBox 配置里的注释/前导文本，产出可被标准 JSON 解析的文本。
// TVBox 客户端用宽容解析器，真实配置里常见 // 注释、整行注释、BOM。
func cleanJSONText(in []byte) string {
	s := string(in)
	s = strings.TrimPrefix(s, "\ufeff")
	var b strings.Builder
	b.Grow(len(s))
	inStr := false
	esc := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			b.WriteByte(c)
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			b.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '/' {
			for i < len(s) && s[i] != '\n' {
				i++
			}
			if i < len(s) {
				b.WriteByte('\n')
			}
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '*' {
			i += 2
			for i+1 < len(s) && !(s[i] == '*' && s[i+1] == '/') {
				i++
			}
			i++
			continue
		}
		b.WriteByte(c)
	}
	clean := b.String()
	start := strings.Index(clean, "{")
	end := strings.LastIndex(clean, "}")
	if start < 0 || end <= start {
		return ""
	}
	return clean[start : end+1]
}

type configEnvelope struct {
	Sites json.RawMessage `json:"sites"`
	Urls  json.RawMessage `json:"urls"`
	Lives json.RawMessage `json:"lives"`
}

func rawArrayLen(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err == nil {
		return len(arr)
	}
	return 0
}

func parseRepoChildren(raw json.RawMessage, max int) []repoChild {
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil {
		return nil
	}
	var out []repoChild
	for _, it := range arr {
		var obj struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		}
		if err := json.Unmarshal(it, &obj); err != nil {
			continue
		}
		// 少数多仓把 url 写成非字符串数组或对象，忽略
		obj.URL = strings.TrimSpace(obj.URL)
		if !strings.HasPrefix(obj.URL, "http://") && !strings.HasPrefix(obj.URL, "https://") {
			continue
		}
		if obj.Name == "" {
			obj.Name = obj.URL
		}
		out = append(out, repoChild{Name: obj.Name, URL: obj.URL})
		if len(out) >= max {
			break
		}
	}
	return out
}

const maxChildrenPerRepo = 60

var (
	reExtInf   = regexp.MustCompile(`(?m)^#EXTINF`)
	reGenre    = regexp.MustCompile(`#genre#`)
	reM3U8Body = regexp.MustCompile(`(?m)^#EXT-X-`)
)

// classifyContent 判定抓取内容属于：点播配置 / 直播列表 / 无效。
func classifyContent(body []byte, truncated bool, finalURL, contentType string) probeResult {
	var r probeResult
	s := strings.TrimSpace(strings.TrimPrefix(string(body), "\ufeff"))
	if s == "" {
		r.Status = "fail"
		r.Error = "响应为空"
		return r
	}
	if strings.HasPrefix(s, "#EXTM3U") || (strings.Contains(s, "#EXTINF") && !strings.HasPrefix(s, "{") && !strings.HasPrefix(s, "<")) {
		n := strings.Count(s, "#EXTINF")
		r.Channels = n
		if n > 0 {
			r.Kind = "live"
			r.Status = "ok"
			return r
		}
		r.Status = "fail"
		if reM3U8Body.MatchString(s) {
			r.Error = "单路 m3u8 流地址，不是直播源列表"
		} else {
			r.Error = "播放列表无频道"
			if strings.Contains(s, "#EXTINF") {
				r.Kind = "live"
			}
		}
		return r
	}
	if strings.HasPrefix(s, "{") || strings.HasPrefix(s, "//") {
		cleaned := cleanJSONText(body)
		if cleaned == "" {
			r.Status = "fail"
			r.Error = "非合法 JSON 且非直播列表"
			return r
		}
		var env configEnvelope
		if err := json.Unmarshal([]byte(cleaned), &env); err != nil {
			r.Status = "fail"
			r.Error = "JSON 解析失败: " + shortErr(err.Error())
			return r
		}
		sites := rawArrayLen(env.Sites)
		urls := rawArrayLen(env.Urls)
		lives := rawArrayLen(env.Lives)
		if sites > 0 {
			r.Kind = "vod"
			r.Status = "ok"
			r.Sites = sites
			r.Lives = lives
			return r
		}
		if urls > 0 {
			r.Kind = "vod"
			r.Status = "ok"
			r.RepoCount = urls
			r.Children = parseRepoChildren(env.Urls, maxChildrenPerRepo)
			if len(r.Children) == 0 {
				r.Status = "fail"
				r.Error = "多仓配置无可解析子源"
			}
			return r
		}
		r.Status = "fail"
		r.Error = "JSON 非 TVBox 配置（无 sites/urls）"
		return r
	}
	if reGenre.MatchString(s) {
		r.Kind = "live"
		r.Channels = countLiveTxtLines(s)
		if r.Channels > 0 {
			r.Status = "ok"
		} else {
			r.Status = "fail"
			r.Error = "直播 txt 无频道"
		}
		return r
	}
	// 单条 m3u8 或 HTML/图片（防盗链伪装）等
	r.Status = "fail"
	if reM3U8Body.MatchString(s) {
		r.Error = "单路 m3u8 流地址，不是直播源列表"
	} else if isBinaryLike(s) {
		hint := "疑似图片/二进制"
		low := strings.ToLower(contentType)
		switch {
		case strings.Contains(low, "image/"):
			hint = "返回图片(" + strings.TrimPrefix(low, "image/") + ")，疑似防盗链伪装"
		case strings.Contains(low, "html"):
			hint = "返回 HTML 页面，非配置文件"
		}
		r.Error = "非 TVBox 配置或直播列表（" + hint + "）"
	} else {
		r.Error = fmt.Sprintf("非 TVBox 配置或直播列表（%.40s）", sanitizeOneLine(s, 40))
	}
	_ = truncated
	_ = finalURL
	return r
}

// isBinaryLike 判断文本是否夹杂大量不可打印/非法 UTF-8 字节（图片、压缩包等）。
func isBinaryLike(s string) bool {
	runes := []rune(s)
	if len(runes) > 400 {
		runes = runes[:400]
	}
	if len(runes) == 0 {
		return false
	}
	bad := 0
	for _, r := range runes {
		if r == unicode.ReplacementChar {
			bad += 3
			continue
		}
		if r == '\n' || r == '\t' || r == '\r' || unicode.IsSpace(r) || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) || r == '<' || r == '>' || r == '=' || r == '/' {
			continue
		}
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			bad += 3
			continue
		}
		bad++
	}
	return bad*4 > len(runes)
}

func countLiveTxtLines(s string) int {
	n := 0
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.Contains(line, "#genre#") {
			continue
		}
		if strings.Contains(line, "://") || strings.Contains(line, ",") {
			n++
		}
	}
	return n
}

func sanitizeOneLine(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = reSpaces.ReplaceAllString(s, " ")
	rs := []rune(s)
	if len(rs) > max {
		return string(rs[:max])
	}
	return s
}

func shortErr(s string) string {
	if len(s) > 120 {
		return s[:120]
	}
	return s
}
