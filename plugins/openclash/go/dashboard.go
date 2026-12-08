package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// 面板在线更新：MetaCubeXD 是第三方项目、持续发版；内嵌版本固定在编译时，
// 若不提供独立更新通道, 用户只能等整个插件 ipk 重发。这里把面板文件放到
// <DataDir>/webui/mxd/ (存储卷、升级保留), serveDashboard 优先读它、回退 embed。
// 更新通道: 优先软件源 CDN(与 ipk 同一个 gh-pages, 设备能装插件就必可达),
// CI 每次发布把上游最新面板放 <repo>/dashboard/(mxd.json 清单 + mxd.tgz 资产,
// 约 2.5MB); CDN 未发布/不可达时回退 GitHub Release 的 compressed-dist.tgz 直链。
const (
	dashboardEmbeddedFallback = "1.277.1"
	dashboardRepo             = "MetaCubeX/metacubexd"
	dashboardAsset            = "compressed-dist.tgz"
)

// 包级变量而非编译期常量: 单测用 httptest 注入本地服务地址, 验证双通道与回退。
var (
	dashboardCDNBase   = "https://xudingjun3131.github.io/ikuai4-plugins"
	dashboardGitHubAPI = "https://api.github.com/repos/" + dashboardRepo + "/releases/latest"
)

// dashboardRelease 是一个可下载的面板版本。Channel 标记来源(cdn/github),
// SHA256 由 CDN 清单提供, 下载后逐字节校验防损坏; GitHub 回退通道无该值时跳过。
type dashboardRelease struct {
	Tag     string
	URL     string
	SHA256  string
	Channel string
}

var dashboardVersionPattern = regexp.MustCompile(`appVersion\s*:\s*["']([^"']+)["']`)

func dashboardVersionFromIndex(b []byte) string {
	m := dashboardVersionPattern.FindSubmatch(b)
	if len(m) == 2 {
		return string(m[1])
	}
	return ""
}

func dashboardEmbeddedVersion(a *App) string {
	if a != nil && a.mxdFS != nil {
		if b, err := fs.ReadFile(a.mxdFS, "index.html"); err == nil {
			if v := dashboardVersionFromIndex(b); v != "" {
				return v
			}
		}
	}
	return dashboardEmbeddedFallback
}

func dashboardExternalDir(a *App) string {
	return filepath.Join(a.DataDir, "webui", "mxd")
}

// readDashboardFile 优先外部目录(在线更新产物), 缺失时回退编译时内嵌的面板。
func readDashboardFile(a *App, name string) ([]byte, error) {
	if !strings.Contains(name, "..") {
		p := filepath.Join(dashboardExternalDir(a), filepath.FromSlash(name))
		if b, err := os.ReadFile(p); err == nil {
			return b, nil
		}
	}
	return fs.ReadFile(a.mxdFS, name)
}

func dashboardCurrent(a *App) (version, source string) {
	dir := dashboardExternalDir(a)
	if b, err := os.ReadFile(filepath.Join(dir, "version.txt")); err == nil {
		if v := strings.TrimSpace(string(b)); v != "" {
			return v, "external"
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "index.html")); err == nil {
		if v := dashboardVersionFromIndex(b); v != "" {
			return v, "external"
		}
	}
	return dashboardEmbeddedVersion(a), "embedded"
}

func sameDashboardVersion(a, b string) bool {
	a = strings.TrimPrefix(strings.TrimSpace(a), "v")
	b = strings.TrimPrefix(strings.TrimSpace(b), "v")
	return a != "" && a == b
}

func (a *App) hDashboardInfo(w http.ResponseWriter, r *http.Request) {
	v, src := dashboardCurrent(a)
	out := map[string]any{
		"ok": true, "version": v, "source": src,
		"embedded_version": dashboardEmbeddedVersion(a),
		"update_url":       "https://github.com/" + dashboardRepo + "/releases/latest",
		"asset":            dashboardAsset,
	}
	if rel, err := dashboardLatestRelease(); err == nil {
		out["latest"] = rel.Tag
		out["available"] = rel.Tag != "" && !sameDashboardVersion(rel.Tag, v)
		out["download_url"] = rel.URL
		out["channel"] = rel.Channel
	} else {
		out["remote_check"] = err.Error()
	}
	writeJSON(w, out)
}

