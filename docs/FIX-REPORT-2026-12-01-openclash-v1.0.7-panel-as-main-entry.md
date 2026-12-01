# OpenClash v1.0.7 — 面板作为主控制入口（「能不能不要单独配置页」的判定与落地）

日期：2026-12-01　提出：admin「openclash 的配置是不是可以用面板控制，这样就不用单独配置页面了，保证面板的功能都可以切换成功。」

## 一、结论（先给判定）

**运行时控制可以全部交给面板；文件级配置不能，页面不能整体删掉。**

面板（MetaCubeXD / YACD）通过引擎的 `/plugin_proxy/openclash/clash/*` 同源反代直连 Mihomo RESTful API，密钥由引擎在代理层注入。Mihomo 只提供 `PATCH /configs`（运行时键：mode / log-level / 端口 / allow-lan / sniffer / tun 等）、`PUT /configs?force`（按路径重载配置文件）、策略组选节点、连接 / 规则 / 提供者查询与更新。**它不提供 config.yaml 全文编辑**，因此 DNS/fake-ip 细则、TUN 参数、透明代理端口、订阅导入与定时更新、备份恢复、端口设置、开机自启这些写文件 / 插件侧逻辑必须保留在插件页。

落地方式：把面板提升为插件页默认主 tab（iframe 内嵌，可切 MetaCubeXD/YACD、可新窗口打开），「配置」改名「文件配置」并明确只负责写 YAML 的内容；运行时切换项与面板等价、二选一。

## 二、实证（构建机，非推断）

环境：`bins/mihomo-x86_64` = 真 Mihomo **v1.19.34**，`bins/openclash-x86_64` = 重编 1.0.7；本地静态镜像提供固件 `vue.js/plugin.js/element.js/plugin.css/element.css`，HTTP server 把 `/plugin_proxy/openclash/*` 反代到真引擎，Chromium headless `--dump-dom` 真渲染。脚本：`/root/.hermes/cache/scratch/ocui_verify.py`（可重跑）。

| 检查 | 结果 |
|---|---|
| 引擎健康 / 内核启动 | `core_running:true, core_version:v1.19.34` |
| `GET /clash/configs` `/proxies` `/rules` `/providers/proxies` | 全部 HTTP 200（面板后端通路通） |
| `PATCH /api/configs` mode global/direct/rule | 三档均 204，`GET /clash/configs` 回读逐档一致 |
| `PATCH /clash/configs`（**面板原生链路**）mode global/direct/rule | 三档均 204，运行时与 `config.yaml` 的 mode 同步逐档一致 |
| Chromium dump-dom 43KB | Vue 挂载成功（无插值残留）、默认 tab=控制面板、iframe src 指向 `/ui/`、MetaCubeXD/YACD 切换按钮、「文件配置」改名与提示、概览仍在 → 8 项全 PASS |
| Go 回归 | `go test` / `go vet` / `go test -race` 全绿；`PT_INTERP` 为空（纯静态，固件 uClibc 可执行） |

**综合判定 ALL PASS。**

## 三、发现并修掉的一个真问题（这是「保证切换成功」的关键）

原先只有 `PATCH /api/configs`（插件页「快速切换」用）会调 `syncPatchToConfigFile` 把 mode / log-level 写回 `config.yaml`；**面板走的是 Mihomo 原生 `PATCH /clash/configs`，只改运行时内存态，刷新 / 重启会回退 rule**。若不修，「面板能切」但「切完不持久」，与要求不符。

修法（`go/proxy.go` ServeHTTP 分发新增一个 case）：
```go
case r2.Method == http.MethodPatch && p == "/clash/configs":
    a.hPatchConfigs(w, r2)
```
复用既有 handler：转发到内核 `PATCH /configs` + 2xx 后把 mode / log-level 同步回 `config.yaml`。`PUT /clash/configs`（带 path 的重载）仍走通用反代，语义不被改动。同步失败不阻断切换（运行时已生效），仅写服务端日志。

## 四、改动清单

| 文件 | 改动 |
|---|---|
| `plugins/openclash/html/index.html` | 新增「控制面板」tab 并设为默认（iframe + MetaCubeXD/YACD 切换 + 新窗口打开）；「配置」改名「文件配置」并加文件级配置说明；快速切换 hint 更正为「引擎会同步写回 config.yaml，与面板等价」 |
| `plugins/openclash/go/proxy.go` | 新增 `PATCH /clash/configs` 分发到 `hPatchConfigs`，面板切换持久化 |
| `plugins/openclash/metadata.json` | version 1.0.6 → 1.0.7，releasenotes 说明本次变更与实证 |
| `plugins/openclash/bins/openclash-x86_64` | `make build-go` 静态重建（CGO_ENABLED=0，`-X main.Version=1.0.7`），PT_INTERP 为空 |

未改：Mihomo 内核、订阅 / 配置 / 备份等 API 契约、install.sh / service.sh、升级保留配置分支。

## 五、交付物

- 出件目录：`/opt/ikuai4-plugins/output-openclash-v1.0.7/`
- ipk：`plugin-openclash-x86_64-v1.0.7-Build202612010922.ipk`（28,751,866 B，md5 `b74206455b7b6cc1dc61dab5687e7723`）
- `plugins.json`：`version=1.0.7 / build=202612010922 / x86_64 / upgradetype=upgrade`
- 包内已核对：`html/index.html` 48,905 B 含新面板文案；`bin/openclashd` 16,834,744 B 静态 1.0.7
- push 后由 CI 全量重建并发布 gh-pages，设备从插件市场升级到 1.0.7，升级走保留配置分支（订阅与 config.yaml 不丢）

## 六、未覆盖 / 边界

- 构建机实证是「真内核 + 真引擎 + 真浏览器」的本地等价环境，**不是真机**。真机 iframe 内的同源策略、固件 plugin_proxy 前缀转发、浏览器缓存强刷需设备侧复核。
- 面板里「配置分段 / 编辑器」等桌面端 Tauri 特性在无 agent 的浏览器里不可用，本判定只覆盖 Mihomo RESTful 提供的运行时控制。
- 面板不编辑 config.yaml 全文，这一边界是 Mihomo API 能力决定，不是本插件限制，不建议为了「去掉配置页」去改内核。
