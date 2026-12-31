package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg, "code": code})
}

func bodyBytes(r *http.Request) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r.Body, 8<<20))
}

func bodyText(r *http.Request) (string, error) {
	b, err := bodyBytes(r)
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(b))
	// 兼容 JSON 包装 {"yaml": "..."}
	if strings.HasPrefix(s, "{") {
		var wrap struct {
			YAML string `json:"yaml"`
			Text string `json:"text"`
		}
		if json.Unmarshal(b, &wrap) == nil {
			if wrap.YAML != "" {
				return wrap.YAML, nil
			}
			if wrap.Text != "" {
				return wrap.Text, nil
			}
		}
	}
	return s, nil
}

func decodeJSON(r *http.Request, v any) error {
	b, err := bodyBytes(r)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func (a *App) buildAPIMux() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/health", a.hHealth)
	m.HandleFunc("GET /api/status", a.hStatus)
	m.HandleFunc("GET /api/version", a.hVersion)
	m.HandleFunc("GET /api/dashboards", a.hDashboards)

	m.HandleFunc("GET /api/config/raw", a.hConfigRawGet)
	m.HandleFunc("PUT /api/config/raw", a.hConfigRawPut)
	m.HandleFunc("POST /api/config/test", a.hConfigTest)
	m.HandleFunc("GET /api/config", a.hConfigGet)
	m.HandleFunc("PUT /api/config", a.hConfigPut)

	m.HandleFunc("GET /api/settings", a.hSettingsGet)
	m.HandleFunc("PUT /api/settings", a.hSettingsPut)

	m.HandleFunc("GET /api/subscriptions", a.hSubsList)
	m.HandleFunc("POST /api/subscriptions", a.hSubsAdd)
	m.HandleFunc("GET /api/subscriptions/update-all", a.hSubsUpdateAll)
	m.HandleFunc("POST /api/subscriptions/update-all", a.hSubsUpdateAll)
	m.HandleFunc("PUT /api/subscriptions/{id}", a.hSubsReplace)
	m.HandleFunc("DELETE /api/subscriptions/{id}", a.hSubsDelete)
	m.HandleFunc("GET /api/subscriptions/{id}/update", a.hSubsUpdate)
	m.HandleFunc("POST /api/subscriptions/{id}/update", a.hSubsUpdate)

	m.HandleFunc("POST /api/core/{action}", a.hCoreAction)

	m.HandleFunc("GET /api/logs", a.hLogs)
	m.HandleFunc("GET /api/backup", a.hBackup)
	m.HandleFunc("POST /api/restore", a.hRestore)

	m.HandleFunc("GET /api/proxies", a.hProxies)
	m.HandleFunc("GET /api/rules", a.hRules)
	m.HandleFunc("GET /api/connections", a.hConnections)
	m.HandleFunc("DELETE /api/connections", a.hCloseAllConns)
	m.HandleFunc("DELETE /api/connections/{id}", a.hCloseConn)
	m.HandleFunc("GET /api/providers", a.hProviders)
	m.HandleFunc("PUT /api/providers/{name}", a.hProviderUpdate)
	m.HandleFunc("PUT /api/groups/{name}", a.hGroupSelect)
	m.HandleFunc("GET /api/groups/{name}/delay", a.hGroupDelay)
	m.HandleFunc("GET /api/proxies/{name}/delay", a.hProxyDelay)
	// [v1.0.34.6] 节点拨测: 全部真实节点按指定网站并发测延迟并排序汇总。
	m.HandleFunc("POST /api/probe", a.hProbe)
	m.HandleFunc("PATCH /api/configs", a.hPatchConfigs)

	// 流量接管 (v1.0.11): 3 个 uClibc iptables 扩展 + REDIRECT/TPROXY 规则 + TUN 节点
	m.HandleFunc("GET /api/transparent", a.hTransparentGet)
	m.HandleFunc("POST /api/transparent", a.hTransparentPost)

	// 面板在线更新(第三方 MetaCubeXD 有独立版本迭代) + 自定义规则写回 config.yaml
	m.HandleFunc("GET /api/dashboard", a.hDashboardInfo)
	m.HandleFunc("POST /api/dashboard/update", a.hDashboardUpdate)
	m.HandleFunc("DELETE /api/dashboard", a.hDashboardReset)
	m.HandleFunc("GET /api/rules/custom", a.hCustomRulesGet)
	m.HandleFunc("PUT /api/rules/custom", a.hCustomRulesPut)
	// [v1.0.27] 代理端口认证(不能匿名访问)
	m.HandleFunc("GET /api/proxy-auth", a.hProxyAuthGet)
	m.HandleFunc("POST /api/proxy-auth/rotate", a.hProxyAuthRotate)

	// 兜底: 未显式封装的 Mihomo RESTful 端点一律转发
	m.HandleFunc("/api/clash/{path...}", a.hClashRaw)
	return m
}

