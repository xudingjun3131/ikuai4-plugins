package gitsync

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	gitssh "github.com/go-git/go-git/v5/plumbing/transport/ssh"
	"golang.org/x/crypto/ssh"

	"github.com/GitterBois/runhooks/internal/groups"
	"github.com/GitterBois/runhooks/internal/rules"
	"github.com/GitterBois/runhooks/internal/script"
)

// ---- 测试用本地 git 仓库 ----

type testRepo struct {
	t   *testing.T
	dir string
	wt  *git.Worktree
}

func newTestRepo(t *testing.T) *testRepo {
	t.Helper()
	dir := t.TempDir()
	repo, err := git.PlainInit(dir, false)
	if err != nil {
		t.Fatalf("init repo: %v", err)
	}
	// 固定使用 main 分支
	if err := repo.Storer.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, plumbing.NewBranchReferenceName("main"))); err != nil {
		t.Fatalf("set HEAD: %v", err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatalf("worktree: %v", err)
	}
	return &testRepo{t: t, dir: dir, wt: wt}
}

func (r *testRepo) write(rel, content string) {
	r.t.Helper()
	p := filepath.Join(r.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *testRepo) remove(rel string) {
	r.t.Helper()
	if err := os.RemoveAll(filepath.Join(r.dir, filepath.FromSlash(rel))); err != nil {
		r.t.Fatal(err)
	}
}

func (r *testRepo) commit(msg string) string {
	r.t.Helper()
	if err := r.wt.AddWithOptions(&git.AddOptions{All: true}); err != nil {
		r.t.Fatalf("add: %v", err)
	}
	h, err := r.wt.Commit(msg, &git.CommitOptions{
		Author: &object.Signature{Name: "tester", Email: "tester@example.com", When: time.Now()},
	})
	if err != nil {
		r.t.Fatalf("commit: %v", err)
	}
	return h.String()
}

func (r *testRepo) url() string { return "file://" + filepath.ToSlash(r.dir) }

type testEnv struct {
	t       *testing.T
	dataDir string
	groups  *groups.Store
	gallery *script.Gallery
	rules   *rules.Chain
	svc     *Service
	repo    *testRepo
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	dataDir := t.TempDir()
	gs, err := groups.NewStore(dataDir, nil)
	if err != nil {
		t.Fatalf("groups store: %v", err)
	}
	gallery := script.NewGallery(filepath.Join(dataDir, "scripts"))
	chain, err := rules.NewChain(dataDir)
	if err != nil {
		t.Fatalf("rules chain: %v", err)
	}
	svc, err := NewService(dataDir, gs, gallery, chain, nil, nil, nil)
	if err != nil {
		t.Fatalf("gitsync service: %v", err)
	}
	repo := newTestRepo(t)
	return &testEnv{t: t, dataDir: dataDir, groups: gs, gallery: gallery, rules: chain, svc: svc, repo: repo}
}

func (e *testEnv) configure(authType string) {
	e.t.Helper()
	if _, err := e.svc.SetConfig(Input{URL: e.repo.url(), Branch: "main", AuthType: authType}); err != nil {
		e.t.Fatalf("SetConfig: %v", err)
	}
}

func groupByName(t *testing.T, gs *groups.Store, name string) groups.Group {
	t.Helper()
	for _, g := range gs.List() {
		if g.Name == name {
			return g
		}
	}
	t.Fatalf("group %q not found; have %v", name, groupNames(gs))
	return groups.Group{}
}

func groupNames(gs *groups.Store) []string {
	var out []string
	for _, g := range gs.List() {
		out = append(out, g.Name)
	}
	sort.Strings(out)
	return out
}

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func assertStrings(t *testing.T, label string, got, want []string) {
	t.Helper()
	g, w := sortedCopy(got), sortedCopy(want)
	if strings.Join(g, ",") != strings.Join(w, ",") {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}

// ---- 用例 ----

func TestSyncFromLocalRepoAndIdempotent(t *testing.T) {
	e := newTestEnv(t)
	e.repo.write("学信网替换规则/group.json", `{
  "id": "grp-chsi-replace",
  "name": "学信网替换规则",
  "enabled": true,
  "rule_ids": ["imp-666", "vf-pass-statusCode"],
  "custom_rule_ids": ["imp-666"],
  "scripts": ["logic.js", "mock.js"],
  "custom_scripts": ["logic.js", "mock.js"],
  "devices": [{"ip": "10.10.11.10", "mac": "AA:DC:57:17:D2:16"}],
  "domain_mode": "only",
  "domains": ["my.chsi.com.cn", "*.chsi.com.cn"],
  "capture_mode": "proxy_record"
}`)
	e.repo.write("学信网替换规则/logic.js", "// logic v1\n")
	e.repo.write("学信网替换规则/mock.js", "// mock v1\n")
	e.repo.write("芒果TV/group.json", `{"name":"芒果TV","enabled":false,"domains":["*.mgtv.com"],"domain_mode":"only"}`)
	e.repo.write("芒果TV/mango-tv-svip.js", "// mango v1\n")
	e.repo.write("README.md", "not a group")
	e.repo.write("assets/logo.txt", "no group.json here")
	commit := e.repo.commit("init")

	e.configure(AuthNone)
	res, err := e.svc.Sync(context.Background())
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	assertStrings(t, "GroupsAdded", res.GroupsAdded, []string{"学信网替换规则", "芒果TV"})
	assertStrings(t, "ScriptsWritten", res.ScriptsWritten, []string{"logic.js", "mock.js", "mango-tv-svip.js"})
	if len(res.GroupsUpdated) != 0 || len(res.GroupsRemoved) != 0 || len(res.ScriptsRemoved) != 0 {
		t.Fatalf("unexpected changes: %+v", res)
	}
	if res.Commit != commit {
		t.Fatalf("commit = %q, want %q", res.Commit, commit)
	}
	if len(res.Warnings) == 0 || !strings.Contains(strings.Join(res.Warnings, "\n"), "assets") {
		t.Fatalf("expected warning about assets/ without group.json, got %v", res.Warnings)
	}

	g1 := groupByName(t, e.groups, "学信网替换规则")
	if g1.ID != "grp-chsi-replace" || !g1.Enabled || g1.DomainMode != "only" || g1.CaptureMode != "proxy_record" {
		t.Fatalf("group 1 fields wrong: %+v", g1)
	}
	assertStrings(t, "scripts", g1.Scripts, []string{"logic.js", "mock.js"})
	assertStrings(t, "custom_scripts", g1.CustomScripts, []string{"logic.js", "mock.js"})
	assertStrings(t, "rule_ids", g1.RuleIDs, []string{"imp-666", "vf-pass-statusCode"})
	assertStrings(t, "domains", g1.Domains, []string{"my.chsi.com.cn", "*.chsi.com.cn"})
	if len(g1.Devices) != 1 || g1.Devices[0].MAC != "aa:dc:57:17:d2:16" {
		t.Fatalf("devices wrong: %+v", g1.Devices)
	}

	g2 := groupByName(t, e.groups, "芒果TV")
	if g2.ID == "" || !strings.HasPrefix(g2.ID, "grp-") || g2.Enabled || g2.CaptureMode != "proxy_record" {
		t.Fatalf("group 2 fields wrong: %+v", g2)
	}
	assertStrings(t, "group2 scripts", g2.Scripts, []string{"mango-tv-svip.js"})

	// [v1.7.2.34] 需求组脚本写入各组私有目录, 公共脚本库(规则库)不再出现
	if got := e.gallery.ListInstalled(); len(got) != 0 {
		t.Fatalf("public scripts should stay empty for group-private sync, got %v", got)
	}
	if got := e.gallery.ListGroupInstalled(g1.ID); len(got) != 2 {
		t.Fatalf("group1 private scripts = %v, want 2 files", got)
	}
	if got := e.gallery.ListGroupInstalled(g2.ID); len(got) != 1 {
		t.Fatalf("group2 private scripts = %v, want 1 file", got)
	}
	if src, err := e.gallery.ReadGroup(g1.ID, "logic.js"); err != nil || src != "// logic v1\n" {
		t.Fatalf("logic.js content = %q, %v", src, err)
	}
	if _, err := e.gallery.Read("logic.js"); err == nil {
		t.Fatalf("logic.js should not exist in public scripts dir")
	}

	view := e.svc.View()
	if view.LastStatus != "success" || view.LastError != "" || view.LastSyncAt == 0 || view.LastResult == nil {
		t.Fatalf("view state wrong: %+v", view)
	}

	// 再同步一次: 完全幂等
	res2, err := e.svc.Sync(context.Background())
	if err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	if len(res2.GroupsAdded)+len(res2.GroupsUpdated)+len(res2.GroupsRemoved)+len(res2.ScriptsWritten)+len(res2.ScriptsRemoved) != 0 {
		t.Fatalf("second sync should be no-op, got %+v", res2)
	}
}

func TestSyncUpdateRenameAndPrune(t *testing.T) {
	e := newTestEnv(t)
	e.repo.write("组A/group.json", `{"id":"grp-aaaa111111","name":"组A","enabled":true,"scripts":["a1.js","a2.js"],"domain_mode":"only","domains":["a.com"]}`)
	e.repo.write("组A/a1.js", "// a1 v1\n")
	e.repo.write("组A/a2.js", "// a2 v1\n")
	e.repo.write("组B/group.json", `{"id":"grp-bbbb222222","name":"组B","enabled":true,"scripts":["b1.js"],"domain_mode":"only","domains":["b.com"]}`)
	e.repo.write("组B/b1.js", "// b1 v1\n")
	e.repo.commit("init")

	e.configure(AuthNone)
	if _, err := e.svc.Sync(context.Background()); err != nil {
		t.Fatalf("initial Sync: %v", err)
	}

	// 本地手工引用了 b1.js 的需求组(同步删脚本时要保留它)
	if _, err := e.groups.Create(groups.Group{Name: "本地手写组", Scripts: []string{"b1.js"}, DomainMode: "only"}); err != nil {
		t.Fatalf("create local group: %v", err)
	}

	// 仓库变更: 组A 改名组A改(保留 id), a1 改内容, a2 删除, a3 新增; 组B 整个删除
	e.repo.remove("组A")
	e.repo.write("组A改/group.json", `{"id":"grp-aaaa111111","name":"组A改","enabled":true,"scripts":["a1.js","a3.js"],"domain_mode":"only","domains":["a.com"]}`)
	e.repo.write("组A改/a1.js", "// a1 v2\n")
	e.repo.write("组A改/a3.js", "// a3 v1\n")
	e.repo.remove("组B")
	e.repo.write("组C/group.json", `{"id":"grp-cccc333333","name":"组C","enabled":true,"scripts":["c1.js"],"domain_mode":"only","domains":["c.com"]}`)
	e.repo.write("组C/c1.js", "// c1 v1\n")
	e.repo.commit("update")

	res, err := e.svc.Sync(context.Background())
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	assertStrings(t, "GroupsUpdated", res.GroupsUpdated, []string{"组A改"})
	assertStrings(t, "GroupsRemoved", res.GroupsRemoved, []string{"组B"})
	assertStrings(t, "GroupsAdded", res.GroupsAdded, []string{"组C"})
	assertStrings(t, "ScriptsWritten", res.ScriptsWritten, []string{"a1.js", "a3.js", "c1.js"})
	// a2.js 不再被任何组引用 → 删除; b1.js 仍被本地手写组引用 → 保留
	assertStrings(t, "ScriptsRemoved", res.ScriptsRemoved, []string{"a2.js"})

	ga := groupByName(t, e.groups, "组A改")
	if ga.ID != "grp-aaaa111111" {
		t.Fatalf("renamed group lost id: %+v", ga)
	}
	assertStrings(t, "group A scripts", ga.Scripts, []string{"a1.js", "a3.js"})
	if src, err := e.gallery.ReadGroup("grp-aaaa111111", "a1.js"); err != nil || src != "// a1 v2\n" {
		t.Fatalf("a1.js = %q, %v", src, err)
	}
	if src, err := e.gallery.ReadGroup("grp-aaaa111111", "a3.js"); err != nil || src != "// a3 v1\n" {
		t.Fatalf("a3.js = %q, %v", src, err)
	}
	if _, err := e.gallery.ReadGroup("grp-aaaa111111", "a2.js"); err == nil {
		t.Fatalf("a2.js should be removed from group A private dir")
	}
	if _, err := e.gallery.ReadAny("a2.js"); err == nil {
		t.Fatalf("a2.js should be removed")
	}
	if _, err := e.gallery.ReadAny("b1.js"); err != nil {
		t.Fatalf("b1.js should be kept (referenced by local group): %v", err)
	}
	if len(e.gallery.ListInstalled()) != 0 {
		t.Fatalf("group sync must not write public scripts: %v", e.gallery.ListInstalled())
	}
	if _, ok := e.groups.Get("grp-bbbb222222"); ok {
		t.Fatalf("组B should be removed")
	}

	// 删掉本地手写组后再同步: b1.js 无引用 → 被清理
	if err := e.groups.Delete(groupByName(t, e.groups, "本地手写组").ID); err != nil {
		t.Fatalf("delete local group: %v", err)
	}
	res3, err := e.svc.Sync(context.Background())
	if err != nil {
		t.Fatalf("third Sync: %v", err)
	}
	assertStrings(t, "ScriptsRemoved(3rd)", res3.ScriptsRemoved, []string{"b1.js"})
	if _, err := e.gallery.ReadAny("b1.js"); err == nil {
		t.Fatalf("b1.js should be removed now")
	}
}

func TestScanRepoNameMismatchAndMissingMeta(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, content string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("真实组名/group.json", `{"name":"别的名字","scripts":["x.js","y.js"]}`)
	mustWrite("真实组名/x.js", "// x\n")
	mustWrite("非需求组/readme.txt", "ignored")

	plan, warnings, err := scanRepo(root)
	if err != nil {
		t.Fatalf("scanRepo: %v", err)
	}
	if len(plan) != 1 || plan[0].folder != "真实组名" {
		t.Fatalf("plan = %+v", plan)
	}
	if len(plan[0].scripts) != 1 || plan[0].scripts[0].name != "x.js" {
		t.Fatalf("scripts should come from actual files: %+v", plan[0].scripts)
	}
	joined := strings.Join(warnings, "\n")
	if !strings.Contains(joined, "与文件夹名不一致") {
		t.Fatalf("missing name mismatch warning: %v", warnings)
	}
	if !strings.Contains(joined, "scripts 清单与文件夹内实际脚本不一致") {
		t.Fatalf("missing scripts mismatch warning: %v", warnings)
	}
	if !strings.Contains(joined, "非需求组") {
		t.Fatalf("missing ignored folder warning: %v", warnings)
	}
}

func TestScanRepoBadGroupJSON(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "坏组")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "group.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := scanRepo(root); err == nil {
		t.Fatalf("expected error for invalid group.json")
	}
}

