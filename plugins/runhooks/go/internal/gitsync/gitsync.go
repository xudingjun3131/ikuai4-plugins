// Package gitsync 实现「需求组从 Git 仓库同步」。
//
// 仓库约定(与本地镜像仓库一致): 仓库根目录下「一个需求组一个文件夹」,
// 文件夹名 = 需求组名称(完全对应), 文件夹内:
//
//	group.json   需求组元数据(id / enabled / rule_ids / custom_rule_ids /
//	             domains / domain_mode / devices / capture_mode ...)
//	<name>.js    该需求组绑定的脚本, 逐个数与 group.json 的 scripts 一一对应
//
// 同步时用纯 Go 的 go-git 拉取远程仓库(无需设备安装 git), 支持两种认证:
//   - 用户名密码(basic): HTTPS 用户名 + 密码/访问令牌
//   - SSH 私钥(ssh): 私钥 PEM/OpenSSH 格式, 可带口令
//
// 同步结果逐组写入 groups.Store(写成功即生效), 脚本写入 script.Gallery;
// 上次同步创建的组与脚本用 ledger 记账, 仓库里删除的组/脚本随之清理。
package gitsync

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/http"
	gitssh "github.com/go-git/go-git/v5/plumbing/transport/ssh"
	"golang.org/x/crypto/ssh"

	"github.com/GitterBois/runhooks/internal/groups"
	"github.com/GitterBois/runhooks/internal/script"
)

const (
	AuthNone  = "none"
	AuthBasic = "basic"
	AuthSSH   = "ssh"

	maxScriptBytes = 1 << 20 // 与 script.Gallery.Add 的 1MiB 上限一致
	syncTimeout    = 60 * time.Second
)

var groupIDRe = regexp.MustCompile(`^grp-[A-Za-z0-9-]+$`)

// Config 是持久化在 <dataDir>/git-sync/config.json 的配置(含密钥与同步账本)。
type Config struct {
	URL        string `json:"url"`
	Branch     string `json:"branch"`
	AuthType   string `json:"auth_type"` // none|basic|ssh
	Username   string `json:"username,omitempty"`
	Password   string `json:"password,omitempty"`
	PrivateKey string `json:"private_key,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`

	// 运行状态(同步流程回填, 只读)
	LastSyncAt int64   `json:"last_sync_at,omitempty"`
	LastStatus string  `json:"last_status,omitempty"` // success|error
	LastError  string  `json:"last_error,omitempty"`
	LastResult *Result `json:"last_result,omitempty"`

	// ledger: 上次同步管理的对象, 仓库删除后据此清理
	ManagedGroups  map[string]string `json:"managed_groups,omitempty"`  // 文件夹名 -> 组 ID
	ManagedScripts []string          `json:"managed_scripts,omitempty"` // 同步写入过的脚本文件名
}

// View 是对外返回的配置视图: 密钥不回传, 只给是否已设置的标记。
type View struct {
	URL           string  `json:"url"`
	Branch        string  `json:"branch"`
	AuthType      string  `json:"auth_type"`
	Username      string  `json:"username"`
	HasPassword   bool    `json:"has_password"`
	HasPrivateKey bool    `json:"has_private_key"`
	HasPassphrase bool    `json:"has_passphrase"`
	LastSyncAt    int64   `json:"last_sync_at"`
	LastStatus    string  `json:"last_status"`
	LastError     string  `json:"last_error,omitempty"`
	LastResult    *Result `json:"last_result,omitempty"`
}