func (a *App) forward(w http.ResponseWriter, method, path string, body io.Reader, timeout time.Duration) {
	b, code, err := a.Core.clashReq(method, path, body, timeout)
	if err != nil {
		fail(w, http.StatusBadGateway, "内核 API 不可达: "+err.Error())
		return
	}
	if len(b) > 0 && (json.Valid(b) || strings.Contains(string(b), "{")) {
		w.Header().Set("Content-Type", "application/json")
	} else {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	w.WriteHeader(code)
	_, _ = w.Write(b)
}

// ---------------------------------------------------------------- 概览

func (a *App) hHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{
		"ok":            true,
		"version":       Version,
		"core_running":  a.Core.Running(),
		"core_version":  a.Core.CoreVersion(),
		"core_started":  a.Core.StartedAt().Format(time.RFC3339),
		"engine_uptime": int(time.Since(a.Started).Seconds()),
		"core_port":     a.CorePort,
		"dashboards":    []string{"metacubexd"},
		"time":          time.Now().Format(time.RFC3339),
	})
}

func (a *App) hStatus(w http.ResponseWriter, r *http.Request) {
	subs, st := a.Store.Snapshot()
	writeJSON(w, map[string]any{
		"health": map[string]any{
			"version":      Version,
			"core_running": a.Core.Running(),
			"core_version": a.Core.CoreVersion(),
			"core_started": a.Core.StartedAt().Format(time.RFC3339),
		},
		"config":        a.Core.ConfigSummary(),
		"subscriptions": len(subs),
		"settings":      st,
	})
}

func (a *App) hVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"engine": Version, "core": a.Core.CoreVersion()})
}

func (a *App) hDashboards(w http.ResponseWriter, r *http.Request) {
	ver, src := dashboardCurrent(a)
	writeJSON(w, map[string]any{
		"default": "metacubexd",
		"version": ver,
		"source":  src,
		"items": []map[string]string{
			{"id": "metacubexd", "name": "MetaCubeXD", "url": proxyPrefix + "/ui/"},
		},
	})
}

// ---------------------------------------------------------------- 配置

func (a *App) hConfigRawGet(w http.ResponseWriter, r *http.Request) {
	b, err := os.ReadFile(a.Core.ConfigPath)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(b)
}

func (a *App) hConfigRawPut(w http.ResponseWriter, r *http.Request) {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	text, err := bodyText(r)
	if err != nil || text == "" {
		fail(w, 400, "配置内容为空")
		return
	}
	if err := a.Core.SaveConfig(text, true); err != nil {
		fail(w, 400, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "message": "配置已校验、保存并重载"})
}

func (a *App) hConfigTest(w http.ResponseWriter, r *http.Request) {
	text, err := bodyText(r)
	if err != nil || text == "" {
		fail(w, 400, "配置内容为空")
		return
	}
	out, err := a.Core.TestConfigText(text)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "output": out})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "output": out})
}

func (a *App) hConfigGet(w http.ResponseWriter, r *http.Request) {
	b, err := os.ReadFile(a.Core.ConfigPath)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	var m map[string]any
	if yaml.Unmarshal(b, &m) != nil {
		fail(w, 500, "config.yaml 不是合法 YAML map")
		return
	}
	writeJSON(w, m)
}

func (a *App) hConfigPut(w http.ResponseWriter, r *http.Request) {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	var m map[string]any
	if err := decodeJSON(r, &m); err != nil {
		fail(w, 400, "请求体不是 JSON 对象: "+err.Error())
		return
	}
	out, err := yaml.Marshal(m)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if err := a.Core.SaveConfig(string(out), true); err != nil {
		fail(w, 400, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "message": "配置已校验、保存并重载"})
}

// ---------------------------------------------------------------- 设置

func (a *App) hSettingsGet(w http.ResponseWriter, r *http.Request) {
	_, st := a.Store.Snapshot()
	writeJSON(w, st)
}

