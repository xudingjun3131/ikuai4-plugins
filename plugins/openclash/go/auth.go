package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

// [v1.0.27] 代理端口认证。mihomo 的 authentication 只作用于 http/socks/mixed
// 入口; redir-port/tproxy-port 透明代理走 iptables REDIRECT/TPROXY, 不做代理认证,
// 因此开启认证不会打断透明代理。凭据由插件安全管理, 不允许面板 PATCH 覆盖。
type proxyAuth struct {
	User string `json:"user"`
	Pass string `json:"pass"`
}

var proxyAuthMu sync.Mutex

func proxyAuthPath(c *Core) string { return filepath.Join(c.DataDir, "proxy-auth.json") }

func randAuthToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func newProxyAuth() proxyAuth {
	return proxyAuth{User: "oc_" + randAuthToken(4), Pass: randAuthToken(12)}
}

func writeProxyAuth(c *Core, a proxyAuth) error {
	out, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return os.WriteFile(proxyAuthPath(c), out, 0o600)
}

func EnsureProxyAuth(c *Core) (proxyAuth, error) {
	proxyAuthMu.Lock()
	defer proxyAuthMu.Unlock()
	b, err := os.ReadFile(proxyAuthPath(c))
	if err == nil {
		var a proxyAuth
		if json.Unmarshal(b, &a) == nil && a.User != "" && a.Pass != "" {
			return a, nil
		}
	}
	a := newProxyAuth()
	return a, writeProxyAuth(c, a)
}

func RotateProxyAuth(c *Core) (proxyAuth, error) {
	proxyAuthMu.Lock()
	defer proxyAuthMu.Unlock()
	a := newProxyAuth()
	return a, writeProxyAuth(c, a)
}

func proxyAuthLine(a proxyAuth) string { return a.User + ":" + a.Pass }

// injectionForYAML 把认证写进 config map（仅在缺失时），返回是否有改动。
func injectionForYAML(m map[string]any, a proxyAuth) bool {
	// 凭据可能是 []string（本进程刚写入）或 []any（从 YAML 读回），两者都算已有认证。
	switch cur := m["authentication"].(type) {
	case []any:
		if len(cur) > 0 {
			return false
		}
	case []string:
		if len(cur) > 0 {
			return false
		}
	}
	m["authentication"] = []string{proxyAuthLine(a)}
	m["skip-auth-prefixes"] = []string{"127.0.0.1/8", "::1/128"}
	return true
}

func (a *App) hProxyAuthGet(w http.ResponseWriter, r *http.Request) {
	cred, err := EnsureProxyAuth(a.Core)
	if err != nil {
		fail(w, 500, "读取代理认证失败: "+err.Error())
		return
	}
	writeJSON(w, map[string]any{
		"ok": true, "user": cred.User, "pass": cred.Pass,
		"note": "显式代理(7890/7891)必须带此用户名密码；透明代理(REDIRECT/TPROXY)不受影响；本机 127.0.0.1/8 免认证。",
	})
}

func (a *App) hProxyAuthRotate(w http.ResponseWriter, r *http.Request) {
	cred, err := RotateProxyAuth(a.Core)
	if err != nil {
		fail(w, 500, "重置代理认证失败: "+err.Error())
		return
	}
	// 立即写回 config.yaml 并热重载，使新凭据生效。
	b, err := os.ReadFile(a.Core.ConfigPath)
	if err == nil {
		var m map[string]any
		if yaml.Unmarshal(b, &m) == nil && m != nil {
			m["authentication"] = []string{proxyAuthLine(cred)}
			m["skip-auth-prefixes"] = []string{"127.0.0.1/8", "::1/128"}
			if out, e := yaml.Marshal(m); e == nil {
				_ = writeConfigAtomic(a.Core.ConfigPath, out)
				_ = a.Core.Reload()
			}
		}
	}
	writeJSON(w, map[string]any{"ok": true, "user": cred.User, "pass": cred.Pass, "message": "代理认证已重置并热重载"})
}