// Input 是保存配置的入参。密钥字段留空表示保持已保存的值不变。
type Input struct {
	URL        string `json:"url"`
	Branch     string `json:"branch"`
	AuthType   string `json:"auth_type"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	PrivateKey string `json:"private_key"`
	Passphrase string `json:"passphrase"`
}

// Result 是一次同步的结果摘要。
type Result struct {
	Commit         string   `json:"commit,omitempty"`
	Branch         string   `json:"branch,omitempty"`
	SyncedAt       int64    `json:"synced_at"`
	GroupsAdded    []string `json:"groups_added"`
	GroupsUpdated  []string `json:"groups_updated"`
	GroupsRemoved  []string `json:"groups_removed"`
	ScriptsWritten []string `json:"scripts_written"`
	ScriptsRemoved []string `json:"scripts_removed"`
	Warnings       []string `json:"warnings"`
}

// Service 是需求组 Git 同步服务(串行执行, 配置与账本原子落盘)。
type Service struct {
	mu       sync.Mutex
	dir      string // <dataDir>/git-sync
	cfgPath  string
	repoDir  string // <dataDir>/git-sync/repo 最近一次检出目录
	groups   *groups.Store
	gallery  *script.Gallery
	onScript func()
	log      *slog.Logger
	cfg      Config
}

// NewService 创建服务并加载已有配置(没有配置文件时用默认值)。
func NewService(dataDir string, gs *groups.Store, gallery *script.Gallery, onScriptChange func(), log *slog.Logger) (*Service, error) {
	if log == nil {
		log = slog.Default()
	}
	dir := filepath.Join(dataDir, "git-sync")
	s := &Service{
		dir:      dir,
		cfgPath:  filepath.Join(dir, "config.json"),
		repoDir:  filepath.Join(dir, "repo"),
		groups:   gs,
		gallery:  gallery,
		onScript: onScriptChange,
		log:      log,
		cfg:      Config{AuthType: AuthNone, Branch: "main"},
	}
	b, err := os.ReadFile(s.cfgPath)
	if err == nil {
		var c Config
		if err := json.Unmarshal(b, &c); err != nil {
			return nil, fmt.Errorf("git-sync/config.json 解析失败: %w", err)
		}
		s.cfg = normalizeLoaded(c)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return s, nil
}

func normalizeLoaded(c Config) Config {
	c.URL = strings.TrimSpace(c.URL)
	c.Branch = strings.TrimSpace(c.Branch)
	if c.Branch == "" {
		c.Branch = "main"
	}
	c.AuthType = strings.ToLower(strings.TrimSpace(c.AuthType))
	if c.AuthType == "" {
		c.AuthType = AuthNone
	}
	c.Username = strings.TrimSpace(c.Username)
	return c
}

func viewOf(c Config) View {
	return View{
		URL:           c.URL,
		Branch:        c.Branch,
		AuthType:      c.AuthType,
		Username:      c.Username,
		HasPassword:   c.Password != "",
		HasPrivateKey: strings.TrimSpace(c.PrivateKey) != "",
		HasPassphrase: c.Passphrase != "",
		LastSyncAt:    c.LastSyncAt,
		LastStatus:    c.LastStatus,
		LastError:     c.LastError,
		LastResult:    c.LastResult,
	}
}

// View 返回当前配置视图(密钥只返回是否已设置)。
func (s *Service) View() View {
	s.mu.Lock()
	defer s.mu.Unlock()
	return viewOf(s.cfg)
}

// SetConfig 校验并保存配置。password/private_key/passphrase 留空 = 保持原值。
func (s *Service) SetConfig(in Input) (View, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cfg
	next.URL = strings.TrimSpace(in.URL)
	next.Branch = strings.TrimSpace(in.Branch)
	if next.Branch == "" {
		next.Branch = "main"
	}
	next.AuthType = strings.ToLower(strings.TrimSpace(in.AuthType))
	if next.AuthType == "" {
		next.AuthType = AuthNone
	}
	next.Username = strings.TrimSpace(in.Username)
	if in.Password != "" {
		next.Password = in.Password
	}
	if strings.TrimSpace(in.PrivateKey) != "" {
		next.PrivateKey = in.PrivateKey
	}
	if in.Passphrase != "" {
		next.Passphrase = in.Passphrase
	}
	if err := validateConfig(next); err != nil {
		return View{}, err
	}
	s.cfg = next
	if err := s.persistLocked(); err != nil {
		return View{}, err
	}
	return viewOf(s.cfg), nil
}

func validateConfig(cfg Config) error {
	if cfg.URL == "" {
		return fmt.Errorf("请填写 Git 仓库地址")
	}
	if !validRepoURL(cfg.URL) {
		return fmt.Errorf("仓库地址格式不支持: 支持 https://、http://、ssh://、git@host:path 形式")
	}
	switch cfg.AuthType {
	case AuthNone:
	case AuthBasic:
		if cfg.Username == "" {
			return fmt.Errorf("用户名密码认证需要填写用户名")
		}
		if cfg.Password == "" {
			return fmt.Errorf("用户名密码认证需要填写密码或访问令牌")
		}
	case AuthSSH:
		if strings.TrimSpace(cfg.PrivateKey) == "" {
			return fmt.Errorf("SSH 私钥认证需要填写私钥")
		}
		if _, err := parseSigner(cfg); err != nil {
			return err
		}
	default:
		return fmt.Errorf("不支持的认证方式 %q: 仅支持 用户名密码(basic) 或 SSH 私钥(ssh)", cfg.AuthType)
	}
	return nil
}

// validRepoURL 只接受常见 Git 远程地址形态, 拒绝带空白/异常 scheme 的输入。
func validRepoURL(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.Scheme == "" {
			return false
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https", "ssh", "git":
			return u.Host != ""
		case "file":
			return u.Path != "" || u.Opaque != ""
		}
		return false
	}
	// scp 风格: git@host:path/to/repo.git
	return strings.Contains(s, "@") && strings.Contains(s, ":")
}

func (s *Service) persistLocked() error {
	b, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	tmp := s.cfgPath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.cfgPath)
}

// cloneURL 在 SSH 模式下把配置的用户名补进 URL(地址本身没带 user 时)。
func cloneURL(cfg Config) string {
	u := strings.TrimSpace(cfg.URL)
	if cfg.AuthType != AuthSSH || cfg.Username == "" || !strings.Contains(u, "://") {
		return u
	}
	pu, err := url.Parse(u)
	if err != nil || !strings.EqualFold(pu.Scheme, "ssh") || pu.User != nil {
		return u
	}
	pu.User = url.User(cfg.Username)
	return pu.String()
}

func parseSigner(cfg Config) (ssh.Signer, error) {
	key := []byte(strings.TrimSpace(cfg.PrivateKey) + "\n")
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		if cfg.Passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(key, []byte(cfg.Passphrase))
		}
		if err != nil {
			return nil, fmt.Errorf("SSH 私钥解析失败: %w", err)
		}
	}
	return signer, nil
}

// sshUser 解析 SSH 登录用户名: 地址里的用户名优先(ssh://user@host 或
// user@host:path), 其次配置里的 username, 都没有时用 git。
// 注意 go-git 的 PublicKeys.User 会直接作为 SSH 登录名, 必须与地址里的
// 用户保持一致, 不能无条件填 git。
func sshUser(cfg Config) string {
	u := strings.TrimSpace(cfg.URL)
	if strings.Contains(u, "://") {
		if pu, err := url.Parse(u); err == nil && pu.User != nil {
			if name := pu.User.Username(); name != "" {
				return name
			}
		}
	} else if at := strings.Index(u, "@"); at > 0 {
		if colon := strings.Index(u, ":"); colon == -1 || at < colon {
			return u[:at]
		}
	}
	if cfg.Username != "" {
		return cfg.Username
	}
	return gitssh.DefaultUsername
}

func buildAuth(cfg Config) (transport.AuthMethod, error) {
	switch cfg.AuthType {
	case AuthNone, "":
		return nil, nil
	case AuthBasic:
		return &http.BasicAuth{Username: cfg.Username, Password: cfg.Password}, nil
	case AuthSSH:
		signer, err := parseSigner(cfg)
		if err != nil {
			return nil, err
		}
		return &gitssh.PublicKeys{
			User:   sshUser(cfg),
			Signer: signer,
			HostKeyCallbackHelper: gitssh.HostKeyCallbackHelper{
				HostKeyCallback: ssh.InsecureIgnoreHostKey(),
			},
		}, nil
	}
	return nil, fmt.Errorf("不支持的认证方式 %q", cfg.AuthType)
}

// redact 把错误信息里可能回显的密钥替换掉, 防止写进 last_error 或返回给前端。
func redact(msg string, cfg Config) string {
	for _, sec := range []string{cfg.Password, cfg.Passphrase} {
		if len(sec) >= 4 {
			msg = strings.ReplaceAll(msg, sec, "***")
		}
	}
	return msg
}

type repoGroupMeta struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Enabled       *bool           `json:"enabled"`
	RuleIDs       []string        `json:"rule_ids"`
	CustomRuleIDs []string        `json:"custom_rule_ids"`
	Scripts       []string        `json:"scripts"`
	CustomScripts []string        `json:"custom_scripts"`
	Devices       []groups.Device `json:"devices"`
	DomainMode    string          `json:"domain_mode"`
	Domains       []string        `json:"domains"`
	CaptureMode   string          `json:"capture_mode"`
}

type repoScript struct {
	name    string
	content string
}

type repoGroup struct {
	folder  string
	meta    repoGroupMeta
	scripts []repoScript
}

// scanRepo 扫描检出目录: 每个带 group.json 的顶层文件夹 = 一个需求组。
// 脚本清单以文件夹里实际存在的 *.js 为准, 与 group.json 声明不一致时给出提示。
func scanRepo(root string) ([]repoGroup, []string, error) {
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil, nil, err
	}
	var out []repoGroup
	var warnings []string
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		folder := e.Name()
		if strings.HasPrefix(folder, ".") {
			continue
		}
		dir := filepath.Join(root, folder)
		b, err := os.ReadFile(filepath.Join(dir, "group.json"))
		if err != nil {
			if os.IsNotExist(err) {
				warnings = append(warnings, fmt.Sprintf("忽略 %s/：缺少 group.json，不是需求组文件夹", folder))
				continue
			}
			return nil, nil, err
		}
		var meta repoGroupMeta
		if err := json.Unmarshal(b, &meta); err != nil {
			return nil, nil, fmt.Errorf("%s/group.json 解析失败: %w", folder, err)
		}
		if strings.TrimSpace(meta.Name) != "" && strings.TrimSpace(meta.Name) != folder {
			warnings = append(warnings, fmt.Sprintf("%s/group.json 的 name=%q 与文件夹名不一致，以文件夹名为准", folder, meta.Name))
		}
		sub, err := os.ReadDir(dir)
		if err != nil {
			return nil, nil, err
		}
		byName := make(map[string]repoScript, len(sub))
		for _, se := range sub {
			if se.IsDir() || strings.HasPrefix(se.Name(), ".") {
				continue
			}
			if !strings.HasSuffix(strings.ToLower(se.Name()), ".js") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, se.Name()))
			if err != nil {
				return nil, nil, err
			}
			if len(data) > maxScriptBytes {
				warnings = append(warnings, fmt.Sprintf("%s/%s 超过 1MiB 上限，已跳过", folder, se.Name()))
				continue
			}
			byName[se.Name()] = repoScript{name: se.Name(), content: string(data)}
		}
		// [v1.7.2.37] 文件夹里的 *.js = 该需求组的自定义脚本(与 custom_scripts 一一对应)。
		// 顺序以 group.json 声明的 custom_scripts 为准, 未声明的文件按文件名字母序补在末尾;
		// scripts 是绑定清单(可引用公共/订阅脚本), 不再要求与文件夹一致。
		declaredCustom := cleanStrings(meta.CustomScripts)
		var scripts []repoScript
		used := make(map[string]bool, len(byName))
		for _, n := range declaredCustom {
			if sc, ok := byName[n]; ok && !used[n] {
				scripts = append(scripts, sc)
				used[n] = true
			}
		}
		var rest []string
		for n := range byName {
			if !used[n] {
				rest = append(rest, n)
			}
		}
		sort.Strings(rest)
		for _, n := range rest {
			scripts = append(scripts, byName[n])
		}
		fileNames := make([]string, 0, len(scripts))
		for _, sc := range scripts {
			fileNames = append(fileNames, sc.name)
		}
		if len(declaredCustom) > 0 && !sameStringSet(declaredCustom, fileNames) {
			warnings = append(warnings, fmt.Sprintf("%s/group.json 的 custom_scripts 与文件夹内实际脚本不一致，以文件夹为准(未声明的文件一并写入组私有脚本)", folder))
		}
		out = append(out, repoGroup{folder: folder, meta: meta, scripts: scripts})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].folder < out[j].folder })
	return out, warnings, nil
}

// Sync 拉取仓库并同步需求组与脚本。配置/拉取失败时记录 last_error 并返回错误。
func (s *Service) Sync(ctx context.Context) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.groups == nil || s.gallery == nil {
		return Result{}, fmt.Errorf("git 同步服务未就绪")
	}
	cfg := s.cfg
	fail := func(err error) (Result, error) {
		msg := redact(err.Error(), cfg)
		s.cfg.LastStatus = "error"
		s.cfg.LastError = msg
		_ = s.persistLocked()
		s.log.Warn("group git sync failed", "err", msg)
		return Result{}, fmt.Errorf("%s", msg)
	}

	work := s.repoDir
	if err := os.RemoveAll(work); err != nil {
		return fail(fmt.Errorf("清理旧检出目录失败: %w", err))
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fail(err)
	}
	auth, err := buildAuth(cfg)
	if err != nil {
		return fail(err)
	}
	cctx, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()
	opts := &git.CloneOptions{
		URL:           cloneURL(cfg),
		Auth:          auth,
		ReferenceName: plumbing.NewBranchReferenceName(cfg.Branch),
		SingleBranch:  true,
	}
	repo, err := git.PlainCloneContext(cctx, work, false, opts)
	if err != nil {
		return fail(fmt.Errorf("拉取仓库失败(请检查地址/分支/认证): %w", err))
	}
	commit := ""
	if head, err := repo.Head(); err == nil {
		commit = head.Hash().String()
	}

	plan, scanWarnings, err := scanRepo(work)
	if err != nil {
		return fail(fmt.Errorf("解析仓库内容失败: %w", err))
	}

	res := Result{
		Commit:         commit,
		Branch:         cfg.Branch,
		GroupsAdded:    []string{},
		GroupsUpdated:  []string{},
		GroupsRemoved:  []string{},
		ScriptsWritten: []string{},
		ScriptsRemoved: []string{},
		Warnings:       append([]string{}, scanWarnings...),
	}

	existingList := s.groups.List()
	existingByID := make(map[string]groups.Group, len(existingList))
	existingByName := make(map[string]groups.Group, len(existingList))
	for _, g := range existingList {
		existingByID[g.ID] = g
		if _, ok := existingByName[g.Name]; !ok {
			existingByName[g.Name] = g
		}
	}

	claimed := map[string]bool{}
	newManaged := map[string]string{}
	scriptsNeeded := map[string]bool{}

	for _, rg := range plan {
		id := resolveGroupID(rg, existingByID, existingByName, claimed)
		if owner, dup := existingByName[rg.folder]; dup && owner.ID != id {
			res.Warnings = append(res.Warnings, fmt.Sprintf("本地已存在同名需求组 %q(%s)，仓库组 id=%s，将按仓库 id 同步", rg.folder, owner.ID, id))
		}
		claimed[id] = true
		newManaged[rg.folder] = id

		for _, sc := range rg.scripts {
			scriptsNeeded[sc.name] = true
			// [v1.7.2.35] 订阅生成脚本(sub-*.js)属于订阅脚本库, 仍写公共目录, 不搬进组私有目录
			// (例如 win10-百度云加速 组里的 sub-sub-47976438-1.js); 其它脚本视为组自定义脚本,
			// 写进该组私有目录(.groups/<groupID>/), 并清理同名公共副本防止泄漏到规则库。
			if strings.HasPrefix(sc.name, "sub-") {
				cur, readErr := s.gallery.Read(sc.name)
				if readErr == nil && cur == sc.content {
					continue
				}
				if _, err := s.gallery.Add(sc.name, sc.content); err != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("%s: 脚本 %s 写入失败: %v", rg.folder, sc.name, err))
					continue
				}
				res.ScriptsWritten = append(res.ScriptsWritten, sc.name)
				continue
			}
			cur, readErr := s.gallery.ReadGroup(id, sc.name)
			if readErr == nil && cur == sc.content {
				// 同名公共副本属于历史遗留，清理掉避免泄漏到规则库
				_ = s.gallery.Remove(sc.name)
				continue
			}
			if _, err := s.gallery.AddGroup(id, sc.name, sc.content); err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s: 脚本 %s 写入失败: %v", rg.folder, sc.name, err))
				continue
			}
			_ = s.gallery.Remove(sc.name)
			res.ScriptsWritten = append(res.ScriptsWritten, sc.name)
		}

		scriptNames := make([]string, 0, len(rg.scripts))
		for _, sc := range rg.scripts {
			scriptNames = append(scriptNames, sc.name)
		}
		old, exists := existingByID[id]
		desired := buildGroup(id, rg, scriptNames, old, exists)
		if exists {
			if groupEqual(old, desired) {
				continue
			}
			if _, err := s.groups.Update(id, desired); err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s: 更新需求组失败: %v", rg.folder, err))
				continue
			}
			res.GroupsUpdated = append(res.GroupsUpdated, rg.folder)
		} else {
			if _, err := s.groups.Create(desired); err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s: 创建需求组失败: %v", rg.folder, err))
				continue
			}
			res.GroupsAdded = append(res.GroupsAdded, rg.folder)
		}
	}

	// 仓库里删除的需求组(上一轮由同步管理过) → 本地一并删除
	oldFolders := make([]string, 0, len(cfg.ManagedGroups))
	for f := range cfg.ManagedGroups {
		oldFolders = append(oldFolders, f)
	}
	sort.Strings(oldFolders)
	newIDs := map[string]bool{}
	for _, id := range newManaged {
		newIDs[id] = true
	}
	for _, folder := range oldFolders {
		id := cfg.ManagedGroups[folder]
		if _, still := newManaged[folder]; still || newIDs[id] {
			continue
		}
		if _, ok := s.groups.Get(id); !ok {
			continue
		}
		if err := s.groups.Delete(id); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s: 删除需求组失败: %v", folder, err))
			continue
		}
		res.GroupsRemoved = append(res.GroupsRemoved, folder)
	}

	// 仓库里删除的脚本: 不再被任何需求组引用才从脚本库移除
	keptManaged := map[string]bool{}
	for name := range scriptsNeeded {
		keptManaged[name] = true
	}
	for _, name := range cfg.ManagedScripts {
		if scriptsNeeded[name] {
			continue
		}
		if referencedByAnyGroup(s.groups.List(), name) {
			keptManaged[name] = true
			continue
		}
		if err := s.gallery.RemoveAny(name); err != nil && !os.IsNotExist(err) {
			res.Warnings = append(res.Warnings, fmt.Sprintf("删除脚本 %s 失败: %v", name, err))
			continue
		}
		res.ScriptsRemoved = append(res.ScriptsRemoved, name)
	}

	if s.onScript != nil && (len(res.ScriptsWritten) > 0 || len(res.ScriptsRemoved) > 0) {
		s.onScript()
	}

	now := time.Now().Unix()
	res.SyncedAt = now
	s.cfg.LastSyncAt = now
	s.cfg.LastStatus = "success"
	s.cfg.LastError = ""
	s.cfg.LastResult = &res
	s.cfg.ManagedGroups = newManaged
	s.cfg.ManagedScripts = sortedKeys(keptManaged)
	if err := s.persistLocked(); err != nil {
		return res, fmt.Errorf("保存同步状态失败: %w", err)
	}
	s.log.Info("group git sync done",
		"commit", commit, "added", len(res.GroupsAdded), "updated", len(res.GroupsUpdated),
		"removed", len(res.GroupsRemoved), "scripts_written", len(res.ScriptsWritten),
		"scripts_removed", len(res.ScriptsRemoved), "warnings", len(res.Warnings))
	return res, nil
}

// resolveGroupID 决定仓库文件夹对应的需求组 ID:
//  1. group.json 里的合法 id 且未被其它文件夹占用 → 用它(改名后仍能匹配到原组)
//  2. 否则若本地已有同名组 → 复用它的 id
//  3. 否则按文件夹名生成确定性 id(重复同步幂等)
func resolveGroupID(rg repoGroup, existingByID, existingByName map[string]groups.Group, claimed map[string]bool) string {
	if id := strings.TrimSpace(rg.meta.ID); groupIDRe.MatchString(id) && !claimed[id] {
		return id
	}
	if g, ok := existingByName[rg.folder]; ok && !claimed[g.ID] {
		return g.ID
	}
	sum := sha1.Sum([]byte("git:" + rg.folder))
	id := "grp-" + hex.EncodeToString(sum[:5])
	for claimed[id] {
		sum = sha1.Sum([]byte("git:" + rg.folder + ":" + id))
		id = "grp-" + hex.EncodeToString(sum[:5])
	}
	return id
}

func buildGroup(id string, rg repoGroup, scriptNames []string, old groups.Group, exists bool) groups.Group {
	// [v1.7.2.37] 仓库口径: 文件夹 *.js = 组自定义脚本(custom_scripts 一一对应,
	// 顺序由 scanRepo 按 group.json 的 custom_scripts 声明排定); group.json 的
	// scripts 是绑定清单, 可引用公共/订阅脚本(如 win10 的 sub-sub-47976438-1.js),
	// 不再被文件夹内容覆盖。未声明字段时回退文件夹(兼容旧仓库)。
	// sub-* 命名保留给订阅脚本(公共订阅脚本库), 不计入组自定义脚本。
	customScripts := make([]string, 0, len(scriptNames))
	for _, n := range cleanStrings(scriptNames) {
		if strings.HasPrefix(n, "sub-") {
			continue
		}
		customScripts = append(customScripts, n)
	}
	boundScripts := customScripts
	if rg.meta.Scripts != nil {
		boundScripts = cleanStrings(rg.meta.Scripts)
	}
	g := groups.Group{
		ID:            id,
		Name:          rg.folder,
		RuleIDs:       cleanStrings(rg.meta.RuleIDs),
		CustomRuleIDs: cleanStrings(rg.meta.CustomRuleIDs),
		Scripts:       boundScripts,
		CustomScripts: customScripts,
		Devices:       cleanDevices(rg.meta.Devices),
		Domains:       cleanStrings(rg.meta.Domains),
		DomainMode:    strings.ToLower(strings.TrimSpace(rg.meta.DomainMode)),
		CaptureMode:   strings.ToLower(strings.TrimSpace(rg.meta.CaptureMode)),
	}
	if rg.meta.Enabled != nil {
		g.Enabled = *rg.meta.Enabled
	} else if exists {
		g.Enabled = old.Enabled
	}
	if g.DomainMode != "all" && g.DomainMode != "only" {
		switch {
		case len(g.Domains) > 0:
			g.DomainMode = "only"
		case exists && old.DomainMode != "":
			g.DomainMode = old.DomainMode
		default:
			g.DomainMode = "all"
		}
	}
	if g.CaptureMode != "proxy_record" && g.CaptureMode != "proxy_only" && g.CaptureMode != "off" {
		if exists && old.CaptureMode != "" {
			g.CaptureMode = old.CaptureMode
		} else {
			g.CaptureMode = "proxy_record"
		}
	}
	return g
}

func groupEqual(a, b groups.Group) bool {
	return a.ID == b.ID &&
		a.Name == b.Name &&
		a.Enabled == b.Enabled &&
		equalStrings(a.RuleIDs, b.RuleIDs) &&
		equalStrings(a.Scripts, b.Scripts) &&
		equalStrings(a.CustomRuleIDs, b.CustomRuleIDs) &&
		equalStrings(a.CustomScripts, b.CustomScripts) &&
		equalStrings(a.Domains, b.Domains) &&
		a.DomainMode == b.DomainMode &&
		a.CaptureMode == b.CaptureMode &&
		equalDevices(a.Devices, b.Devices)
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalDevices(a, b []groups.Device) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func referencedByAnyGroup(list []groups.Group, name string) bool {
	for _, g := range list {
		for _, s := range g.Scripts {
			if s == name {
				return true
			}
		}
		for _, s := range g.CustomScripts {
			if s == name {
				return true
			}
		}
	}
	return false
}

func sameStringSet(a, b []string) bool {
	as := append([]string(nil), a...)
	bs := append([]string(nil), b...)
	sort.Strings(as)
	sort.Strings(bs)
	return equalStrings(as, bs)
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---- 与 groups.normalize 同口径的清洗, 保证幂等比较 ----

func cleanStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || len(v) > 256 || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func cleanDevices(in []groups.Device) []groups.Device {
	seen := map[string]bool{}
	out := make([]groups.Device, 0, len(in))
	for _, d := range in {
		d.IP = strings.TrimSpace(d.IP)
		d.MAC = strings.ToLower(strings.TrimSpace(d.MAC))
		d.Name = strings.TrimSpace(d.Name)
		key := d.IP + "|" + d.MAC + "|" + d.Name
		if key == "||" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, d)
	}
	return out
}