func (a *App) hSettingsPut(w http.ResponseWriter, r *http.Request) {
	var st Settings
	if err := decodeJSON(r, &st); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if st.AutoUpdateMinutes < 0 {
		st.AutoUpdateMinutes = 0
	}
	if st.UserAgent == "" {
		st.UserAgent = "clash-verge/v1.7.0"
	}
	if st.Dashboard == "" {
		st.Dashboard = "metacubexd"
	}
	a.Store.mu.Lock()
	a.Store.Settings = st
	err := a.Store.saveLocked()
	a.Store.mu.Unlock()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "settings": st})
}

// ---------------------------------------------------------------- 订阅

func (a *App) hSubsList(w http.ResponseWriter, r *http.Request) {
	subs, _ := a.Store.Snapshot()
	writeJSON(w, map[string]any{"items": subs, "total": len(subs)})
}

func (a *App) hSubsAdd(w http.ResponseWriter, r *http.Request) {
	var sub Subscription
	if err := decodeJSON(r, &sub); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if strings.TrimSpace(sub.URL) == "" {
		fail(w, 400, "订阅地址不能为空")
		return
	}
	if sub.Name == "" {
		sub.Name = "订阅 " + strconv.Itoa(time.Now().Second())
	}
	sub.Enabled = true
	created, err := a.Store.Add(sub)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "item": created})
}

func (a *App) hSubsReplace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	old, ok := a.Store.Get(id)
	if !ok {
		fail(w, 404, "订阅不存在")
		return
	}
	var sub Subscription
	if err := decodeJSON(r, &sub); err != nil {
		fail(w, 400, err.Error())
		return
	}
	sub.ID = id
	if sub.URL == "" {
		sub.URL = old.URL
	}
	if sub.Name == "" {
		sub.Name = old.Name
	}
	if err := a.Store.Replace(sub); err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "item": sub})
}

func (a *App) hSubsDelete(w http.ResponseWriter, r *http.Request) {
	if err := a.Store.Delete(r.PathValue("id")); err != nil {
		fail(w, 404, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (a *App) hSubsUpdate(w http.ResponseWriter, r *http.Request) {
	res, err := a.UpdateSubscription(r.PathValue("id"))
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	writeJSON(w, res)
}

func (a *App) hSubsUpdateAll(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, a.UpdateAll())
}

// ---------------------------------------------------------------- 内核动作

func (a *App) hCoreAction(w http.ResponseWriter, r *http.Request) {
	switch r.PathValue("action") {
	case "start":
		err := a.Core.Start()
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		go a.ensureSelfProxy()
	case "stop":
		// 先撤 LAN/OUTPUT 再停内核，避免 REDIRECT 指向已退出监听。
		_, lanErr := a.runTransparent("remove")
		_, selfErr := a.removeSelfProxyRuntime()
		a.clearTrafficTakeoverRetry()
		a.Core.Stop()
		var cleanupErrs []string
		if lanErr != nil {
			cleanupErrs = append(cleanupErrs, "LAN: "+lanErr.Error())
		}
		if selfErr != nil {
			cleanupErrs = append(cleanupErrs, "自身: "+selfErr.Error())
		}
		if len(cleanupErrs) > 0 {
			fail(w, 500, strings.Join(cleanupErrs, "; "))
			return
		}
	case "restart":
		_, _ = a.removeSelfProxyRuntime()
		if err := a.Core.Restart(); err != nil {
			fail(w, 500, err.Error())
			return
		}
		go a.ensureSelfProxy()
	case "reload":
		if err := a.Core.Reload(); err != nil {
			fail(w, 500, err.Error())
			return
		}
	default:
		fail(w, 400, "未知动作: "+r.PathValue("action"))
		return
	}
	writeJSON(w, map[string]any{"ok": true, "core_running": a.Core.Running()})
}

// ---------------------------------------------------------------- 日志 / 备份

func (a *App) hLogs(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.URL.Query().Get("lines"))
	if n <= 0 || n > 2000 {
		n = 200
	}
	src := r.URL.Query().Get("source")
	if src == "" {
		src = "core"
	}
	name := "core.log"
	switch src {
	case "engine":
		name = "engine.log"
	case "err":
		// [v1.0.34.13] panic / runtime fatal / stderr 现场(引擎自建, 插件页可读)
		name = "engine.err.log"
	case "diag":
		// [v1.0.34.14] 启动自检: cgroup 内存上限 / 内核 OOM 计数 / 内存压力 / 进程表
		name = "diag.log"
	case "death":
		// [v1.0.34.14] 守护脚本在「发现引擎死亡那一刻」抓的现场(ps/dmesg/cgroup)
		name = "death.log"
	case "procwatch":
		// [v1.0.34.14] 每 2 秒一条的紧凑进程表快照: 引擎被杀后往前翻, 能看到
		// 「被杀之前那一瞬」都有哪些进程在跑。
		name = "procwatch.log"
	case "transparent":
		// apply/remove 的分阶段结果和耗时只写在这里；只读暴露给已登录的
		// 插件会话，QA 不再需要为了 transparent.log 猜根因或索取 shell。
		name = "transparent.log"
	}
	// [v1.0.34.17] 只从文件尾往前读, 不再 os.ReadFile 整个文件。
	// 旧实现对 GB 级 core.log 会瞬时吃掉 3~4 倍文件大小的内存(两次整份拷贝 +
	// 整份 Split), 正是引擎 RSS 涨到 5.4GB 被内核 OOM killer 杀掉的原因。
	txt, size, err := tailFileLines(filepath.Join(a.DataDir, "logs", name), n)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-OC-Log-Bytes", strconv.FormatInt(size, 10))
	_, _ = io.WriteString(w, txt)
}

var backupFiles = []string{"config.yaml", "config.yaml.bak", "subscriptions.json", "settings.json"}

func (a *App) hBackup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", "attachment; filename=openclash-backup.tar.gz")
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	for _, name := range backupFiles {
		b, err := os.ReadFile(filepath.Join(a.DataDir, name))
		if err != nil {
			continue
		}
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(b)), ModTime: time.Now()})
		_, _ = tw.Write(b)
	}
	_ = tw.Close()
	_ = gz.Close()
}

