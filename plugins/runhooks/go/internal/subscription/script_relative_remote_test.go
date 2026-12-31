package subscription

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// 主配置在 A，二级配置在 B；B 的相对脚本必须按 B 解析，且目录不能丢。
func TestRemoteRefRelativeScriptUsesDeclaringOrigin(t *testing.T) {
	bPaths := make(chan string, 4)
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bPaths <- r.URL.Path
		switch r.URL.Path {
		case "/nested/remote.conf":
			_, _ = w.Write([]byte("[Script]\nhttp-response ^https?://api\\.example\\.com/vip script-path=../scripts/x.js, requires-body=true\n"))
		case "/scripts/x.js":
			_, _ = w.Write([]byte("const FROM_B = true;\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer b.Close()
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/main.conf" {
			_, _ = w.Write([]byte("[filter_remote]\n" + b.URL + "/nested/remote.conf, enabled=true\n"))
			return
		}
		http.NotFound(w, r)
	}))
	defer a.Close()

	mainURL := a.URL + "/main.conf"
	p := Parse("[filter_remote]\n"+b.URL+"/nested/remote.conf, enabled=true\n", FormatQuanX)
	resolveScriptURLs(p, mainURL)
	m := newP2Manager(t, a.Client())
	m.expandRemoteRefs(p, mainURL)
	m.fetchScripts(p, mainURL)
	if len(p.Scripts) != 1 {
		t.Fatalf("scripts=%d want 1; warnings=%v", len(p.Scripts), p.Warnings)
	}
	sc := p.Scripts[0]
	wantURL := b.URL + "/scripts/x.js"
	if sc.URL != wantURL {
		t.Errorf("script URL=%q want %q (Ref=%q)", sc.URL, wantURL, sc.Ref)
	}
	if sc.FetchErr != "" || sc.Source != "const FROM_B = true;\n" {
		t.Errorf("FetchErr=%q Source=%q", sc.FetchErr, sc.Source)
	}
	seen := map[string]bool{}
	for len(bPaths) > 0 {
		seen[<-bPaths] = true
	}
	if !seen["/nested/remote.conf"] || !seen["/scripts/x.js"] {
		t.Errorf("B paths=%v", seen)
	}
}
