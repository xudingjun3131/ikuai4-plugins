package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	userPageURL = "https://tvbox.clbug.com/user.php"
	iptvPageURL = "https://iptv.clbug.com/"

	vodFetchLimit  = 4 << 20
	liveFetchLimit = 3 << 20
	pageFetchLimit = 4 << 20
	maxChildTotal  = 400
	probeWorkers   = 16
	probeTimeout   = 12 * time.Second
)

// Source 是目录中的一个点播/直播来源。
type Source struct {
	ID          string `json:"id"`
	Kind        string `json:"kind,omitempty"` // vod | live | ""
	Name        string `json:"name"`
	URL         string `json:"url"`
	Origin      string `json:"origin"`
	Group       string `json:"group"`
	Status      string `json:"status"` // ok | fail | unknown
	Error       string `json:"error,omitempty"`
	Sites       int    `json:"sites,omitempty"`
	Channels    int    `json:"channels,omitempty"`
	RepoCount   int    `json:"repoCount,omitempty"`
	ParentID    string `json:"parentId,omitempty"`
	LatencyMs   int64  `json:"latencyMs,omitempty"`
	LastChecked int64  `json:"lastChecked,omitempty"`

	children []repoChild // 仅内存使用：多仓展开后的子源列表
}

type State struct {
	ActiveVod         string `json:"activeVod"`
	ActiveLive        string `json:"activeLive"`
	RefreshHours      int    `json:"refreshHours"`
	AutoRefresh       bool   `json:"autoRefresh"`
	LastRefresh       int64  `json:"lastRefresh"`
	LastRefreshResult string `json:"lastRefreshResult,omitempty"`
}

type Progress struct {
	Stage     string `json:"stage"`
	Message   string `json:"message"`
	Done      int    `json:"done"`
	Total     int    `json:"total"`
	StartedAt int64  `json:"startedAt"`
}

type catalogFile struct {
	UpdatedAt int64    `json:"updatedAt"`
	LastError string   `json:"lastError,omitempty"`
	Sources   []Source `json:"sources"`
}

type Catalog struct {
	mu          sync.RWMutex
	dataDir     string
	sources     []*Source
	index       map[string]*Source
	state       State
	refreshing  bool
	progress    Progress
	lastErr     string
	lastUpdated int64
	onChange    func() // 目录/生效源变化回调（清缓存）
}

func newID(prefix, s string) string {
	h := sha1.Sum([]byte(s))
	return prefix + hex.EncodeToString(h[:])[:9]
}

func defaultState() State {
	return State{RefreshHours: 12, AutoRefresh: true}
}

func NewCatalog(dataDir string, onChange func()) (*Catalog, error) {
	c := &Catalog{dataDir: dataDir, index: map[string]*Source{}, state: defaultState(), onChange: onChange}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	if err := c.loadState(); err != nil {
		return nil, err
	}
	if err := c.loadSources(); err != nil {
		return nil, err
	}
	c.rebuildIndexLocked()
	// 已有种子目录（带检测结果）时，首次启动即可先定下默认生效源，
	// 不必等第一轮刷新跑完入口才有内容；刷新完成后仍会按最新结果兜底校正。
	if c.state.ActiveVod == "" || c.index[c.state.ActiveVod] == nil {
		if p := pickVod(c.sources); p != nil {
			c.state.ActiveVod = p.ID
		}
	}
	if c.state.ActiveLive == "" || c.index[c.state.ActiveLive] == nil {
		if p := pickLive(c.sources); p != nil {
			c.state.ActiveLive = p.ID
		}
	}
	return c, nil
}

