package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

type Subscription struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	Enabled    bool   `json:"enabled"`
	ConvertURL string `json:"convert_url"`
	UpdatedAt  string `json:"updated_at"`
	LastError  string `json:"last_error"`
	ProxyCount int    `json:"proxy_count"`
	GroupCount int    `json:"group_count"`
	RuleCount  int    `json:"rule_count"`
	// [v1.0.34.13] 上次成功应用时的订阅内容指纹: 内容没变就不重写配置、
	// 不重载内核(每次全量重写都要把整份 6MB 配置序列化一遍)。
	ContentHash string `json:"content_hash,omitempty"`
}

type Settings struct {
	AutoUpdateMinutes int    `json:"auto_update_minutes"`
	ConvertURL        string `json:"convert_url"`
	Dashboard         string `json:"dashboard"`
	UserAgent         string `json:"user_agent"`
}

func defaultSettings() Settings {
	return Settings{AutoUpdateMinutes: 720, Dashboard: "metacubexd", UserAgent: "clash-verge/v1.7.0"}
}

type Store struct {
	subsPath     string
	settingsPath string
	mu           sync.Mutex
	Subs         []Subscription
	Settings     Settings
	lastAutoRun  time.Time
}

func NewStore(subsPath, settingsPath string) *Store {
	return &Store{subsPath: subsPath, settingsPath: settingsPath, Settings: defaultSettings()}
}

func writeJSONAtomic(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *Store) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b, err := os.ReadFile(s.subsPath); err == nil {
		if json.Unmarshal(b, &s.Subs) != nil {
			s.Subs = []Subscription{}
		}
	} else {
		s.Subs = []Subscription{}
	}
	if b, err := os.ReadFile(s.settingsPath); err == nil {
		var st Settings
		if json.Unmarshal(b, &st) == nil {
			s.Settings = st
		}
	}
	if s.Settings.AutoUpdateMinutes <= 0 {
		s.Settings.AutoUpdateMinutes = 720
	}
	if s.Settings.UserAgent == "" {
		s.Settings.UserAgent = "clash-verge/v1.7.0"
	}
	if s.Settings.Dashboard != "metacubexd" {
		s.Settings.Dashboard = "metacubexd"
	}
	return nil
}

func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked()
}

func (s *Store) saveLocked() error {
	if err := writeJSONAtomic(s.subsPath, s.Subs); err != nil {
		return err
	}
	return writeJSONAtomic(s.settingsPath, s.Settings)
}

func (s *Store) Snapshot() ([]Subscription, Settings) {
	s.mu.Lock()
	defer s.mu.Unlock()
	subs := append([]Subscription{}, s.Subs...)
	return subs, s.Settings
}

func (s *Store) Add(sub Subscription) (Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.ID == "" {
		sub.ID = fmt.Sprintf("sub%d", time.Now().UnixNano())
	}
	if sub.UpdatedAt == "" {
		sub.UpdatedAt = time.Now().Format(time.RFC3339)
	}
	s.Subs = append(s.Subs, sub)
	return sub, s.saveLocked()
}

func (s *Store) Replace(sub Subscription) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.Subs {
		if s.Subs[i].ID == sub.ID {
			s.Subs[i] = sub
			return s.saveLocked()
		}
	}
	return fmt.Errorf("订阅不存在: %s", sub.ID)
}

func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.Subs[:0]
	found := false
	for _, v := range s.Subs {
		if v.ID == id {
			found = true
			continue
		}
		out = append(out, v)
	}
	if !found {
		return fmt.Errorf("订阅不存在: %s", id)
	}
	s.Subs = out
	return s.saveLocked()
}

func (s *Store) Get(id string) (Subscription, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.Subs {
		if v.ID == id {
			return v, true
		}
	}
	return Subscription{}, false
}

func (s *Store) setResult(id string, errMsg string, proxies, groups, rules int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.Subs {
		if s.Subs[i].ID == id {
			s.Subs[i].UpdatedAt = time.Now().Format(time.RFC3339)
			s.Subs[i].LastError = errMsg
			s.Subs[i].ProxyCount = proxies
			s.Subs[i].GroupCount = groups
			s.Subs[i].RuleCount = rules
			break
		}
	}
	_ = s.saveLocked()
}