func TestConfigValidationAndSecretsMasked(t *testing.T) {
	e := newTestEnv(t)

	cases := []struct {
		name string
		in   Input
		want string
	}{
		{"empty url", Input{AuthType: AuthNone}, "仓库地址"},
		{"bad url", Input{URL: "ftp://example.com/repo.git", AuthType: AuthNone}, "格式不支持"},
		{"basic no username", Input{URL: "https://example.com/r.git", AuthType: AuthBasic, Password: "x"}, "用户名"},
		{"basic no password", Input{URL: "https://example.com/r.git", AuthType: AuthBasic, Username: "u"}, "密码"},
		{"ssh no key", Input{URL: "ssh://git@example.com/r.git", AuthType: AuthSSH}, "私钥"},
		{"ssh bad key", Input{URL: "ssh://git@example.com/r.git", AuthType: AuthSSH, PrivateKey: "not a key"}, "SSH 私钥解析失败"},
		{"unknown auth", Input{URL: "https://example.com/r.git", AuthType: "token"}, "不支持的认证方式"},
	}
	for _, c := range cases {
		if _, err := e.svc.SetConfig(c.in); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: err = %v, want contains %q", c.name, err, c.want)
		}
	}

	// 用户名密码: 保存后密钥不回显, 留空保持原值
	if _, err := e.svc.SetConfig(Input{URL: "https://example.com/r.git", Branch: "dev", AuthType: AuthBasic, Username: "alice", Password: "s3cret-pass"}); err != nil {
		t.Fatalf("basic SetConfig: %v", err)
	}
	view := e.svc.View()
	if view.HasPassword != true {
		t.Fatalf("HasPassword should be true: %+v", view)
	}
	raw, _ := json.Marshal(view)
	if strings.Contains(string(raw), "s3cret-pass") {
		t.Fatalf("view leaks password: %s", raw)
	}
	if _, err := e.svc.SetConfig(Input{URL: "https://example.com/r.git", Branch: "dev", AuthType: AuthBasic, Username: "alice"}); err != nil {
		t.Fatalf("keep password failed: %v", err)
	}
	if auth, err := buildAuth(e.svc.cfg); err != nil {
		t.Fatalf("buildAuth: %v", err)
	} else if ba, ok := auth.(*githttp.BasicAuth); !ok || ba.Username != "alice" || ba.Password != "s3cret-pass" {
		t.Fatalf("basic auth not preserved: %#v", auth)
	}

	// SSH 私钥: 生成一把 ed25519 测试密钥
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "test")
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := string(pem.EncodeToMemory(block))
	if _, err := e.svc.SetConfig(Input{URL: "ssh://git@example.com/r.git", Branch: "", AuthType: AuthSSH, Username: "", PrivateKey: keyPEM}); err != nil {
		t.Fatalf("ssh SetConfig: %v", err)
	}
	view = e.svc.View()
	if view.AuthType != AuthSSH || !view.HasPrivateKey || view.Branch != "main" {
		t.Fatalf("ssh view wrong: %+v", view)
	}
	raw, _ = json.Marshal(view)
	if strings.Contains(string(raw), "PRIVATE KEY") {
		t.Fatalf("view leaks private key: %s", raw)
	}
	auth, err := buildAuth(e.svc.cfg)
	if err != nil {
		t.Fatalf("ssh buildAuth: %v", err)
	}
	if _, ok := auth.(*gitssh.PublicKeys); !ok {
		t.Fatalf("ssh auth type = %T", auth)
	}

	// 加密私钥 + 口令
	encBlock, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "test", []byte("key-pass"))
	if err != nil {
		t.Fatal(err)
	}
	encPEM := string(pem.EncodeToMemory(encBlock))
	if _, err := e.svc.SetConfig(Input{URL: "ssh://git@example.com/r.git", AuthType: AuthSSH, PrivateKey: encPEM}); err == nil {
		t.Fatalf("encrypted key without passphrase should fail")
	}
	if _, err := e.svc.SetConfig(Input{URL: "ssh://git@example.com/r.git", AuthType: AuthSSH, PrivateKey: encPEM, Passphrase: "key-pass"}); err != nil {
		t.Fatalf("encrypted key with passphrase failed: %v", err)
	}
}

