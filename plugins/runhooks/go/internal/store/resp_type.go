package store

import "strings"

// 响应内容类型分类。会话瀑布的「响应类型」下拉与后端 /api/flows?resp_type=
// 共用同一套分类，前端 web/src/lib/resp-type.ts 有一份等价实现（SSE 增量流
// 在浏览器侧过滤），两边改分类时必须同步。
//
// 分类取响应 Content-Type 的主类型，忽略 charset 等参数；大小写不敏感。
// 未取到响应或无 Content-Type 归为 none。
const (
	RespTypeJSON   = "json"
	RespTypeHTML   = "html"
	RespTypeXML    = "xml"
	RespTypeText   = "text"
	RespTypeScript = "script"
	RespTypeImage  = "image"
	RespTypeMedia  = "media"
	RespTypeOther  = "other"
	RespTypeNone   = "none"
)

// ResponseTypeValues 是 /api/flows 接受的合法 resp_type 取值。
var ResponseTypeValues = []string{
	RespTypeJSON, RespTypeHTML, RespTypeXML, RespTypeText,
	RespTypeScript, RespTypeImage, RespTypeMedia, RespTypeOther, RespTypeNone,
}

// IsValidResponseType 报告 s 是否为合法分类值。
func IsValidResponseType(s string) bool {
	for _, v := range ResponseTypeValues {
		if s == v {
			return true
		}
	}
	return false
}

// ClassifyResponseType 把 Content-Type 归到上面九个分类之一。
func ClassifyResponseType(ct string) string {
	ct = strings.ToLower(strings.TrimSpace(ct))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	if ct == "" {
		return RespTypeNone
	}
	switch {
	// image/svg+xml 既是 image/ 也含 xml；按媒体大类优先归图片。
	case strings.HasPrefix(ct, "image/"):
		return RespTypeImage
	case strings.Contains(ct, "json"):
		return RespTypeJSON
	case strings.Contains(ct, "html"):
		return RespTypeHTML
	case strings.Contains(ct, "xml"):
		return RespTypeXML
	case strings.Contains(ct, "javascript"), strings.Contains(ct, "ecmascript"),
		strings.Contains(ct, "css"), strings.Contains(ct, "wasm"),
		strings.Contains(ct, "typescript"):
		return RespTypeScript
	case strings.HasPrefix(ct, "text/"),
		strings.HasPrefix(ct, "application/csv"):
		return RespTypeText
	case strings.HasPrefix(ct, "audio/"), strings.HasPrefix(ct, "video/"),
		strings.HasPrefix(ct, "font/"), strings.Contains(ct, "font-"),
		strings.HasPrefix(ct, "application/vnd.ms-fontobject"):
		return RespTypeMedia
	default:
		return RespTypeOther
	}
}

// ResponseContentType 从响应头里大小写不敏感地取 Content-Type 第一个值。
func ResponseContentType(headers map[string][]string) string {
	for k, vv := range headers {
		if strings.EqualFold(k, "Content-Type") && len(vv) > 0 {
			return vv[0]
		}
	}
	return ""
}

// ResponseTypeOf 返回一条流按响应 Content-Type 归类后的结果。
func ResponseTypeOf(headers map[string][]string) string {
	return ClassifyResponseType(ResponseContentType(headers))
}