// fetchSubscription 下载订阅源并解析成 YAML map。
// 支持: 直接 YAML / base64 包裹的 YAML; 纯分享链接需要订阅转换模板。
// [v1.0.34.13] 额外返回订阅原始文本: 调用方据此算内容指纹, 判断内容是否变化。
func fetchSubscription(sub Subscription, st Settings) (map[string]any, string, error) {
	target := sub.URL
	tpl := sub.ConvertURL
	if tpl == "" {
		tpl = st.ConvertURL
	}
	if tpl != "" {
		target = strings.ReplaceAll(tpl, "{url}", url.QueryEscape(sub.URL))
	}
	if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		return nil, "", fmt.Errorf("订阅地址必须以 http 或 https 开头")
	}
	cl := &http.Client{Timeout: 30 * time.Second}
	req, err := http.NewRequest("GET", target, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", st.UserAgent)
	req.Header.Set("Accept", "*/*")
	resp, err := cl.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("下载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("订阅源返回 HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, "", err
	}
	text := strings.TrimSpace(string(raw))
	// 常见机场订阅是 base64 包裹的 YAML 或分享链接
	if !strings.Contains(text, "proxies:") && !strings.Contains(text, "proxy-groups:") {
		if dec, e := base64.StdEncoding.DecodeString(strings.ReplaceAll(strings.ReplaceAll(text, "\n", ""), "\r", "")); e == nil {
			d := strings.TrimSpace(string(dec))
			if strings.Contains(d, "proxies:") || strings.Contains(d, "proxy-groups:") {
				text = d
			} else if strings.Contains(d, "://") {
				return nil, "", fmt.Errorf("订阅内容是分享链接(非 Clash YAML), 请在订阅里填订阅转换模板")
			}
		}
	}
	if !strings.Contains(text, "proxies:") && !strings.Contains(text, "proxy-groups:") {
		return nil, "", fmt.Errorf("订阅内容不是 Clash YAML(缺 proxies 或 proxy-groups), 需要订阅转换服务")
	}
	var m map[string]any
	if err := yaml.Unmarshal([]byte(text), &m); err != nil {
		return nil, "", fmt.Errorf("订阅 YAML 解析失败: %w", err)
	}
	if m == nil {
		return nil, "", fmt.Errorf("订阅内容为空")
	}
	return m, text, nil
}

// mergeConfig 把订阅的节点/组/规则基线并入本地配置, 保留本地端口/DNS/内核等设置。
// [v1.0.24] rules 不再由订阅直接覆盖: 返回订阅原始规则供调用方存 sub-rules.json,
// config.yaml.rules = custom(置顶) ++ sub。自定义规则因此跨订阅更新保留。
func mergeConfig(baseText string, sub map[string]any, custom []string) (string, []string, map[string]int, error) {
	var base map[string]any
	if err := yaml.Unmarshal([]byte(baseText), &base); err != nil || base == nil {
		base = map[string]any{}
	}
	// [v1.0.34.18] 订阅合并保留本地监听项: 强制收敛到 lan1 IP, 绝不写回 0.0.0.0。
	enforceLanBindYAML(base, lanBindIP())
	carry := []string{"proxies", "proxy-groups", "rule-providers", "proxy-providers", "sub-rules"}
	for _, k := range carry {
		if v, ok := sub[k]; ok {
			base[k] = v
		}
	}
	// 本地控制项绝不从订阅覆盖
	if _, ok := base["external-controller"]; !ok {
		base["external-controller"] = "127.0.0.1:9090"
	}
	proxies := toAnySlice(base["proxies"])
	names := []any{}
	for _, p := range proxies {
		if pm, ok := p.(map[string]any); ok {
			if n, ok := pm["name"].(string); ok {
				names = append(names, n)
			}
		}
	}
	if _, ok := base["proxy-groups"]; !ok || len(toAnySlice(base["proxy-groups"])) == 0 {
		base["proxy-groups"] = []any{map[string]any{"name": "PROXY", "type": "select", "proxies": names}}
	}
	subRules := ruleLines(sub["rules"])
	if len(subRules) == 0 && len(names) > 0 {
		subRules = []string{"MATCH,PROXY"}
	}
	if len(subRules) == 0 {
		subRules = []string{"MATCH,DIRECT"}
	}
	merged := []any{}
	for _, r := range custom {
		merged = append(merged, r)
	}
	for _, r := range subRules {
		merged = append(merged, r)
	}
	base["rules"] = merged
	out, err := yaml.Marshal(base)
	if err != nil {
		return "", nil, nil, err
	}
	counts := map[string]int{
		"proxies": len(toAnySlice(base["proxies"])),
		"groups":  len(toAnySlice(base["proxy-groups"])),
		"rules":   len(merged),
	}
	return string(out), subRules, counts, nil
}

func toAnySlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

// UpdateSubscription 下载 -> 合并 -> 内核 -t 校验 -> 落盘 -> 热重载。
func (a *App) UpdateSubscription(id string) (map[string]any, error) {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	sub, ok := a.Store.Get(id)
	if !ok {
		return nil, fmt.Errorf("订阅不存在: %s", id)
	}
	_, st := a.Store.Snapshot()
	remote, raw, err := fetchSubscription(sub, st)
	if err != nil {
		a.Store.setResult(id, err.Error(), 0, 0, 0)
		return map[string]any{"id": id, "ok": false, "error": err.Error()}, err
	}
	// [v1.0.34.13] 订阅内容没变 → 不重写配置、不重载内核。
	// 全量重写要把 6MB/10 万条规则的配置整份序列化一遍, 再让 mihomo 整体重载,
	// 是这个插件最大的内存尖峰; 内容没变时这一步纯属自伤。
	hash := sha256Hex(raw)
	if sub.ContentHash != "" && sub.ContentHash == hash {
		a.Log.Printf("订阅[%s] 内容未变化, 跳过重写与重载 (%s)", sub.Name, memWatermark())
		a.Store.setContentHash(id, hash)
		a.Store.setResult(id, "", sub.ProxyCount, sub.GroupCount, sub.RuleCount)
		return map[string]any{"id": id, "ok": true, "name": sub.Name, "unchanged": true,
			"proxies": sub.ProxyCount, "groups": sub.GroupCount, "rules": sub.RuleCount}, nil
	}
	baseText, err := os.ReadFile(a.Core.ConfigPath)
	if err != nil {
		return nil, err
	}
	merged, subRules, counts, err := mergeConfig(string(baseText), remote, a.loadCustomRules())
	if err != nil {
		a.Store.setResult(id, err.Error(), 0, 0, 0)
		return map[string]any{"id": id, "ok": false, "error": err.Error()}, err
	}
	// 合并结果与现有配置完全一致 → 同样不必写盘/重载。
	if merged == string(baseText) {
		a.Log.Printf("订阅[%s] 合并结果与当前配置一致, 跳过写盘与重载", sub.Name)
		a.Store.setContentHash(id, hash)
		a.Store.setResult(id, "", counts["proxies"], counts["groups"], counts["rules"])
		return map[string]any{"id": id, "ok": true, "name": sub.Name, "unchanged": true,
			"proxies": counts["proxies"], "groups": counts["groups"], "rules": counts["rules"]}, nil
	}
	if err := a.Core.SaveConfig(merged, true); err != nil {
		a.Store.setResult(id, err.Error(), 0, 0, 0)
		return map[string]any{"id": id, "ok": false, "error": err.Error()}, err
	}
	a.Store.setContentHash(id, hash)
	// 订阅原始规则落基线, 下次订阅更新/自定义规则保存都据此重建。
	if err := a.saveSubRules(subRules); err != nil {
		a.Log.Printf("saveSubRules: %v", err)
	}
	a.Store.setResult(id, "", counts["proxies"], counts["groups"], counts["rules"])
	// v1.0.17: 有节点了就按 OpenWrt OpenClash 的做法重建引流，否则面板切
	// rule/global/direct 都改变不了实际路径（真机 rules_active=0 的实测）。
	// [v1.0.34.13] ensureDNSDefaults 现在会回报是否真的改过配置; 改过就得重载,
	// 否则刚写进去的 dns/tun 默认项要等到下次重载才生效。
	if a.ensureDNSDefaults() {
		if err := a.Core.Reload(); err != nil {
			a.Log.Printf("dns defaults reload: %v", err)
		}
	}
	go a.syncTrafficTakeover(tunEnabledFromConfig(a.DataDir))
	// 首次导入可用节点后自动完成自身代理引导，不再要求用户再点一次。
	go a.ensureSelfProxy()
	return map[string]any{"id": id, "ok": true, "name": sub.Name, "proxies": counts["proxies"], "groups": counts["groups"], "rules": counts["rules"]}, nil
}

