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
	"reflect"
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
	"github.com/GitterBois/runhooks/internal/rules"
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
	ManagedRules   []string          `json:"managed_rules,omitempty"`   // 同步导入过的自定义规则 id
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
	// [v1.7.2.38] 双向同步: 组 rules.json 的自定义规则定义导入规则库
	RulesUpserted []string `json:"rules_upserted"`
	RulesRemoved  []string `json:"rules_removed"`
	Warnings      []string `json:"warnings"`
}

// Service 是需求组 Git 同步服务(串行执行, 配置与账本原子落盘)。
type Service struct {
	mu       sync.Mutex
	dir      string // <dataDir>/git-sync
	cfgPath  string
	repoDir  string // <dataDir>/git-sync/repo 最近一次检出目录
	groups   *groups.Store
	gallery  *script.Gallery
	rules    *rules.Chain
	onScript func()
	onRules  func()
	log      *slog.Logger
	cfg      Config
}

// NewService 创建服务并加载已有配置(没有配置文件时用默认值)。
// chain / onRulesChange 为nil时跳过规则双向同步(兼容旧调用与单测)。
func NewService(dataDir string, gs *groups.Store, gallery *script.Gallery, chain *rules.Chain, onScriptChange func(), onRulesChange func(), log *slog.Logger) (*Service, error) {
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
		rules:    chain,
		onScript: onScriptChange,
		onRules:  onRulesChange,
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
	folder   string
	meta     repoGroupMeta
	scripts  []repoScript
	ruleDefs []rules.Rule // rules.json: 该组自定义规则定义(双向同步导入规则库)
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
		// [v1.7.2.39] 一一对应口径: 每条自定义规则 = 一个 <规则id>.json 文件,
		// 每个已选脚本 = 一个 <脚本名>.js 文件(不汇总、不拆分)。兼容旧版 rules.json。
		var ruleDefs []rules.Rule
		if rb, err := os.ReadFile(filepath.Join(dir, "rules.json")); err == nil {
			var doc struct {
				Rules []rules.Rule `json:"rules"`
			}
			if err := json.Unmarshal(rb, &doc); err != nil {
				return nil, nil, fmt.Errorf("%s/rules.json 解析失败: %w", folder, err)
			}
			ruleDefs = append(ruleDefs, doc.Rules...)
		} else if !os.IsNotExist(err) {
			return nil, nil, err
		}
		var ruleFiles []string
		for _, se := range sub {
			if se.IsDir() || se.Name() == "group.json" || se.Name() == "rules.json" || strings.HasPrefix(se.Name(), ".") {
				continue
			}
			if !strings.HasSuffix(strings.ToLower(se.Name()), ".json") {
				continue
			}
			ruleFiles = append(ruleFiles, se.Name())
		}
		sort.Strings(ruleFiles)
		for _, rf := range ruleFiles {
			rb, err := os.ReadFile(filepath.Join(dir, rf))
			if err != nil {
				return nil, nil, err
			}
			var rd rules.Rule
			if err := json.Unmarshal(rb, &rd); err != nil {
				return nil, nil, fmt.Errorf("%s/%s 解析失败: %w", folder, rf, err)
			}
			if strings.TrimSpace(rd.ID) == "" {
				rd.ID = strings.TrimSuffix(rf, filepath.Ext(rf))
			}
			ruleDefs = append(ruleDefs, rd)
		}
		out = append(out, repoGroup{folder: folder, meta: meta, scripts: scripts, ruleDefs: ruleDefs})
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
		RulesUpserted:  []string{},
		RulesRemoved:   []string{},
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
	managedRules := map[string]bool{}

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
		// [v1.7.2.38] 双向同步: 先把该组 rules.json 的自定义规则定义导入规则库,
		// 再更新组(组的勾选激活 SetActiveRules 才找得到规则定义)。
		if s.rules != nil && len(rg.ruleDefs) == 0 {
			if allowedRuleIDList(rg) != "" {
				res.Warnings = append(res.Warnings, fmt.Sprintf("%s/ 缺少 <规则id>.json 定义文件: 该组声明了自定义规则但无定义文件，规则库保持现状", rg.folder))
			}
		}
		if s.rules != nil && len(rg.ruleDefs) > 0 {
			var defs []rules.Rule
			for _, rd := range rg.ruleDefs {
				rid := strings.TrimSpace(rd.ID)
				if rid == "" || strings.TrimSpace(string(rd.Type)) == "" {
					res.Warnings = append(res.Warnings, fmt.Sprintf("%s/rules.json: 规则缺少 id 或 type，已跳过", rg.folder))
					continue
				}
				if strings.HasPrefix(rid, "sub-") {
					res.Warnings = append(res.Warnings, fmt.Sprintf("%s/rules.json: %s 属于订阅规则命名空间，已跳过", rg.folder, rid))
					continue
				}
				if !allowedRuleID(rg, rid) {
					res.Warnings = append(res.Warnings, fmt.Sprintf("%s/rules.json: %s 未登记为本组自定义规则(custom_rule_ids)，已跳过", rg.folder, rid))
					continue
				}
				if owner := groups.RuleOwner(s.groups.List(), rid); owner != "" && owner != id {
					res.Warnings = append(res.Warnings, fmt.Sprintf("%s/rules.json: %s 已归属其它需求组(%s)，跳过覆盖", rg.folder, rid, owner))
					continue
				}
				if existing, found := findRule(s.rules.List(), rid); found {
					// 未归属本组的既有规则(含 builtin/公共规则): 不覆盖, 避免公共库被改写
					if owner := groups.RuleOwner(s.groups.List(), rid); owner == "" && !ruleEqualUpToEnabled(existing, rd) {
						res.Warnings = append(res.Warnings, fmt.Sprintf("%s/rules.json: %s 已存在于规则库且未归属本组，跳过覆盖", rg.folder, rid))
						continue
					}
					if ruleEqualUpToEnabled(existing, rd) {
						managedRules[rid] = true
						continue
					}
				}
				rd.ID = rid
				rd.Enabled = false // 激活统一由需求组勾选(SetActiveRules)管理
				defs = append(defs, rd)
				managedRules[rid] = true
			}
			if len(defs) > 0 {
				if _, _, err := s.rules.UpsertRules(defs); err != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("%s: 规则定义导入失败: %v", rg.folder, err))
				} else {
					for _, rd := range defs {
						res.RulesUpserted = append(res.RulesUpserted, rd.ID)
					}
				}
			}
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

	// [v1.7.2.38] rules.json 里删除的自定义规则: 不再被任何需求组归属才从规则库移除
	keptRuleIDs := map[string]bool{}
	for rid := range managedRules {
		keptRuleIDs[rid] = true
	}
	for _, rid := range cfg.ManagedRules {
		if keptRuleIDs[rid] {
			continue
		}
		if groups.RuleOwner(s.groups.List(), rid) != "" {
			keptRuleIDs[rid] = true
			continue
		}
		if s.rules != nil {
			cur := s.rules.List()
			kept := cur[:0]
			removedFlag := false
			for _, rr := range cur {
				if rr.ID == rid {
					removedFlag = true
					continue
				}
				kept = append(kept, rr)
			}
			if removedFlag {
				if err := s.rules.Save(kept); err != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("删除规则 %s 失败: %v", rid, err))
					continue
				}
				res.RulesRemoved = append(res.RulesRemoved, rid)
			}
		}
	}
	if s.onRules != nil && (len(res.RulesUpserted) > 0 || len(res.RulesRemoved) > 0) {
		s.onRules()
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
	s.cfg.ManagedRules = sortedKeys(keptRuleIDs)
	if err := s.persistLocked(); err != nil {
		return res, fmt.Errorf("保存同步状态失败: %w", err)
	}
	s.log.Info("group git sync done",
		"commit", commit, "added", len(res.GroupsAdded), "updated", len(res.GroupsUpdated),
		"removed", len(res.GroupsRemoved), "scripts_written", len(res.ScriptsWritten),
		"scripts_removed", len(res.ScriptsRemoved), "warnings", len(res.Warnings),
		"rules_upserted", len(res.RulesUpserted), "rules_removed", len(res.RulesRemoved))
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

// [v1.7.2.38] allowedRuleID 判断 rules.json 里的规则 id 是否已登记为本组自定义规则
// (custom_rule_ids 显式登记 ∪ 旧版 grp- 前缀兜底)。
func allowedRuleID(rg repoGroup, id string) bool {
	for _, x := range rg.meta.CustomRuleIDs {
		if strings.TrimSpace(x) == id {
			return true
		}
	}
	for _, x := range rg.meta.RuleIDs {
		if strings.TrimSpace(x) == id && strings.HasPrefix(x, "grp-") {
			return true
		}
	}
	return false
}

func findRule(list []rules.Rule, id string) (rules.Rule, bool) {
	for _, r := range list {
		if r.ID == id {
			return r, true
		}
	}
	return rules.Rule{}, false
}

// ruleEqualUpToEnabled 比较两份规则定义是否一致(忽略 Enabled —— 激活状态由
// 需求组勾选统一管理, 不参与"内容是否变化"判定)。
func ruleEqualUpToEnabled(a, b rules.Rule) bool {
	a.Enabled = false
	b.Enabled = false
	return reflect.DeepEqual(a, b)
}

// allowedRuleIDList 返回该组登记的自定义规则 id 列表(custom_rule_ids ∪ grp- 前缀
// rule_ids), 逗号连接; 无登记返回空串。
func allowedRuleIDList(rg repoGroup) string {
	ids := make([]string, 0, len(rg.meta.CustomRuleIDs))
	for _, x := range rg.meta.CustomRuleIDs {
		if v := strings.TrimSpace(x); v != "" {
			ids = append(ids, v)
		}
	}
	for _, x := range rg.meta.RuleIDs {
		if v := strings.TrimSpace(x); v != "" && strings.HasPrefix(v, "grp-") {
			ids = append(ids, v)
		}
	}
	return strings.Join(ids, ",")
}