func (a *App) hRestore(w http.ResponseWriter, r *http.Request) {
	b, err := bodyBytes(r)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	gz, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		fail(w, 400, "不是合法 gzip 备份: "+err.Error())
		return
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	allowed := map[string]bool{}
	for _, n := range backupFiles {
		allowed[n] = true
	}
	restored := []string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		name := filepath.Base(h.Name)
		if !allowed[name] || h.Size > 8<<20 {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, h.Size))
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		if err := os.WriteFile(filepath.Join(a.DataDir, name), data, 0o644); err != nil {
			fail(w, 500, err.Error())
			return
		}
		restored = append(restored, name)
	}
	_ = a.Store.Load()
	if _, err := os.Stat(a.Core.ConfigPath); err == nil {
		if err := a.Core.Reload(); err != nil {
			a.Log.Printf("restore reload: %v", err)
		}
	}
	writeJSON(w, map[string]any{"ok": true, "restored": restored})
}

// ---------------------------------------------------------------- Mihomo 转发

func (a *App) hProxies(w http.ResponseWriter, r *http.Request) {
	a.forward(w, "GET", "/proxies", nil, 8*time.Second)
}
func (a *App) hRules(w http.ResponseWriter, r *http.Request) {
	a.forward(w, "GET", "/rules", nil, 8*time.Second)
}
func (a *App) hConnections(w http.ResponseWriter, r *http.Request) {
	a.forward(w, "GET", "/connections", nil, 8*time.Second)
}
func (a *App) hCloseAllConns(w http.ResponseWriter, r *http.Request) {
	a.forward(w, "DELETE", "/connections", nil, 8*time.Second)
}
func (a *App) hCloseConn(w http.ResponseWriter, r *http.Request) {
	a.forward(w, "DELETE", "/connections/"+r.PathValue("id"), nil, 8*time.Second)
}
func (a *App) hProviders(w http.ResponseWriter, r *http.Request) {
	a.forward(w, "GET", "/providers/proxies", nil, 8*time.Second)
}
func (a *App) hProviderUpdate(w http.ResponseWriter, r *http.Request) {
	a.forward(w, "PUT", "/providers/proxies/"+url.PathEscape(r.PathValue("name")), nil, 20*time.Second)
}
func (a *App) hGroupSelect(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &b); err != nil || b.Name == "" {
		fail(w, 400, "需要 name 字段")
		return
	}
	payload, _ := json.Marshal(map[string]string{"name": b.Name})
	a.forward(w, "PUT", "/proxies/"+url.PathEscape(r.PathValue("name")), bytes.NewReader(payload), 8*time.Second)
}
func (a *App) hGroupDelay(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	testURL := q.Get("url")
	if testURL == "" {
		testURL = "http://www.gstatic.com/generate_204"
	}
	path := "/group/" + url.PathEscape(r.PathValue("name")) + "/delay?url=" + url.QueryEscape(testURL) + "&timeout=5000"
	a.forward(w, "GET", path, nil, 20*time.Second)
}
func (a *App) hProxyDelay(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	testURL := q.Get("url")
	if testURL == "" {
		testURL = "http://www.gstatic.com/generate_204"
	}
	path := "/proxies/" + url.PathEscape(r.PathValue("name")) + "/delay?url=" + url.QueryEscape(testURL) + "&timeout=5000"
	a.forward(w, "GET", path, nil, 20*time.Second)
}

