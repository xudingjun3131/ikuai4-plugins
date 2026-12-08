package main

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// testCore 造一个 Core: RESTful 指向 httptest, 并挂一个存活的子进程让 Running()==true,
// 从而走「引擎在跑」的分支(跳过 mihomo -t 预校验)。
func testCore(t *testing.T, h http.HandlerFunc) (*Core, *int32) {
	t.Helper()
	dir := t.TempDir()
	var puts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/configs") {
			atomic.AddInt32(&puts, 1)
		}
		if h != nil {
			h(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	u, _ := url.Parse(srv.URL)
	c := NewCore("/bin/true", dir, 0, log.New(io.Discard, "", 0))
	c.CtrlAddr = u.Host
	cmd := exec.Command("/bin/sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatalf("dummy process: %v", err)
	}
	c.cmd = cmd
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		srv.Close()
	})
	return c, &puts
}

// ① 大配置超时放宽: 5.7MB 级配置不能用旧的 8s/25s。
func Test_ConfigTimeout_ScalesWithConfigSize(t *testing.T) {
	c, _ := testCore(t, nil)
	small := filepath.Join(c.DataDir, "small.yaml")
	if err := os.WriteFile(small, []byte("mode: rule\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := c.configTimeout(small); got != 25*time.Second {
		t.Fatalf("小配置超时 = %s, want 25s", got)
	}
	big := filepath.Join(c.DataDir, "big.yaml")
	if err := os.WriteFile(big, make([]byte, 2<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := c.configTimeout(big); got != 90*time.Second {
		t.Fatalf("大配置超时 = %s, want 90s", got)
	}
}

// ② 幂等短路: 内容没变的第二次保存不能再触发 PUT /configs。
func Test_SaveConfig_IdempotentShortCircuit(t *testing.T) {
	c, puts := testCore(t, nil)
	text := "mode: rule\nrules:\n  - MATCH,DIRECT\n"
	if err := c.SaveConfig(text, true); err != nil {
		t.Fatalf("首次保存: %v", err)
	}
	cur, err := os.ReadFile(c.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	before := atomic.LoadInt32(puts)
	if err := c.SaveConfig(string(cur), true); err != nil {
		t.Fatalf("二次保存: %v", err)
	}
	if got := atomic.LoadInt32(puts); got != before {
		t.Fatalf("幂等短路失效: PUT 次数 %d -> %d", before, got)
	}
}

// ③ 热载失败必须回滚磁盘, 不能留下「配置已换但运行侧没吃」的不一致。
func Test_SaveConfig_RollsBackDiskOnReloadFailure(t *testing.T) {
	c, _ := testCore(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("reload rejected"))
	})
	old := "mode: rule\nrules:\n  - MATCH,DIRECT\n"
	if err := os.WriteFile(c.ConfigPath, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := c.SaveConfig("mode: global\nrules:\n  - MATCH,DIRECT\n", true); err == nil {
		t.Fatal("热载 500 时 SaveConfig 应当返回错误")
	}
	got, _ := os.ReadFile(c.ConfigPath)
	if string(got) != old {
		t.Fatalf("磁盘未回滚:\n got=%q\nwant=%q", string(got), old)
	}
}

// ④ Reload 失败不再 Restart: c.cmd 指针不变即证明没走 Stop+Start。
func Test_Reload_DoesNotRestartOnFailure(t *testing.T) {
	c, _ := testCore(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	before := c.cmd
	if err := c.Reload(); err == nil {
		t.Fatal("PUT /configs 500 时 Reload 应当返回错误")
	}
	if c.cmd != before {
		t.Fatal("Reload 失败触发了 Restart(Stop+Start), c.cmd 被替换")
	}
	if !c.Running() {
		t.Fatal("Reload 失败后引擎不应被停掉")
	}
}

// ⑤ 所有配置写路径都必须持有 writeMu(静态断言, 防后续改动漏加)。
func Test_AllConfigWritePathsLocked(t *testing.T) {
	checks := []struct {
		file, fn string
	}{
		{"dashboard.go", "func (a *App) hCustomRulesPut"},
		{"api.go", "func (a *App) hConfigRawPut"},
		{"api.go", "func (a *App) hConfigPut"},
		{"store.go", "func (a *App) UpdateSubscription"},
	}
	for _, c := range checks {
		b, err := os.ReadFile(c.file)
		if err != nil {
			t.Fatal(err)
		}
		i := strings.Index(string(b), c.fn)
		if i < 0 {
			t.Fatalf("%s 未找到 %s", c.file, c.fn)
		}
		// 取函数开头后 400 字节, 必须出现 writeMu.Lock()
		seg := string(b)[i:min(i+400, len(b))]
		if !strings.Contains(seg, "a.writeMu.Lock()") {
			t.Fatalf("%s 的 %s 缺少 writeMu.Lock()", c.file, c.fn)
		}
	}
}

// ⑥ 并发「应用」必须串行: fake mihomo 里记录 in-flight 峰值, 不得超过 1。
func Test_CustomRulesPut_Serialized(t *testing.T) {
	dir := t.TempDir()
	var inflight, peak int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/configs") {
			n := atomic.AddInt32(&inflight, 1)
			for {
				p := atomic.LoadInt32(&peak)
				if n <= p || atomic.CompareAndSwapInt32(&peak, p, n) {
					break
				}
			}
			time.Sleep(120 * time.Millisecond)
			atomic.AddInt32(&inflight, -1)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	c := NewCore("/bin/true", dir, 0, log.New(io.Discard, "", 0))
	c.CtrlAddr = u.Host
	cmd := exec.Command("/bin/sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c.cmd = cmd
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	if err := os.WriteFile(c.ConfigPath, []byte("mode: rule\nrules: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub, _ := json.Marshal([]string{"MATCH,DIRECT"})
	if err := os.WriteFile(filepath.Join(dir, subRulesFile), sub, 0o644); err != nil {
		t.Fatal(err)
	}
	a := &App{DataDir: dir, Core: c, Log: log.New(io.Discard, "", 0)}
	done := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func(i int) {
			body, _ := json.Marshal(map[string]string{"text": "DOMAIN-SUFFIX,example" + string(rune('a'+i)) + ".com,DIRECT"})
			r := httptest.NewRequest("PUT", "/api/rules/custom", strings.NewReader(string(body)))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			a.hCustomRulesPut(w, r)
			done <- w.Code
		}(i)
	}
	<-done
	<-done
	if p := atomic.LoadInt32(&peak); p > 1 {
		t.Fatalf("并发热载未串行: in-flight 峰值 = %d", p)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
