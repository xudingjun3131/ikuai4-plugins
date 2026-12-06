package store

import "testing"

func Test_ClassifyResponseType(t *testing.T) {
	cases := []struct {
		ct   string
		want string
	}{
		{"application/json", RespTypeJSON},
		{"application/json; charset=utf-8", RespTypeJSON},
		{"application/problem+json", RespTypeJSON},
		{"text/json", RespTypeJSON},
		{"application/x-ndjson", RespTypeJSON},
		{"text/html; charset=utf-8", RespTypeHTML},
		{"application/xhtml+xml", RespTypeHTML},
		{"application/xml", RespTypeXML},
		{"text/xml", RespTypeXML},
		{"application/soap+xml", RespTypeXML},
		{"image/svg+xml", RespTypeImage},
		{"image/png", RespTypeImage},
		{"text/plain", RespTypeText},
		{"text/csv; charset=gbk", RespTypeText},
		{"application/javascript", RespTypeScript},
		{"text/css", RespTypeScript},
		{"application/wasm", RespTypeScript},
		{"audio/mpeg", RespTypeMedia},
		{"video/mp4", RespTypeMedia},
		{"font/woff2", RespTypeMedia},
		{"application/octet-stream", RespTypeOther},
		{"application/pdf", RespTypeOther},
		{"", RespTypeNone},
		{"   ", RespTypeNone},
	}
	for _, c := range cases {
		if got := ClassifyResponseType(c.ct); got != c.want {
			t.Errorf("ClassifyResponseType(%q) = %q, want %q", c.ct, got, c.want)
		}
	}
}

func Test_ResponseTypeOf_HeadersCaseInsensitive(t *testing.T) {
	h := map[string][]string{"content-type": {"Application/JSON; charset=UTF-8"}}
	if got := ResponseTypeOf(h); got != RespTypeJSON {
		t.Fatalf("小写 key 未识别: %q", got)
	}
	if got := ResponseTypeOf(nil); got != RespTypeNone {
		t.Fatalf("无响应头应为 none: %q", got)
	}
}

func Test_MatchFilter_RespType(t *testing.T) {
	mk := func(ct string) *Flow {
		return &Flow{
			Request:  Message{Method: "GET", URL: "http://x/a"},
			Response: Message{Status: 200, Headers: map[string][]string{"Content-Type": {ct}}},
		}
	}
	flows := []*Flow{mk("application/json"), mk("text/html"), mk("application/octet-stream"), mk("")}
	for _, c := range []struct {
		want string
		n    int
	}{
		{"", 4}, {RespTypeJSON, 1}, {RespTypeHTML, 1},
		{RespTypeOther, 1}, {RespTypeNone, 1}, {RespTypeXML, 0},
	} {
		got := 0
		for _, f := range flows {
			if matchFilter(f, Filter{RespType: c.want}) {
				got++
			}
		}
		if got != c.n {
			t.Errorf("resp_type=%q 命中 %d 条, want %d", c.want, got, c.n)
		}
	}
	// 与其它单字段仍是 AND
	f := mk("application/json")
	f.Request.Method = "POST"
	if matchFilter(f, Filter{Method: "GET", RespType: RespTypeJSON}) {
		t.Fatal("method 与 resp_type 应为 AND")
	}
}

func Test_IsValidResponseType(t *testing.T) {
	for _, v := range ResponseTypeValues {
		if !IsValidResponseType(v) {
			t.Errorf("合法值 %q 被拒", v)
		}
	}
	for _, v := range []string{"JSON", "bogus", "application/json"} {
		if IsValidResponseType(v) {
			t.Errorf("非法值 %q 被接受", v)
		}
	}
}