var configPatchMu sync.Mutex

// patchNeedsReload 判定 PATCH /configs 里的键是否需要重载内核才真生效。
// Mihomo 的运行时 PATCH 只应用它认识的键(端口/mode/log-level/allow-lan/ipv6 等),
// 对 tun/dns/sniffer/listeners 这类键**静默忽略**——面板配置页改了它们, 运行时不
// 变、只写回文件, 用户视角就是「这个功能不能用」。写回 config.yaml 后对这些键
// 主动 Reload(PUT /configs?force=true 重读文件), 保证面板所有配置项立即生效;
// 纯运行时键(mode/端口/日志等级)不 Reload, 避免不必要的连接闪断。
var configReloadKeys = map[string]bool{
	"tun": true, "dns": true, "sniffer": true, "listeners": true,
	"ntp": true, "hosts": true, "rule-providers": true, "proxy-providers": true,
	"rules": true, "proxies": true, "proxy-groups": true,
	"geox-url": true, "geo-auto-update": true, "geo-update-interval": true,
	"profile": true, "external-ui": true, "external-ui-url": true,
}

func patchNeedsReload(patch map[string]any) bool {
	for k := range patch {
		if configReloadKeys[k] {
			return true
		}
	}
	return false
}

func mergeConfigPatch(dst, patch map[string]any) {
	for k, v := range patch {
		pm, pok := v.(map[string]any)
		dm, dok := dst[k].(map[string]any)
		if pok && dok {
			mergeConfigPatch(dm, pm)
			continue
		}
		dst[k] = v
	}
}

func writeConfigAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-patch-*.yaml")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func (a *App) hPatchConfigs(w http.ResponseWriter, r *http.Request) {
	b, err := bodyBytes(r)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	var patch map[string]any
	if err := json.Unmarshal(b, &patch); err != nil || patch == nil {
		fail(w, 400, "配置修改必须是 JSON 对象")
		return
	}
	delete(patch, "external-controller")
	delete(patch, "secret")
	delete(patch, "authentication")
	delete(patch, "skip-auth-prefixes")
	// [v1.0.34.18] bind-address 由插件固定为 lan1 真实内网 IP(与其它插件
	// lan_bind_addr 同口径), 面板/接口不得把它改回 '*' 或 0.0.0.0 暴露到 WAN。
	delete(patch, "bind-address")
	if len(patch) == 0 {
		fail(w, 400, "external-controller / secret / 代理认证 / bind-address 由插件安全管理，不能修改")
		return
	}
	// v1.0.17: 面板整块替换 dns/tun，先消毒再转发，避免把无意义的 stack=Mips、
	// auto-detect-interface 猜错出口、缺少节点 DNS 解析等配置写进内核/落盘。
	cfg, _ := readConfigMap(a.Core.ConfigPath)
	if cfg == nil {
		cfg = map[string]any{}
	}
	if d, ok := patch["dns"].(map[string]any); ok {
		sanitizeDNSMap(d, cfg)
		cur := ""
		if s, ok := d["listen"].(string); ok {
			cur = s
		}
		d["listen"] = normalizeDNSListen(cur, lanBindIP())
	}
	tunTouched := false
	if t, ok := patch["tun"].(map[string]any); ok {
		sanitizeTunMap(t)
		tunTouched = true
	}
	modeGlobal := false
	if m, ok := patch["mode"].(string); ok && m == "global" {
		modeGlobal = true
	}
	b, err = json.Marshal(patch)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	resp, code, err := a.Core.clashReq("PATCH", "/configs", bytes.NewReader(b), 8*time.Second)
	if err != nil {
		fail(w, http.StatusBadGateway, "内核 API 不可达: "+err.Error())
		return
	}
	if code >= 200 && code < 300 {
		if err := syncPatchToConfigFile(a.Core.ConfigPath, patch); err != nil {
			fail(w, 500, "运行时已生效，但写回 config.yaml 失败: "+err.Error())
			return
		}
		if patchNeedsReload(patch) {
			// tun/dns/sniffer 等键运行时 PATCH 不生效, 必须重载内核重读文件。
			if err := a.Core.Reload(); err != nil {
				fail(w, 500, "配置已写回 config.yaml，但内核重载失败: "+err.Error())
				return
			}
		}
		// 全局模式别停在 DIRECT（真机 GLOBAL=DIRECT → 国外全挡）。
		if modeGlobal {
			a.ensureGlobalProxy()
		}
		// TUN 与 iptables 透明规则互斥；切 TUN 时撤规则，关 TUN 时补回引流。
		if tunTouched || modeGlobal {
			newCfg, _ := readConfigMap(a.Core.ConfigPath)
			if newCfg == nil {
				newCfg = cfg
			}
			a.syncTrafficTakeover(tunPatchEnabled(patch, newCfg))
		}
	}
	if len(resp) > 0 && json.Valid(resp) {
		w.Header().Set("Content-Type", "application/json")
	} else {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	w.WriteHeader(code)
	_, _ = w.Write(resp)
}

