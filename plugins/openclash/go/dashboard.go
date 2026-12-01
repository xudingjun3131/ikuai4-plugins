package main

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// 面板在线更新：MetaCubeXD 是第三方项目、持续发版；内嵌版本固定在编译时，
// 若不提供独立更新通道, 用户只能等整个插件 ipk 重发。这里把面板文件放到
// <DataDir>/webui/mxd/ (存储卷、升级保留), serveDashboard 优先读它、回退 embed。
// 更新动作从上游 GitHub Release 拉 compressed-dist.tgz (约 2.5MB) 解压覆盖。
const (
	dashboardEmbeddedVersion = "1.278.0"
	dashboardRepo            = "MetaCubeX/metacubexd"
	dashboardAsset           = "compressed-dist.tgz"
)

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
	if b, err := os.ReadFile(filepath.Join(dashboardExternalDir(a), "version.txt")); err == nil {
		if v := strings.TrimSpace(string(b)); v != "" {
			return v, "external"
		}
	}
	return dashboardEmbeddedVersion, "embedded"
}

// GET /api/dashboard — 当前面板版本/来源/上游最新版本(查询失败不影响返回)
func (a *App) hDashboardInfo(w http.ResponseWriter, r *http.Request) {
	v, src := dashboardCurrent(a)
	out := map[string]any{
		"ok": true, "version": v, "source": src,
		"embedded_version": dashboardEmbeddedVersion,
		"update_url":       "https://github.com/" + dashboardRepo + "/releases/latest",
		"asset":            dashboardAsset,
	}
	if tag, url, err := dashboardLatestRelease(); err == nil {
		out["latest"] = tag
		out["available"] = tag != "" && tag != v
		out["download_url"] = url
	} else {
		out["remote_check"] = err.Error()
	}
	writeJSON(w, out)
}

func dashboardLatestRelease() (tag, assetURL string, err error) {
	cli := &http.Client{Timeout: 12 * time.Second}
	req, _ := http.NewRequest("GET", "https://api.github.com/repos/"+dashboardRepo+"/releases/latest", nil)
	req.Header.Set("User-Agent", "openclash-engine")
	resp, err := cli.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("GitHub API 不可达: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", "", fmt.Errorf("GitHub API HTTP %d", resp.StatusCode)
	}
	var rel struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel) != nil {
		return "", "", fmt.Errorf("GitHub API 响应解析失败")
	}
	for _, a := range rel.Assets {
		if a.Name == dashboardAsset {
			return rel.TagName, a.URL, nil
		}
	}
	return rel.TagName, "", fmt.Errorf("release 里没有 %s 资产", dashboardAsset)
}

// POST /api/dashboard/update — 下载并解压上游最新面板到外部目录
func (a *App) hDashboardUpdate(w http.ResponseWriter, r *http.Request) {
	tag, url, err := dashboardLatestRelease()
	if err != nil {
		fail(w, 502, "查询最新版本失败(设备需能访问 github.com): "+err.Error())
		return
	}
	if url == "" {
		fail(w, 502, "最新版本没有 "+dashboardAsset+" 资产")
		return
	}
	cli := &http.Client{Timeout: 90 * time.Second}
	resp, err := cli.Get(url)
	if err != nil {
		fail(w, 502, "下载面板失败(设备需能访问 github.com): "+err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		fail(w, 502, fmt.Sprintf("下载面板 HTTP %d", resp.StatusCode))
		return
	}
	tmp, err := os.MkdirTemp(a.DataDir, "mxd-update-")
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	defer os.RemoveAll(tmp)
	if err := extractDashboardTGZ(resp.Body, tmp); err != nil {
		fail(w, 500, "解压面板失败: "+err.Error())
		return
	}
	if _, err := os.Stat(filepath.Join(tmp, "index.html")); err != nil {
		fail(w, 500, "面板包里没有 index.html, 已放弃更新(内嵌版本不受影响)")
		return
	}
	_ = os.WriteFile(filepath.Join(tmp, "version.txt"), []byte(tag+"\n"), 0o644)

	dst := dashboardExternalDir(a)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		fail(w, 500, err.Error())
		return
	}
	// 先换名旧目录再放新目录, 失败可回滚; 外部目录在存储卷上, 升级保留。
	bak := dst + ".bak"
	_ = os.RemoveAll(bak)
	if _, err := os.Stat(dst); err == nil {
		if err := os.Rename(dst, bak); err != nil {
			fail(w, 500, "备份旧面板失败: "+err.Error())
			return
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Rename(bak, dst)
		fail(w, 500, "安装新面板失败: "+err.Error())
		return
	}
	a.Log.Printf("dashboard updated: %s -> %s (source=external)", dashboardEmbeddedVersion, tag)
	writeJSON(w, map[string]any{"ok": true, "version": tag, "source": "external", "message": "面板已更新, 强刷浏览器缓存后生效"})
}

// DELETE /api/dashboard — 删除外部面板, 回退到编译时内嵌版本
func (a *App) hDashboardReset(w http.ResponseWriter, r *http.Request) {
	if err := os.RemoveAll(dashboardExternalDir(a)); err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "version": dashboardEmbeddedVersion, "source": "embedded", "message": "已回退到内嵌面板"})
}

func extractDashboardTGZ(r io.Reader, dst string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	n := 0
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

// GET /api/rules/custom — 返回 config.yaml 里 rules 的纯文本(每行一条)
func (a *App) hCustomRulesGet(w http.ResponseWriter, r *http.Request) {
	b, err := os.ReadFile(a.Core.ConfigPath)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	var m map[string]any
	if yaml.Unmarshal(b, &m) != nil || m == nil {
		fail(w, 500, "config.yaml 不是合法 YAML map")
		return
	}
	lines := ruleLines(m["rules"])
	writeJSON(w, map[string]any{"ok": true, "text": strings.Join(lines, "\n"), "count": len(lines)})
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

// PUT /api/rules/custom — 校验后写回 config.yaml 并热重载内核
func (a *App) hCustomRulesPut(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text string `json:"text"`
	}
	if err := decodeJSON(r, &body); err != nil {
		fail(w, 400, "请求体不是 JSON: "+err.Error())
		return
	}
	rules := []string{}
	for _, line := range strings.Split(body.Text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		rules = append(rules, line)
	}
	if len(rules) == 0 {
		fail(w, 400, "至少保留一条规则(如 MATCH,DIRECT)")
		return
	}
	b, err := os.ReadFile(a.Core.ConfigPath)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	var m map[string]any
	if yaml.Unmarshal(b, &m) != nil || m == nil {
		fail(w, 500, "config.yaml 不是合法 YAML map")
		return
	}
	m["rules"] = rules
	text, err := yaml.Marshal(m)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	// SaveConfig 会跑 mihomo -t 校验、备份、落盘、热重载; 非法规则整条拒绝, 文件不变。
	if err := a.Core.SaveConfig(string(text), true); err != nil {
		fail(w, 400, "规则校验失败: "+err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "count": len(rules), "message": "自定义规则已保存并热重载"})
}