// dashboardLatestFromCDN 读软件源 gh-pages 上的面板清单(mxd.json)。
// 带时间戳 query 绕 Pages 10 分钟 CDN 缓存, 与固件 updateSoftwareSouce 同法。
func dashboardLatestFromCDN() (*dashboardRelease, error) {
	cli := &http.Client{Timeout: 12 * time.Second}
	url := fmt.Sprintf("%s/dashboard/mxd.json?_=%d", dashboardCDNBase, time.Now().Unix())
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("User-Agent", "openclash-engine")
	resp, err := cli.Do(req)
	if err != nil {
		return nil, fmt.Errorf("软件源 CDN 不可达: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("软件源 CDN HTTP %d", resp.StatusCode)
	}
	var info struct {
		Version string `json:"version"`
		File    string `json:"file"`
		SHA256  string `json:"sha256"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&info) != nil {
		return nil, fmt.Errorf("软件源面板清单不是合法 JSON")
	}
	if info.Version == "" {
		return nil, fmt.Errorf("软件源面板清单缺 version")
	}
	file := info.File
	if file == "" {
		file = "mxd.tgz"
	}
	// 清单里的文件名只允许裸文件名, 防路径穿越(资产必须落在 dashboard/ 内)
	if strings.ContainsAny(file, "/\\") || strings.Contains(file, "..") {
		return nil, fmt.Errorf("软件源面板清单文件名非法: %s", file)
	}
	return &dashboardRelease{
		Tag: info.Version, URL: dashboardCDNBase + "/dashboard/" + file,
		SHA256: strings.ToLower(strings.TrimSpace(info.SHA256)), Channel: "cdn",
	}, nil
}

func dashboardLatestFromGitHub() (*dashboardRelease, error) {
	cli := &http.Client{Timeout: 12 * time.Second}
	req, _ := http.NewRequest("GET", dashboardGitHubAPI, nil)
	req.Header.Set("User-Agent", "openclash-engine")
	resp, err := cli.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GitHub API 不可达: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GitHub API HTTP %d", resp.StatusCode)
	}
	var rel struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel) != nil {
		return nil, fmt.Errorf("GitHub API 响应解析失败")
	}
	for _, a := range rel.Assets {
		if a.Name == dashboardAsset {
			return &dashboardRelease{Tag: rel.TagName, URL: a.URL, Channel: "github"}, nil
		}
	}
	return nil, fmt.Errorf("release 里没有 %s 资产", dashboardAsset)
}

// dashboardLatestRelease 双通道: CDN 优先(设备装插件的同一源, 必可达),
// 失败回退 GitHub。两个错误都保留, 便于页面展示真实原因。
func dashboardLatestRelease() (*dashboardRelease, error) {
	rel, cdnErr := dashboardLatestFromCDN()
	if cdnErr == nil {
		return rel, nil
	}
	rel, ghErr := dashboardLatestFromGitHub()
	if ghErr == nil {
		return rel, nil
	}
	return nil, fmt.Errorf("CDN: %v; GitHub: %v", cdnErr, ghErr)
}

// dashboardCandidateReleases 按优先级给出两个可下载通道，供更新时逐个尝试。
// 旧实现只在「查清单」阶段回退 GitHub，CDN 资产下载/SHA 校验/解压失败就直接
// 502 —— 真机表现就是「提示有更新、点更新永远不成功」。这里整条通道都参与回退。
func dashboardCandidateReleases() ([]*dashboardRelease, []string) {
	var out []*dashboardRelease
	var errs []string
	if rel, err := dashboardLatestFromCDN(); err == nil {
		out = append(out, rel)
	} else {
		errs = append(errs, "CDN 清单: "+err.Error())
	}
	if rel, err := dashboardLatestFromGitHub(); err == nil {
		out = append(out, rel)
	} else {
		errs = append(errs, "GitHub: "+err.Error())
	}
	return out, errs
}

// POST /api/dashboard/update — 下载并解压上游最新面板到外部目录。
// 任一通道的 下载/SHA256/解压/校验 失败都继续尝试下一通道；全部失败才返回，
// 且现有面板（外部旧版或内嵌版）始终不受影响。
func (a *App) hDashboardUpdate(w http.ResponseWriter, r *http.Request) {
	cands, errs := dashboardCandidateReleases()
	if len(cands) == 0 {
		fail(w, 502, "查询最新版本失败(已依次尝试软件源 CDN 与 GitHub): "+strings.Join(errs, "; "))
		return
	}
	cli := &http.Client{Timeout: 90 * time.Second}
	for _, rel := range cands {
		tag, channel, err := a.installDashboardRelease(cli, rel)
		if err == nil {
			writeJSON(w, map[string]any{
				"ok": true, "version": tag, "source": "external", "channel": channel,
				"message": "面板已更新，请关闭旧面板窗口后重新打开",
			})
			return
		}
		errs = append(errs, rel.Channel+": "+err.Error())
		if a.Log != nil {
			a.Log.Printf("dashboard update channel %s failed: %v", rel.Channel, err)
		}
	}
	fail(w, 502, "面板更新失败(已依次尝试全部通道，现有面板不受影响): "+strings.Join(errs, "; "))
}

// installDashboardRelease 把单个通道的包下载、校验、解压并原子换入外部目录。
// version.txt 取解压后 index.html 里真实的 appVersion，不写上游 tag —— 否则
// 清单 tag 与资产实际版本不一致时，页面会「更新成功但一直提示有更新」。
func (a *App) installDashboardRelease(cli *http.Client, rel *dashboardRelease) (string, string, error) {
	if rel.URL == "" {
		return "", rel.Channel, fmt.Errorf("最新版本没有可下载的面板资产")
	}
	resp, err := cli.Get(rel.URL)
	if err != nil {
		return "", rel.Channel, fmt.Errorf("下载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", rel.Channel, fmt.Errorf("下载 HTTP %d", resp.StatusCode)
	}
	tmp, err := os.MkdirTemp(a.DataDir, "mxd-update-")
	if err != nil {
		return "", rel.Channel, err
	}
	defer os.RemoveAll(tmp)
	pkg := filepath.Join(tmp, ".mxd-download.tgz")
	f, err := os.OpenFile(pkg, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return "", rel.Channel, err
	}
	h := sha256.New()
	_, cpErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, 64<<20))
	_ = f.Close()
	if cpErr != nil {
		return "", rel.Channel, fmt.Errorf("下载中断: %w", cpErr)
	}
	if rel.SHA256 != "" && hex.EncodeToString(h.Sum(nil)) != rel.SHA256 {
		return "", rel.Channel, fmt.Errorf("SHA256 校验失败")
	}
	pf, err := os.Open(pkg)
	if err != nil {
		return "", rel.Channel, err
	}
	err = extractDashboardTGZ(pf, tmp)
	_ = pf.Close()
	_ = os.Remove(pkg)
	if err != nil {
		return "", rel.Channel, fmt.Errorf("解压失败: %w", err)
	}
	ib, err := os.ReadFile(filepath.Join(tmp, "index.html"))
	if err != nil {
		return "", rel.Channel, fmt.Errorf("面板包里没有 index.html")
	}
	ver := dashboardVersionFromIndex(ib)
	if ver == "" {
		ver = rel.Tag
	}
	_ = os.WriteFile(filepath.Join(tmp, "version.txt"), []byte(ver+"\n"), 0o644)

	dst := dashboardExternalDir(a)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", rel.Channel, err
	}
	bak := dst + ".bak"
	_ = os.RemoveAll(bak)
	if _, err := os.Stat(dst); err == nil {
		if err := os.Rename(dst, bak); err != nil {
			return "", rel.Channel, fmt.Errorf("备份旧面板失败: %w", err)
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Rename(bak, dst)
		return "", rel.Channel, fmt.Errorf("安装新面板失败: %w", err)
	}
	_ = os.RemoveAll(bak)
	if a.Log != nil {
		a.Log.Printf("dashboard updated: %s -> %s (source=external, channel=%s)", dashboardEmbeddedVersion(a), ver, rel.Channel)
	}
	return ver, rel.Channel, nil
}

// DELETE /api/dashboard — 删除外部面板, 回退到编译时内嵌版本
func (a *App) hDashboardReset(w http.ResponseWriter, r *http.Request) {
	dir := dashboardExternalDir(a)
	if err := os.RemoveAll(dir); err != nil {
		fail(w, 500, err.Error())
		return
	}
	_ = os.RemoveAll(dir + ".bak")
	writeJSON(w, map[string]any{"ok": true, "version": dashboardEmbeddedVersion(a), "source": "embedded", "message": "已回退到内嵌面板，请关闭旧面板窗口后重新打开"})
}

func extractDashboardTGZ(r io.Reader, dst string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	n := 0
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeDir {
			continue
		}
		clean := filepath.Clean("/" + h.Name)
		rel := strings.TrimPrefix(clean, "/")
		if rel == "" || strings.HasPrefix(rel, "..") || filepath.IsAbs(h.Name) {
			continue
		}
		target := filepath.Join(dst, filepath.FromSlash(rel))
		if h.Typeflag == tar.TypeDir {
			_ = os.MkdirAll(target, 0o755)
			continue
		}
		if h.Size > 16<<20 {
			return fmt.Errorf("面板包内文件过大: %s (%d B)", rel, h.Size)
		}
		total += h.Size
		if total > 128<<20 {
			return fmt.Errorf("面板包解压后总大小超过 128MB")
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, io.LimitReader(tr, h.Size))
		_ = f.Close()
		if err != nil {
			return err
		}
		n++
		if n > 800 {
			return fmt.Errorf("面板包文件数过多")
		}
	}
	return nil
}

// ---------------------------------------------------------------- 自定义规则
// Mihomo RESTful 不提供规则编辑, 规则来自 config.yaml 的 rules 列表。面板只能看,
// 自定义规则必须落在插件页并写回文件 + 热重载。

// GET /api/rules/custom — 只返回用户自定义块(custom-rules.txt), 不再返回整表 rules。
func (a *App) hCustomRulesGet(w http.ResponseWriter, r *http.Request) {
	custom := a.loadCustomRules()
	sub, err := a.loadSubRules() // 首次调用触发迁移: 现有 config.yaml.rules 作 sub 基线
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{
		"ok": true, "text": strings.Join(custom, "\n"), "count": len(custom), "subCount": len(sub),
		"message": "自定义规则单独保存并置顶，订阅更新不会覆盖；订阅规则由订阅管理只读维护。",
	})
}

func ruleLines(v any) []string {
	out := []string{}
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			out = append(out, fmt.Sprint(e))
		}
	case []string:
		out = append(out, x...)
	}
	return out
}

// PUT /api/rules/custom — 只保存自定义块, 重建 config.yaml.rules = custom ++ sub 后校验+热重载。
func (a *App) hCustomRulesPut(w http.ResponseWriter, r *http.Request) {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	var body struct {
		Text string `json:"text"`
	}
	if err := decodeJSON(r, &body); err != nil {
		fail(w, 400, "请求体不是 JSON: "+err.Error())
		return
	}
	rules := parseRuleLines(body.Text) // 允许清空: 只用订阅规则也是合法配置
	sub, err := a.loadSubRules()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	text, err := a.rebuildRulesText(rules, sub)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	// [v1.0.30] 单事务: 先原子写 custom, 再热载 config; 任一失败整体回滚。
	old, _ := os.ReadFile(a.customRulesPath())
	if err := a.saveCustomRules(rules); err != nil {
		fail(w, 500, err.Error())
		return
	}
	if err := a.Core.SaveConfig(text, true); err != nil {
		// 回滚 custom(与 SaveConfig 内部回滚 config.yaml 配套)
		if old != nil {
			_ = os.WriteFile(a.customRulesPath()+".tmp", old, 0o644)
			_ = os.Rename(a.customRulesPath()+".tmp", a.customRulesPath())
		} else {
			_ = os.Remove(a.customRulesPath())
		}
		fail(w, 400, "规则保存失败(已回滚): "+err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "count": len(rules), "subCount": len(sub), "message": "自定义规则已保存并热重载"})
}