func TestCloneURLUsernameInjection(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
		want string
	}{
		{"ssh no user injects", Config{URL: "ssh://git.itgank.com:2222/devops/netloom.git", AuthType: AuthSSH, Username: "gitea"}, "ssh://gitea@git.itgank.com:2222/devops/netloom.git"},
		{"ssh with user untouched", Config{URL: "ssh://bob@git.itgank.com:2222/devops/netloom.git", AuthType: AuthSSH, Username: "gitea"}, "ssh://bob@git.itgank.com:2222/devops/netloom.git"},
		{"scp style untouched", Config{URL: "git@github.com:x/y.git", AuthType: AuthSSH, Username: "gitea"}, "git@github.com:x/y.git"},
		{"basic untouched", Config{URL: "https://example.com/r.git", AuthType: AuthBasic, Username: "alice"}, "https://example.com/r.git"},
	}
	for _, c := range cases {
		if got := cloneURL(c.cfg); got != c.want {
			t.Fatalf("%s: cloneURL = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSSHUserResolution(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
		want string
	}{
		{"url user wins", Config{URL: "ssh://gitea@git.itgank.com:2222/devops/netloom.git", AuthType: AuthSSH}, "gitea"},
		{"url user wins over cfg", Config{URL: "ssh://gitea@git.itgank.com/x.git", AuthType: AuthSSH, Username: "bob"}, "gitea"},
		{"scp style user", Config{URL: "git@github.com:x/y.git", AuthType: AuthSSH}, "git"},
		{"cfg username when no url user", Config{URL: "ssh://git.itgank.com:2222/devops/netloom.git", AuthType: AuthSSH, Username: "gitea"}, "gitea"},
		{"default git", Config{URL: "ssh://git.itgank.com:2222/devops/netloom.git", AuthType: AuthSSH}, "git"},
	}
	for _, c := range cases {
		if got := sshUser(c.cfg); got != c.want {
			t.Fatalf("%s: sshUser = %q, want %q", c.name, got, c.want)
		}
	}
	// buildAuth 生成的 PublicKeys.User 必须与 sshUser 一致
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "test")
	if err != nil {
		t.Fatal(err)
	}
	auth, err := buildAuth(Config{URL: "ssh://gitea@git.itgank.com:2222/devops/netloom.git", AuthType: AuthSSH, PrivateKey: string(pem.EncodeToMemory(block))})
	if err != nil {
		t.Fatalf("buildAuth: %v", err)
	}
	pk, ok := auth.(*gitssh.PublicKeys)
	if !ok || pk.User != "gitea" || pk.HostKeyCallback == nil {
		t.Fatalf("PublicKeys wrong: %#v", auth)
	}
}

