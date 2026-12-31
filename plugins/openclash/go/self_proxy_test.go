package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// [v1.0.32] B 方案: defaultConfig 必须带 routing-mark, 且与 self_proxy.sh 的
// MARK 常量一致(否则 emark 排除规则匹配不到 mihomo 自身流量 -> 回环)。
func TestSelfProxy_DefaultConfigRoutingMark(t *testing.T) {
	cfg := defaultConfig(9090, "sec-value", "ocuser:ocpass")
	if !strings.Contains(cfg, "routing-mark: 2333") {
		t.Fatalf("defaultConfig 缺 routing-mark: 2333:\n%s", cfg)
	}
	// %d 参数顺序: routing-mark 在前, external-controller 端口在后, 不能串位
	if !strings.Contains(cfg, "external-controller: 127.0.0.1:9090") {
		t.Errorf("external-controller 端口串位: %s", cfg)
	}
	if !strings.Contains(cfg, "secret: sec-value") || !strings.Contains(cfg, `ocuser:ocpass`) {
		t.Errorf("secret/auth 串位: %s", cfg)
	}
}

func TestSelfProxy_InjectRoutingMarkYAML(t *testing.T) {
	m := map[string]any{}
	if !injectRoutingMarkYAML(m) {
		t.Fatal("首次注入应返回 true")
	}
	if m["routing-mark"] != selfRoutingMark {
		t.Fatalf("值不对: %v", m["routing-mark"])
	}
	if injectRoutingMarkYAML(m) {
		t.Error("已有值时不应重复注入")
	}
	// 用户自定义值一律保留
	m2 := map[string]any{"routing-mark": 6666}
	if injectRoutingMarkYAML(m2) {
		t.Error("用户自定义 routing-mark 被覆盖")
	}
	if m2["routing-mark"] != 6666 {
		t.Fatalf("用户值被改: %v", m2["routing-mark"])
	}
}

func TestSelfProxy_SelfCommitted(t *testing.T) {
	dir := t.TempDir()
	a := &App{DataDir: dir}
	if selfCommitted(a) {
		t.Error("无 state 文件时不应认为已提交")
	}
	if err := os.WriteFile(selfStatePath(a), []byte("backend=emark redir=7892 pending=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if selfCommitted(a) {
		t.Error("pending=1 不应认为已提交(自检未通过)")
	}
	if err := os.WriteFile(selfStatePath(a), []byte("backend=emark redir=7892\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !selfCommitted(a) {
		t.Error("自检通过后应认为已提交")
	}
}

// 自检走 Proxy=nil 的真实 HTTP, 用本地 httptest 验证「通/不通」两条分支。
func TestSelfProxy_ConnectivityCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(204)
	}))
	defer srv.Close()
	t.Setenv("OC_SELF_CHECK_URL", srv.URL)
	if err := selfConnectivityCheck(); err != nil {
		t.Fatalf("可达地址应通过: %v", err)
	}
	// 关掉服务后应失败(回环/断网时也必然不通 -> Go 侧会 self-remove)
	srv.Close()
	t.Setenv("OC_SELF_CHECK_URL", "http://127.0.0.1:1")
	if err := selfConnectivityCheck(); err == nil {
		t.Error("不可达地址应失败, 否则自动撤除护栏失效")
	}
}

func TestSelfProxy_ConnectivityRejectsHTTPErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/204":
			w.WriteHeader(204)
		case "/403":
			w.WriteHeader(403)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	if err := selfConnectivityCheckURL(srv.URL + "/204"); err != nil {
		t.Fatalf("204 应通过: %v", err)
	}
	for _, path := range []string{"/403", "/404"} {
		if err := selfConnectivityCheckURL(srv.URL + path); err == nil {
			t.Errorf("%s 不应被当成代理自检成功", path)
		}
	}
}

// state 路径与 shell 侧 $OC_DATA_DIR/transparent.self.state 一致, 不能漂移。
func TestSelfProxy_StatePathAlignment(t *testing.T) {
	dir := t.TempDir()
	a := &App{DataDir: dir}
	want := filepath.Join(dir, "transparent.self.state")
	if selfStatePath(a) != want {
		t.Fatalf("state 路径与 shell 不一致: %s != %s", selfStatePath(a), want)
	}
}

// [v1.0.34.2] 默认关闭；只有用户明确授权才可自动恢复，防止升级隐式改变 DDNS 出口。
func TestSelfProxy_EnablePreference(t *testing.T) {
	dir := t.TempDir()
	a := &App{DataDir: dir}
	if selfProxyEnabled(a) {
		t.Fatal("无 enabled 授权文件时必须默认关闭，禁止升级自动接管")
	}
	if err := os.WriteFile(selfStatePath(a), []byte("mode=fakeip-selective\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := setSelfProxyEnabled(a, true); err != nil {
		t.Fatal(err)
	}
	if !selfProxyEnabled(a) {
		t.Fatal("用户明确授权后才可自动恢复")
	}
	if _, err := os.Stat(selfDisabledPath(a)); !os.IsNotExist(err) {
		t.Fatalf("授权后必须删除 disabled 文件: %v", err)
	}
	if err := setSelfProxyEnabled(a, false); err != nil {
		t.Fatal(err)
	}
	if selfProxyEnabled(a) {
		t.Fatal("用户关闭后应持久化为 disabled")
	}
	if _, err := os.Stat(selfEnabledPath(a)); !os.IsNotExist(err) {
		t.Fatalf("关闭必须删除 enabled 授权文件: %v", err)
	}
	if _, err := os.Stat(selfStatePath(a)); err != nil {
		t.Fatalf("切换启用偏好不应擅自删运行态 state: %v", err)
	}
}