func (c *Catalog) loadState() error {
	b, err := os.ReadFile(filepath.Join(c.dataDir, "state.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return nil // 损坏则用默认值，不阻止启动
	}
	if st.RefreshHours < 1 || st.RefreshHours > 168 {
		st.RefreshHours = 12
	}
	c.state = st
	return nil
}

func (c *Catalog) loadSources() error {
	b, err := os.ReadFile(filepath.Join(c.dataDir, "sources.json"))
	if err == nil {
		var cf catalogFile
		if jerr := json.Unmarshal(b, &cf); jerr == nil && len(cf.Sources) > 0 {
			c.sources = make([]*Source, 0, len(cf.Sources))
			for i := range cf.Sources {
				s := cf.Sources[i]
				if s.ID == "" {
					s.ID = newID("s", s.URL)
				}
				if s.Status == "" {
					s.Status = "unknown"
				}
				c.sources = append(c.sources, &s)
			}
			c.lastUpdated = cf.UpdatedAt
			return nil
		}
	}
	// 回退到内嵌种子目录
	if len(seedData) > 0 {
		var cf catalogFile
		if jerr := json.Unmarshal(seedData, &cf); jerr == nil {
			for i := range cf.Sources {
				s := cf.Sources[i]
				if s.ID == "" {
					s.ID = newID("s", s.URL)
				}
				if s.Status == "" {
					s.Status = "unknown"
				}
				c.sources = append(c.sources, &s)
			}
		}
	}
	return nil
}

func (c *Catalog) rebuildIndexLocked() {
	c.index = make(map[string]*Source, len(c.sources))
	for _, s := range c.sources {
		c.index[s.ID] = s
	}
}

func (c *Catalog) saveLocked() {
	cf := catalogFile{UpdatedAt: c.lastUpdated, LastError: c.lastErr, Sources: make([]Source, 0, len(c.sources))}
	for _, s := range c.sources {
		cf.Sources = append(cf.Sources, *s)
	}
	b, err := json.MarshalIndent(cf, "", " ")
	if err != nil {
		return
	}
	writeFileAtomic(filepath.Join(c.dataDir, "sources.json"), b)
}

func (c *Catalog) saveStateLocked() {
	b, err := json.MarshalIndent(c.state, "", " ")
	if err != nil {
		return
	}
	writeFileAtomic(filepath.Join(c.dataDir, "state.json"), b)
}

func writeFileAtomic(path string, data []byte) {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

// ---------------- 快照读取 ----------------

type Snapshot struct {
	State       State
	Sources     []Source
	Refreshing  bool
	Progress    Progress
	LastUpdated int64
	LastErr     string
}

func (c *Catalog) Snapshot() Snapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := Snapshot{State: c.state, Refreshing: c.refreshing, Progress: c.progress, LastUpdated: c.lastUpdated, LastErr: c.lastErr}
	out.Sources = make([]Source, 0, len(c.sources))
	for _, s := range c.sources {
		out.Sources = append(out.Sources, *s)
	}
	return out
}

func (c *Catalog) Active(kind string) *Source {
	c.mu.RLock()
	defer c.mu.RUnlock()
	id := c.state.ActiveVod
	if kind == "live" {
		id = c.state.ActiveLive
	}
	if s, ok := c.index[id]; ok {
		cp := *s
		return &cp
	}
	return nil
}

func (c *Catalog) State() State {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.state
}

func (c *Catalog) SetActive(kind, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.index[id]
	if !ok {
		return errors.New("源不存在")
	}
	if s.Kind != kind {
		return errors.New("源类型不匹配")
	}
	if s.Status != "ok" {
		return errors.New("该源当前检测不可用，不能设为生效源")
	}
	if kind == "vod" && s.Sites <= 0 {
		if s.RepoCount > 0 {
			return errors.New("这是多仓入口，请选择其下的具体子源")
		}
		return errors.New("该点播源不含可用站点")
	}
	if kind == "live" && s.Channels <= 0 {
		return errors.New("该直播源不含频道")
	}
	if kind == "vod" {
		c.state.ActiveVod = id
	} else {
		c.state.ActiveLive = id
	}
	c.saveStateLocked()
	if c.onChange != nil {
		c.onChange()
	}
	return nil
}

func (c *Catalog) SetSettings(refreshHours int, auto bool) error {
	if refreshHours < 1 || refreshHours > 168 {
		return errors.New("刷新间隔必须在 1~168 小时之间")
	}
	c.mu.Lock()
	c.state.RefreshHours = refreshHours
	c.state.AutoRefresh = auto
	c.saveStateLocked()
	c.mu.Unlock()
	return nil
}

func (c *Catalog) RefreshDue(now time.Time) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.refreshing || !c.state.AutoRefresh {
		return false
	}
	if c.state.LastRefresh == 0 || len(c.sources) == 0 {
		return true
	}
	hours := c.state.RefreshHours
	if hours < 1 {
		hours = 12
	}
	return now.Sub(time.Unix(c.state.LastRefresh, 0)) >= time.Duration(hours)*time.Hour
}

// ---------------- 刷新流程 ----------------