func syncPatchToConfigFile(cfgPath string, patch map[string]any) error {
	updates := map[string]any{}
	for k, v := range patch {
		if k != "external-controller" && k != "secret" && k != "authentication" && k != "skip-auth-prefixes" {
			updates[k] = v
		}
	}
	if len(updates) == 0 {
		return nil
	}
	configPatchMu.Lock()
	defer configPatchMu.Unlock()
	b, err := os.ReadFile(cfgPath)
	if err != nil {
		return err
	}
	var m map[string]any
	if yaml.Unmarshal(b, &m) != nil || m == nil {
		return fmt.Errorf("config.yaml 不是合法 YAML map")
	}
	mergeConfigPatch(m, updates)
	// [v1.0.34.18] 写回文件前再收敛一次监听地址(防御式, 与 runtime PATCH 保持同值)。
	enforceLanBindYAML(m, lanBindIP())
	out, err := yaml.Marshal(m)
	if err != nil {
		return err
	}
	return writeConfigAtomic(cfgPath, out)
}
func (a *App) hClashRaw(w http.ResponseWriter, r *http.Request) {
	rest := r.PathValue("path")
	path := "/" + rest
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	a.forward(w, r.Method, path, r.Body, 20*time.Second)
}

// ---------------------------------------------------------------- 流量接管 (v1.0.11)
// 透明代理规则 / TUN 设备节点 / 能力状态全部由 script/transparent.sh 落地。引擎只做
// 动作白名单校验 + 带超时转发，脚本 stdout 约定为一行 JSON，其余诊断写日志文件。
// 这样 Go 侧不硬编码任何 iptables 规则，部署形态（XTABLES_LIBDIR 合并目录）可独立演进。
func (a *App) transparentScript() string {
	return filepath.Join(a.InstallDir, "script", "transparent.sh")
}

func transparentActionTimeout(action string) time.Duration {
	// 批量下发已消除逐条 iptables 的线性放大；45s 只作为慢闪存、锁等待等
	// 异常环境的最后护栏，不再让 apply/remove 与轻量 status 共用 20s。
	if action == "apply" || action == "remove" {
		return 45 * time.Second
	}
	return 20 * time.Second
}

func (a *App) runTransparent(action string) (map[string]any, error) {
	script := a.transparentScript()
	st, err := os.Stat(script)
	if err != nil || st.IsDir() {
		return nil, fmt.Errorf("transparent.sh 不存在: %s", script)
	}
	timeout := transparentActionTimeout(action)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/bash", script, action)
	cmd.Env = append(os.Environ(),
		"OC_DATA_DIR="+a.DataDir,
		"OC_INSTALL_DIR="+a.InstallDir,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() == context.DeadlineExceeded {
		return nil, fmt.Errorf("transparent.sh 执行超时 (%s, action=%s)", timeout, action)
	}
	if err != nil {
		return nil, fmt.Errorf("transparent.sh 执行失败: %v %s", err, strings.TrimSpace(stderr.String()))
	}
	var m map[string]any
	trimmed := bytes.TrimSpace(out)
	if len(trimmed) == 0 || json.Unmarshal(trimmed, &m) != nil {
		return nil, fmt.Errorf("transparent.sh 输出非 JSON: %s", strings.TrimSpace(string(out)))
	}
	return m, nil
}

func (a *App) hTransparentGet(w http.ResponseWriter, r *http.Request) {
	m, err := a.runTransparent("status")
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, m)
}