func (a *App) UpdateAll() map[string]any {
	subs, _ := a.Store.Snapshot()
	res := map[string]any{"total": len(subs), "results": []any{}}
	list := []any{}
	for _, s := range subs {
		if !s.Enabled {
			continue
		}
		r, err := a.UpdateSubscription(s.ID)
		if err != nil {
			list = append(list, map[string]any{"id": s.ID, "name": s.Name, "ok": false, "error": err.Error()})
		} else {
			list = append(list, r)
		}
	}
	res["results"] = list
	a.Log.Printf("订阅全量更新完成: %d 条", len(list))
	return res
}

func (a *App) autoUpdateLoop() {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for range tick.C {
		_, st := a.Store.Snapshot()
		if st.AutoUpdateMinutes <= 0 {
			continue
		}
		a.Store.mu.Lock()
		last := a.Store.lastAutoRun
		a.Store.mu.Unlock()
		due := time.Since(last) >= time.Duration(st.AutoUpdateMinutes)*time.Minute
		if due {
			a.Store.markAutoRun(time.Now())
		}
		if !due {
			continue
		}
		subs, _ := a.Store.Snapshot()
		if len(subs) == 0 {
			continue
		}
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("auto update panic: %v", r)
				}
			}()
			a.UpdateAll()
		}()
	}
}

// ensureDir 仅用于备份/恢复的路径检查
func safeDataFile(dir, name string) (string, error) {
	clean := filepath.Base(name)
	if clean != name || clean == "." || clean == ".." {
		return "", fmt.Errorf("非法文件名: %s", name)
	}
	return filepath.Join(dir, clean), nil
}

// ---------------------------------------------------------------- 自动更新节流 [v1.0.34.13]

// autoRunPath 是「上次自动更新」时间的落盘位置(与 subscriptions.json 同目录)。
func (s *Store) autoRunPath() string {
	return filepath.Join(filepath.Dir(s.settingsPath), "last_auto_run")
}

// initAutoRun 启动时恢复上次自动更新时间; 没有记录就以「现在」为起点。
// 之前 lastAutoRun 只在内存里, 引擎每次重启都归零 → 启动后 60 秒必定触发
// 一次全量订阅更新(重拉 + 重写 6MB 配置 + 重载内核), 正是真机被杀的时间窗。
func (s *Store) initAutoRun() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b, err := os.ReadFile(s.autoRunPath()); err == nil {
		if ts, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil {
			s.lastAutoRun = time.Unix(ts, 0)
			return
		}
	}
	s.lastAutoRun = time.Now()
	_ = os.WriteFile(s.autoRunPath(), []byte(strconv.FormatInt(s.lastAutoRun.Unix(), 10)), 0o644)
}

// markAutoRun 记录本次自动更新的时间点(落盘, 重启后不再立刻触发)。
func (s *Store) markAutoRun(t time.Time) {
	s.mu.Lock()
	s.lastAutoRun = t
	s.mu.Unlock()
	_ = os.WriteFile(s.autoRunPath(), []byte(strconv.FormatInt(t.Unix(), 10)), 0o644)
}

// setContentHash 记录订阅内容指纹(内容没变则跳过重写与重载)。
func (s *Store) setContentHash(id, hash string) {
	s.mu.Lock()
	found := false
	for i := range s.Subs {
		if s.Subs[i].ID == id {
			s.Subs[i].ContentHash = hash
			found = true
			break
		}
	}
	s.mu.Unlock()
	if found {
		_ = s.Save()
	}
}

// sha256Hex 订阅内容指纹。
func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