func TestSyncFailureRecordsRedactedError(t *testing.T) {
	e := newTestEnv(t)
	if _, err := e.svc.SetConfig(Input{URL: "https://127.0.0.1:1/nope.git", Branch: "main", AuthType: AuthBasic, Username: "alice", Password: "super-secret-pw"}); err != nil {
		t.Fatalf("SetConfig: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := e.svc.Sync(ctx); err == nil {
		t.Fatalf("expected sync failure against closed port")
	} else if strings.Contains(err.Error(), "super-secret-pw") {
		t.Fatalf("error leaks password: %v", err)
	}
	v := e.svc.View()
	if v.LastStatus != "error" || v.LastError == "" {
		t.Fatalf("last status not recorded: %+v", v)
	}
	if strings.Contains(v.LastError, "super-secret-pw") {
		t.Fatalf("last_error leaks password: %s", v.LastError)
	}
}

// [v1.7.2.37] 回归: 文件夹 *.js = 组自定义脚本(custom_scripts 一一对应);
// group.json 的 scripts 是绑定清单(可引用公共/订阅脚本), 不被文件夹内容覆盖;
// custom_scripts 顺序按声明保留, 未声明文件按字母序补尾并告警。
func TestSyncPreservesScriptOrderAndCustomScripts(t *testing.T) {
	e := newTestEnv(t)
	e.repo.write("小伴龙svip/group.json", `{
  "id": "grp-xbl-svip",
  "name": "小伴龙svip",
  "enabled": true,
  "rule_ids": ["xbl-svip-player-headers"],
  "custom_rule_ids": ["xbl-svip-player-headers"],
  "scripts": ["xbl-svip.js", "ella-svip.js"],
  "custom_scripts": ["xbl-svip.js", "ghost.js"],
  "domain_mode": "only",
  "domains": ["*.youban.com"],
  "capture_mode": "proxy_record"
}`)
	e.repo.write("小伴龙svip/xbl-svip.js", "// xbl\n")
	e.repo.write("小伴龙svip/ella-svip.js", "// ella\n")
	e.repo.write("小伴龙svip/extra-z.js", "// undeclared but present\n")
	e.repo.write("win10-百度云加速/group.json", `{
  "id": "grp-94aba87daa",
  "name": "win10-百度云加速",
  "enabled": true,
  "scripts": ["sub-sub-47976438-1.js"],
  "custom_scripts": [],
  "domain_mode": "only",
  "domains": ["*.baidu.com"]
}`)
	e.repo.write("win10-百度云加速/sub-sub-47976438-1.js", "// win10\n")
	e.repo.write("无声明/group.json", `{"name":"无声明","enabled":true,"domain_mode":"only","domains":["*.example.com"]}`)
	e.repo.write("无声明/b.js", "// b\n")
	e.repo.write("无声明/a.js", "// a\n")
	e.repo.write("订阅组/group.json", `{"id":"grp-subdemo","name":"订阅组","enabled":true,"scripts":["sub-sub-1234-1.js"],"custom_scripts":[],"domain_mode":"only","domains":["*.sub.example.com"]}`)
	e.repo.write("订阅组/sub-sub-1234-1.js", "// sub script\n")
	e.repo.commit("init")

	e.configure(AuthNone)
	res, err := e.svc.Sync(context.Background())
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if len(res.Warnings) == 0 || !strings.Contains(strings.Join(res.Warnings, "\n"), "小伴龙svip") {
		t.Fatalf("expected warning about undeclared extra-z.js, got %v", res.Warnings)
	}

	g := groupByName(t, e.groups, "小伴龙svip")
	// scripts 是绑定清单, 以 group.json 声明为准(extra-z 未声明不绑定)
	if got, want := strings.Join(g.Scripts, ","), "xbl-svip.js,ella-svip.js"; got != want {
		t.Fatalf("scripts order = %q, want %q", got, want)
	}
	// custom_scripts = 声明(过滤到实际文件) + 未声明文件夹文件补尾
	if got, want := strings.Join(g.CustomScripts, ","), "xbl-svip.js,ella-svip.js,extra-z.js"; got != want {
		t.Fatalf("custom_scripts = %q, want %q", got, want)
	}

	gw := groupByName(t, e.groups, "win10-百度云加速")
	if got, want := strings.Join(gw.Scripts, ","), "sub-sub-47976438-1.js"; got != want {
		t.Fatalf("win10 scripts = %q, want %q", got, want)
	}
	if len(gw.CustomScripts) != 0 {
		t.Fatalf("win10 custom_scripts = %v, want empty (group.json 显式声明 [])", gw.CustomScripts)
	}
	// 文件夹里的 sub-* 脚本仍写公共订阅脚本库
	if src, err := e.gallery.Read("sub-sub-47976438-1.js"); err != nil || src != "// win10\n" {
		t.Fatalf("win10 sub script should stay public: %q, %v", src, err)
	}
	if pub := e.gallery.ListInstalled(); len(pub) != 2 {
		t.Fatalf("public scripts = %v, want the two sub-* scripts (订阅组 + win10)", pub)
	}

	gn := groupByName(t, e.groups, "无声明")
	if got, want := strings.Join(gn.Scripts, ","), "a.js,b.js"; got != want {
		t.Fatalf("无声明 scripts = %q, want %q", got, want)
	}
	if got, want := strings.Join(gn.CustomScripts, ","), "a.js,b.js"; got != want {
		t.Fatalf("无声明 custom_scripts fallback = %q, want %q", got, want)
	}

	// [v1.7.2.35] 订阅脚本(sub-*.js)属于公共订阅脚本库, 不进组私有目录
	gs := groupByName(t, e.groups, "订阅组")
	if got, want := strings.Join(gs.Scripts, ","), "sub-sub-1234-1.js"; got != want {
		t.Fatalf("订阅组 scripts = %q, want %q", got, want)
	}
	if src, err := e.gallery.Read("sub-sub-1234-1.js"); err != nil || src != "// sub script\n" {
		t.Fatalf("sub script should stay in public scripts dir: %q, %v", src, err)
	}
	if owner := e.gallery.PrivateOwner("sub-sub-1234-1.js"); owner != "" {
		t.Fatalf("sub script must not be moved to group private dir, owner=%q", owner)
	}

	// 二次同步必须幂等：顺序与 custom_scripts 不再漂移
	res2, err := e.svc.Sync(context.Background())
	if err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	if len(res2.GroupsUpdated)+len(res2.GroupsAdded)+len(res2.GroupsRemoved) != 0 {
		t.Fatalf("second sync should be no-op, got %+v", res2)
	}
}

// [v1.7.2.37] 绑定清单可引用公共/订阅脚本(文件夹里没有该文件):
// scripts 保留引用、不写私有目录、也不写公共库(公共/订阅脚本由订阅层生成)。
func TestSyncBindingKeepsPublicScriptReference(t *testing.T) {
	e := newTestEnv(t)
	e.repo.write("引用组/group.json", `{
  "id": "grp-ref123",
  "name": "引用组",
  "enabled": true,
  "scripts": ["sub-xyz-1.js", "local1.js"],
  "custom_scripts": ["local1.js"],
  "domain_mode": "only",
  "domains": ["*.ref.example.com"]
}`)
	e.repo.write("引用组/local1.js", "// local\n")
	e.repo.commit("init")

	e.configure(AuthNone)
	if _, err := e.svc.Sync(context.Background()); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	g := groupByName(t, e.groups, "引用组")
	if got, want := strings.Join(g.Scripts, ","), "sub-xyz-1.js,local1.js"; got != want {
		t.Fatalf("scripts binding = %q, want %q", got, want)
	}
	if got, want := strings.Join(g.CustomScripts, ","), "local1.js"; got != want {
		t.Fatalf("custom_scripts = %q, want %q", got, want)
	}
	if got := e.gallery.ListGroupInstalled("grp-ref123"); len(got) != 1 || got[0] != "local1.js" {
		t.Fatalf("private scripts = %v, want [local1.js]", got)
	}
	if got := e.gallery.ListInstalled(); len(got) != 0 {
		t.Fatalf("public scripts = %v, want empty (sub-xyz-1.js 不在文件夹不应落公共库)", got)
	}
}

// [v1.7.2.38] 双向同步回归: 组 rules.json 的自定义规则定义导入规则库(导入后
// Enabled=false, 激活由组勾选管理); 内容变化重导入; rules.json 缺失仅告警保持现状;
// 从 rules.json 与 custom_rule_ids 同时删除后规则库随之清理。
func TestSyncImportsAndPrunesRuleDefinitions(t *testing.T) {
	e := newTestEnv(t)
	e.repo.write("组R/group.json", `{"id":"grp-ruleabc","name":"组R","enabled":true,"rule_ids":["grp-x-rule1"],"custom_rule_ids":["grp-x-rule1"],"domain_mode":"only","domains":["*.r.example.com"]}`)
	e.repo.write("组R/rules.json", `{"rules":[{"id":"grp-x-rule1","enabled":true,"type":"header","description":"v1","match":{"host":"a.test"},"header":{"phase":"response","set":{"x":"1"}}}]}`)
	e.repo.commit("init")

	e.configure(AuthNone)
	res, err := e.svc.Sync(context.Background())
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	assertStrings(t, "RulesUpserted", res.RulesUpserted, []string{"grp-x-rule1"})
	assertStrings(t, "GroupsAdded", res.GroupsAdded, []string{"组R"})
	var imported rules.Rule
	found := false
	for _, r := range e.rules.List() {
		if r.ID == "grp-x-rule1" {
			imported, found = r, true
		}
	}
	if !found {
		t.Fatalf("grp-x-rule1 not imported into rules chain")
	}
	if imported.Enabled || imported.Description != "v1" {
		t.Fatalf("imported rule wrong: %+v", imported)
	}

	// 二次同步: 内容一致 → 幂等
	res2, err := e.svc.Sync(context.Background())
	if err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	if len(res2.RulesUpserted) != 0 || len(res2.GroupsUpdated) != 0 {
		t.Fatalf("second sync should be no-op, got %+v", res2)
	}

	// 内容变化 → 重新导入
	e.repo.write("组R/rules.json", `{"rules":[{"id":"grp-x-rule1","enabled":true,"type":"header","description":"v2","match":{"host":"a.test"},"header":{"phase":"response","set":{"x":"1"}}}]}`)
	e.repo.commit("v2")
	res3, err := e.svc.Sync(context.Background())
	if err != nil {
		t.Fatalf("third Sync: %v", err)
	}
	assertStrings(t, "RulesUpserted(3rd)", res3.RulesUpserted, []string{"grp-x-rule1"})
	for _, r := range e.rules.List() {
		if r.ID == "grp-x-rule1" && r.Description != "v2" {
			t.Fatalf("rule not updated: %+v", r)
		}
	}

	// 仅删 rules.json: 组仍登记归属 → 规则保留 + 告警
	e.repo.remove("组R/rules.json")
	e.repo.commit("remove-defs")
	res4, err := e.svc.Sync(context.Background())
	if err != nil {
		t.Fatalf("fourth Sync: %v", err)
	}
	if len(res4.RulesRemoved) != 0 {
		t.Fatalf("rule must be kept while group still claims ownership: %+v", res4)
	}
	if _, found := findRule(e.rules.List(), "grp-x-rule1"); !found {
		t.Fatalf("rule should be kept")
	}

	// 组同时去掉归属 → 规则库随之清理
	e.repo.write("组R/group.json", `{"id":"grp-ruleabc","name":"组R","enabled":true,"domain_mode":"only","domains":["*.r.example.com"]}`)
	e.repo.commit("drop-ownership")
	res5, err := e.svc.Sync(context.Background())
	if err != nil {
		t.Fatalf("fifth Sync: %v", err)
	}
	assertStrings(t, "RulesRemoved(5th)", res5.RulesRemoved, []string{"grp-x-rule1"})
	if _, found := findRule(e.rules.List(), "grp-x-rule1"); found {
		t.Fatalf("rule should be pruned after ownership dropped")
	}
}

// [v1.7.2.39] 一一对应口径: 每条自定义规则一个 <规则id>.json 文件,
// 每个已选脚本一个 <脚本名>.js 文件; 删掉某个 .json 且组不再归属 → 规则库清理。
func TestSyncPerRuleJSONFiles(t *testing.T) {
	e := newTestEnv(t)
	e.repo.write("组P/group.json", `{
  "id": "grp-files123",
  "name": "组P",
  "enabled": true,
  "rule_ids": ["grp-p-r1", "grp-p-r2"],
  "custom_rule_ids": ["grp-p-r1", "grp-p-r2"],
  "scripts": ["p.js"],
  "custom_scripts": ["p.js"],
  "domain_mode": "only",
  "domains": ["*.p.example.com"]
}`)
	e.repo.write("组P/p.js", "// p script\n")
	e.repo.write("组P/grp-p-r1.json", `{"id":"grp-p-r1","enabled":true,"type":"header","description":"r1","match":{"host":"a.test"}}`)
	e.repo.write("组P/grp-p-r2.json", `{"id":"grp-p-r2","enabled":true,"type":"header","description":"r2","match":{"host":"b.test"}}`)
	e.repo.commit("init")

	e.configure(AuthNone)
	res, err := e.svc.Sync(context.Background())
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	assertStrings(t, "RulesUpserted", res.RulesUpserted, []string{"grp-p-r1", "grp-p-r2"})
	assertStrings(t, "ScriptsWritten", res.ScriptsWritten, []string{"p.js"})
	if got := len(e.gallery.ListGroupInstalled("grp-files123")); got != 1 {
		t.Fatalf("private scripts = %d, want 1", got)
	}
	if len(e.gallery.ListInstalled()) != 0 {
		t.Fatalf("public scripts should stay empty, got %v", e.gallery.ListInstalled())
	}
	for _, rid := range []string{"grp-p-r1", "grp-p-r2"} {
		if _, found := findRule(e.rules.List(), rid); !found {
			t.Fatalf("rule %s missing from chain", rid)
		}
	}

	// 删除 grp-p-r2.json 且从归属移除 → 规则库清理第二条, 第一条保留
	e.repo.remove("组P/grp-p-r2.json")
	e.repo.write("组P/group.json", `{
  "id": "grp-files123", "name": "组P", "enabled": true,
  "rule_ids": ["grp-p-r1"], "custom_rule_ids": ["grp-p-r1"],
  "scripts": ["p.js"], "custom_scripts": ["p.js"],
  "domain_mode": "only", "domains": ["*.p.example.com"]
}`)
	e.repo.commit("remove-r2")
	res2, err := e.svc.Sync(context.Background())
	if err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	assertStrings(t, "RulesRemoved", res2.RulesRemoved, []string{"grp-p-r2"})
	if _, found := findRule(e.rules.List(), "grp-p-r1"); !found {
		t.Fatalf("grp-p-r1 should be kept")
	}
	if _, found := findRule(e.rules.List(), "grp-p-r2"); found {
		t.Fatalf("grp-p-r2 should be removed")
	}
}