func (a *App) hTransparentPost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action   string `json:"action"`
		CheckURL string `json:"check_url"`
		URL      string `json:"url"`
	}
	if err := decodeJSON(r, &req); err != nil {
		fail(w, http.StatusBadRequest, "请求体解析失败: "+err.Error())
		return
	}
	// [v1.0.32] self-* 为设备自身流量代理(B)。只允许探测/下发/撤除/状态/提交，
	// 不开放任意动作；commit 只由 Go 内部自检通过后调用，不接受外部直接调用。
	switch req.Action {
	case "apply", "remove", "validate", "ensure-tun", "status",
		"self-probe", "self-apply", "self-remove", "self-status":
	default:
		fail(w, http.StatusBadRequest, "未知动作: "+req.Action)
		return
	}
	if req.Action == "self-apply" {
		checkURL := req.CheckURL
		if checkURL == "" {
			checkURL = req.URL
		}
		if err := validateSelfCheckURL(checkURL); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		m, err := a.runSelfApply(checkURL)
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := setSelfProxyEnabled(a, true); err != nil {
			_, _ = a.removeSelfProxyRuntime()
			fail(w, http.StatusInternalServerError, "自身代理已下发但保存启用状态失败，已回退: "+err.Error())
			return
		}
		m["enabled"] = true
		writeJSON(w, m)
		return
	}
	if req.Action == "self-remove" {
		// 用户主动关闭要跨重启保持；watchdog/停机内部撤规则不写这个标记。
		if err := setSelfProxyEnabled(a, false); err != nil {
			fail(w, http.StatusInternalServerError, "保存关闭状态失败: "+err.Error())
			return
		}
		m, err := a.removeSelfProxyRuntime()
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := a.restoreSelfProxyDNS(); err != nil {
			fail(w, http.StatusInternalServerError, "自身代理已撤除，但恢复原 DNS 模式失败: "+err.Error())
			return
		}
		m["enabled"] = false
		writeJSON(w, m)
		return
	}
	if req.Action == "self-probe" {
		m, err := a.runTransparent(req.Action)
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		a.attachRuntimeProbe(m)
		m["enabled"] = selfProxyEnabled(a)
		writeJSON(w, m)
		return
	}
	if req.Action == "remove" {
		// 人工关闭具有最终决定权，清掉自动 apply 失败留下的重试。
		a.clearTrafficTakeoverRetry()
	}
	m, err := a.runTransparent(req.Action)
	if req.Action == "apply" {
		a.noteTrafficTakeoverResult(false, err)
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	if req.Action == "self-status" {
		m["enabled"] = selfProxyEnabled(a)
	}
	writeJSON(w, m)
}

// attachRuntimeProbe: 1.0.32.0 的 self-probe 只 grep 磁盘 config.yaml 的
// routing-mark, 那是「文件里有」, 不是「mihomo 运行时加载了」。从 mihomo
// RESTful /configs 回读运行时值, 两者分开报, 避免把文件存在当排除生效。
// 任何失败都降级为 unavailable, 绝不让 self-probe 因诊断而失败。
func (a *App) attachRuntimeProbe(m map[string]any) {
	if a.Core == nil {
		m["runtime_routing_mark"] = "unavailable(no core)"
		return
	}
	b, code, err := a.Core.clashReq("GET", "/configs", nil, 4*time.Second)
	if err != nil || code != 200 {
		m["runtime_routing_mark"] = fmt.Sprintf("unavailable(%v,code=%d)", err, code)
		return
	}
	var cfg struct {
		RoutingMark int `json:"routing-mark"`
	}
	if json.Unmarshal(b, &cfg) != nil {
		m["runtime_routing_mark"] = "unavailable(parse)"
		return
	}
	m["runtime_routing_mark"] = cfg.RoutingMark
	m["runtime_probe_note"] = "取自 mihomo 运行时 /configs；与 routing_mark_configured(磁盘) 区分"
}