func (c *Catalog) StartRefresh() bool {
	c.mu.Lock()
	if c.refreshing {
		c.mu.Unlock()
		return false
	}
	c.refreshing = true
	c.progress = Progress{Stage: "fetch-pages", Message: "抓取来源页面", StartedAt: time.Now().Unix()}
	c.mu.Unlock()
	go c.doRefresh()
	return true
}

// RefreshBlocking 触发刷新并等待完成（用于 -refresh-once 与测试）。
func (c *Catalog) RefreshBlocking() {
	if !c.StartRefresh() {
		for i := 0; i < 600; i++ {
			c.mu.RLock()
			busy := c.refreshing
			c.mu.RUnlock()
			if !busy {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		return
	}
	for i := 0; i < 1800; i++ {
		c.mu.RLock()
		busy := c.refreshing
		c.mu.RUnlock()
		if !busy {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (c *Catalog) setProgress(stage, msg string, done, total int) {
	c.mu.Lock()
	c.progress.Stage = stage
	c.progress.Message = msg
	c.progress.Done = done
	c.progress.Total = total
	c.mu.Unlock()
}

type pageOutcome struct {
	cands []Candidate
	err   error
}

func fetchPageCandidates(ctx context.Context, pageURL string, parser func(string) []Candidate) pageOutcome {
	res, err := fetchURL(ctx, pageURL, pageFetchLimit)
	if err != nil {
		return pageOutcome{err: err}
	}
	cands := parser(string(res.Body))
	if len(cands) == 0 {
		return pageOutcome{err: errors.New("页面未解析出任何地址")}
	}
	return pageOutcome{cands: cands}
}

func (c *Catalog) doRefresh() {
	defer func() {
		c.mu.Lock()
		c.refreshing = false
		c.progress.Stage = "done"
		c.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()

	c.setProgress("fetch-pages", "抓取 tvbox.clbug.com / iptv.clbug.com 页面", 0, 2)

	var userRes, iptvRes pageOutcome
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); userRes = fetchPageCandidates(ctx, userPageURL, parseUserPage) }()
	go func() { defer wg.Done(); iptvRes = fetchPageCandidates(ctx, iptvPageURL, parseIPTVPage) }()
	wg.Wait()

	var errNotes []string
	prev := c.Snapshot()

	fallback := func(origin string) []Candidate {
		var out []Candidate
		for _, s := range prev.Sources {
			if s.Origin == origin && s.ParentID == "" {
				out = append(out, Candidate{Name: s.Name, URL: s.URL, Origin: s.Origin, Group: s.Group})
			}
		}
		if len(out) > 0 {
			return out
		}
		return seedCandidatesForOrigin(origin)
	}

	userCands := userRes.cands
	if userRes.err != nil {
		errNotes = append(errNotes, "tvbox.clbug.com 页面抓取失败: "+userRes.err.Error())
		userCands = fallback("user.php")
	}
	iptvCands := iptvRes.cands
	if iptvRes.err != nil {
		errNotes = append(errNotes, "iptv.clbug.com 页面抓取失败: "+iptvRes.err.Error())
		iptvCands = fallback("iptv.clbug.com")
	}

	// 合并去重，保留 user.php 在前
	var cands []Candidate
	seen := map[string]bool{}
	for _, list := range [][]Candidate{userCands, iptvCands} {
		for _, cd := range list {
			if cd.URL == "" || seen[cd.URL] {
				continue
			}
			seen[cd.URL] = true
			cands = append(cands, cd)
		}
	}
	// 已生效的源即使在页面上消失也保留（不让当前配置突然失效）
	for _, s := range prev.Sources {
		if (s.ID == prev.State.ActiveVod && s.Kind == "vod") || (s.ID == prev.State.ActiveLive && s.Kind == "live") {
			if s.ParentID == "" && !seen[s.URL] {
				seen[s.URL] = true
				cands = append(cands, Candidate{Name: s.Name, URL: s.URL, Origin: s.Origin, Group: s.Group})
			}
		}
	}

	level0 := c.probeAll(ctx, cands, prev.Sources, 0, len(cands))

	// 多仓子源展开
	type childTask struct {
		parent *Source
		child  repoChild
		order  int
	}
	var tasks []childTask
	childSeen := map[string]bool{}
	for i, s := range level0 {
		if s.RepoCount > 0 && len(s.children) > 0 {
			for j, ch := range s.children {
				if childSeen[ch.URL] || seen[ch.URL] {
					continue
				}
				if len(tasks) >= maxChildTotal {
					break
				}
				childSeen[ch.URL] = true
				tasks = append(tasks, childTask{parent: s, child: ch, order: i*100 + j + 1})
			}
		}
	}
	totalProbe := len(cands) + len(tasks)
	var children []*Source
	if len(tasks) > 0 {
		c.setProgress("probe-children", fmt.Sprintf("检测多仓子源（%d 个）", len(tasks)), len(cands), totalProbe)
		childCands := make([]Candidate, 0, len(tasks))
		for _, t := range tasks {
			childCands = append(childCands, Candidate{
				Name:     t.parent.Name + " / " + t.child.Name,
				URL:      t.child.URL,
				Origin:   t.parent.Origin,
				Group:    t.parent.Group,
				ParentID: t.parent.ID,
			})
		}
		children = c.probeChildren(ctx, childCands, prev.Sources, len(cands), totalProbe)
	}

	// 组装最终目录：父源后紧跟其子源
	byParent := map[string][]*Source{}
	for _, ch := range children {
		byParent[ch.ParentID] = append(byParent[ch.ParentID], ch)
	}
	final := make([]*Source, 0, len(level0)+len(children))
	for _, s := range level0 {
		final = append(final, s)
		if kids := byParent[s.ID]; len(kids) > 0 {
			final = append(final, kids...)
		}
	}
	now := time.Now()
	c.mu.Lock()
	c.sources = final
	c.rebuildIndexLocked()
	c.lastUpdated = now.Unix()
	c.lastErr = strings.Join(errNotes, "；")
	c.state.LastRefresh = now.Unix()

	// 自动兜底生效源
	var notes []string
	vd := c.index[c.state.ActiveVod]
	if vd == nil || vd.Kind != "vod" || vd.Status != "ok" || vd.Sites <= 0 {
		if p := pickVod(final); p != nil && p.ID != c.state.ActiveVod {
			c.state.ActiveVod = p.ID
			notes = append(notes, "点播源自动切换为「"+p.Name+"」")
		}
	}
	lv := c.index[c.state.ActiveLive]
	if lv == nil || lv.Kind != "live" || lv.Status != "ok" {
		if p := pickLive(final); p != nil && p.ID != c.state.ActiveLive {
			c.state.ActiveLive = p.ID
			notes = append(notes, "直播源自动切换为「"+p.Name+"」")
		}
	}
	vodOK, vodTotal, liveOK, liveTotal := 0, 0, 0, 0
	for _, s := range final {
		switch s.Kind {
		case "vod":
			vodTotal++
			if s.Status == "ok" && s.Sites > 0 {
				vodOK++
			}
		case "live":
			liveTotal++
			if s.Status == "ok" {
				liveOK++
			}
		}
	}
	summary := fmt.Sprintf("点播可用 %d/%d · 直播可用 %d/%d", vodOK, vodTotal, liveOK, liveTotal)
	if len(notes) > 0 {
		summary += "；" + strings.Join(notes, "；")
	}
	if len(errNotes) > 0 {
		summary += "；" + strings.Join(errNotes, "；")
	}
	c.state.LastRefreshResult = summary
	c.saveLocked()
	c.saveStateLocked()
	c.mu.Unlock()

	if c.onChange != nil {
		c.onChange()
	}
	if len(errNotes) > 0 {
		logf("refresh 完成（有告警）: %s", strings.Join(errNotes, "；"))
	} else {
		logf("refresh 完成: %s", summary)
	}
}

func pickVod(sources []*Source) *Source {
	var child *Source
	for _, s := range sources {
		if s.Kind != "vod" || s.Status != "ok" || s.Sites <= 0 || s.RepoCount > 0 {
			continue
		}
		if s.ParentID == "" {
			return s
		}
		if child == nil {
			child = s
		}
	}
	return child
}

func pickLive(sources []*Source) *Source {
	var first *Source
	for _, s := range sources {
		if s.Kind != "live" || s.Status != "ok" {
			continue
		}
		if first == nil {
			first = s
		}
		if strings.Contains(s.Group, "IPv4") && strings.Contains(s.Name, "央视") {
			return s
		}
	}
	return first
}

func seedCandidatesForOrigin(origin string) []Candidate {
	if len(seedData) == 0 {
		return nil
	}
	var cf catalogFile
	if err := json.Unmarshal(seedData, &cf); err != nil {
		return nil
	}
	var out []Candidate
	for _, s := range cf.Sources {
		if s.Origin == origin && s.ParentID == "" {
			out = append(out, Candidate{Name: s.Name, URL: s.URL, Origin: s.Origin, Group: s.Group})
		}
	}
	return out
}

func (c *Catalog) probeAll(ctx context.Context, cands []Candidate, prevSources []Source, baseDone, total int) []*Source {
	out := make([]*Source, len(cands))
	prevByURL := map[string]*Source{}
	for i := range prevSources {
		prevByURL[prevSources[i].URL] = &prevSources[i]
	}
	var done int64 = int64(baseDone)
	if total <= 0 {
		total = len(cands)
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, probeWorkers)
	for i, cd := range cands {
		wg.Add(1)
		go func(idx int, cd Candidate) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			s := probeOne(ctx, cd, nil)
			out[idx] = s
			n := atomic.AddInt64(&done, 1)
			c.setProgress("probe", fmt.Sprintf("检测来源 %d/%d", n, total), int(n), total)
		}(i, cd)
	}
	wg.Wait()
	for _, s := range out {
		if s != nil && s.Status == "unknown" {
			s.Status = "fail"
			s.Error = "检测超时或未返回"
		}
	}
	return out
}

func (c *Catalog) probeChildren(ctx context.Context, cands []Candidate, prevSources []Source, baseDone, total int) []*Source {
	out := make([]*Source, len(cands))
	prevByURL := map[string]*Source{}
	for i := range prevSources {
		prevByURL[prevSources[i].URL] = &prevSources[i]
	}
	var done int64 = int64(baseDone)
	var wg sync.WaitGroup
	sem := make(chan struct{}, probeWorkers)
	for i, cd := range cands {
		wg.Add(1)
		go func(idx int, cd Candidate) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			s := probeOne(ctx, cd, nil)
			out[idx] = s
			n := atomic.AddInt64(&done, 1)
			c.setProgress("probe-children", fmt.Sprintf("检测多仓子源 %d/%d", n, total), int(n), total)
		}(i, cd)
	}
	wg.Wait()
	for _, s := range out {
		if s != nil && s.Status == "unknown" {
			s.Status = "fail"
			s.Error = "检测超时或未返回"
		}
	}
	return out
}

// probeOne 抓取并分类一个来源。
func probeOne(ctx context.Context, cd Candidate, _ *Source) *Source {
	s := &Source{
		ID:       newID("s", cd.URL),
		Name:     cd.Name,
		URL:      cd.URL,
		Origin:   cd.Origin,
		Group:    cd.Group,
		ParentID: cd.ParentID,
		Status:   "unknown",
	}
	if cd.ParentID != "" {
		s.ID = newID("c", cd.ParentID+"|"+cd.URL)
	}
	limit := int64(vodFetchLimit)
	start := time.Now()
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	res, err := fetchURL(pctx, cd.URL, limit)
	lat := time.Since(start).Milliseconds()
	s.LastChecked = time.Now().Unix()
	s.LatencyMs = lat
	if err != nil {
		s.Status = "fail"
		s.Error = shortErr(err.Error())
		s.Group = normalizeGroup(s, "")
		return s
	}
	pr := classifyContent(res.Body, res.Truncated, res.FinalURL, res.ContentType)
	s.Kind = pr.Kind
	s.Status = pr.Status
	s.Error = pr.Error
	s.Sites = pr.Sites
	s.Channels = pr.Channels
	s.RepoCount = pr.RepoCount
	s.children = pr.Children
	if res.Truncated && pr.Status == "fail" {
		s.Error = shortErr("内容过大被截断: " + pr.Error)
	}
	s.Group = normalizeGroup(s, pr.Kind)
	return s
}

func normalizeGroup(s *Source, kind string) string {
	if s.Origin == "user.php" {
		switch {
		case s.ParentID != "":
			if kind == "live" {
				return "tvbox.clbug.com · 多仓直播子源"
			}
			if s.Group != "" && !strings.HasPrefix(s.Group, "tvbox.clbug.com") {
				return s.Group
			}
			return "tvbox.clbug.com · 多仓子源"
		case kind == "vod":
			return "tvbox.clbug.com · 点播"
		case kind == "live":
			return "tvbox.clbug.com · 直播"
		default:
			return "tvbox.clbug.com · 失效/未识别"
		}
	}
	return s.Group
}
