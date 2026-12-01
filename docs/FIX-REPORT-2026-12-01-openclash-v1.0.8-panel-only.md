# OpenClash v1.0.8 — 只保留 MetaCubeXD、面板配置落盘、面板在线更新

日期：2026-12-01　提出：admin（10 项：去 YACD、精简文件配置、查 MetaCubeXD 配置项能否生效/写盘、面板可在线更新、引擎与内核版本、流量为何进不来、去代理与节点 tab、规则可自定义、去控制面板 tab 改概览跳转、按钮状态互斥与配色）。

## 一、四个问题的实证答案

**① MetaCubeXD 到底有哪些配置项、能否生效、能否写回本地配置文件**

从内嵌 bundle（`go/webui/mxd/_nuxt/CljHqNJ9.js` 等）读出配置页走 `PATCH /configs`：浏览器态只 `o.patch('configs',{json:{[key]:value}})`；`setConfigSection`（写文件）只在桌面 agent 分支 `jP()` 为真时调用。**即面板自带实现不写 config.yaml**。

构建机起真 Mihomo v1.19.34 + 真引擎，逐键 PATCH 实测 20 个键：

| 结果 | 键 |
|---|---|
| v1.0.7 就写回文件（2 个） | `mode` `log-level` |
| 只改运行时、重启回退（12 个） | `allow-lan` `mixed-port` `socks-port` `port` `redir-port` `tproxy-port` `ipv6` `tcp-concurrent` `find-process-mode` `geodata-mode` `bind-address` `interface-name` |
| PATCH 204 但 GET /configs 不回显同名键（4 个，对象/未启用） | `sniffer` `tun` `auto-detect-interface` `routing-mark` `global-client-fingerprint` `unified-delay` |

**修法**：`syncPatchToConfigFile` 从「只同步 mode/log-level」改为把 PATCH 的所有顶层键写回 `config.yaml`（与 Mihomo 运行时替换语义一致），跳过 `external-controller` / `secret`（改了会让引擎控制面 401 自锁）。实证 **19/19 写回 PASS**。另：`PUT /configs?force`、`DELETE /connections` 等面板写操作经反代均为 204/200。

**② 引擎与内核当前用的是哪一个**

- 控制面引擎：自研 Go `openclashd`，版本与 `metadata.json` 强绑定（`-X main.Version=1.0.8`，构建门禁校验），纯静态无 PT_INTERP。
- 代理内核：`bins/mihomo-x86_64` = **Mihomo Meta v1.19.34**（`go1.26.11`、`with_gvisor` tag、2026-11-11 构建、compatible 静态二进制），61,948,030 B。
- 面板：MetaCubeXD **v1.278.0** `compressed-dist.tgz` 内嵌；上游最新 **v1.278.1**（2026-11-30）。

**③ 为什么没有流量进来、iKuai 需要做什么**

`install.sh` / `script/service.sh` 全文确认：插件只启动 mihomo（`-d <data> -f config.yaml -ext-ctl ... -secret ...`）与引擎，**不写任何 iptables/nft/TPROXY/REDIRECT 规则，不改 iKuai 的 DNS 与路由**。默认 `allow-lan: true`、`bind-address: '*'`、`mixed-port 7890` / `socks-port 7891` / `redir-port 7892`，但没有流量被引导到这些端口；且默认 `proxies: []` + `rules: [MATCH,DIRECT]`，进来也全直连。

iKuai 侧三选一：① 客户端显式代理指向 LAN IP:7890 / 7891（最快）；② iKuai 端口分流 / 策略路由把 LAN 网段指向 7892；③ DNS 指向 mihomo DNS 再配合分流。并需先在面板导入订阅、写规则。

**固件能力边界**：解包 `m0658` / `m2245` 两份 rootfs，`usr/lib/iptables/` 里只有 MARK/APPMARK/CONNSECMARK 等，**没有 `libxt_TPROXY.so` / `libxt_REDIRECT.so`**；135 个 `.ko` 里未见 tproxy。自动透明代理在这台裁剪固件上不可靠，优先显式代理或 iKuai 原生分流，不擅自改固件。该结论已写进概览「流量引导」卡片。

**④ 面板能否直接更新**

原来面板是 `//go:embed` 进引擎二进制，只能随整包重发。v1.0.8 改为：`serveDashboard` 优先读 `<DataDir>/webui/mxd/`（存储卷、升级保留），缺失回退 embed；`GET /api/dashboard` 报版本/来源/上游最新版，`POST /api/dashboard/update` 从 GitHub Release 拉 `compressed-dist.tgz` 解压覆盖并写 `version.txt`，`DELETE /api/dashboard` 回退内嵌版；`config.js` 始终服务端注入同源后端地址。实证：embedded 1.278.0 → 在线更新 v1.278.1（`/ui/` 200、config.js 注入在）→ 回退 embedded，全 PASS。**边界**：设备需能访问 `github.com`（构建机可通；设备若不通，查询失败会明确提示并保持内嵌版）。

## 二、页面改造（逐条对应需求）

| 需求 | 落地 |
|---|---|
| 只 MetaCubeXD，不要 YACD | 删 `go/webui/yacd` 目录、`yacdFS`、landing 与概览的 YACD 入口、设置里的默认面板下拉；老 `/yacd*` 链接 302 回 `/ui/`；README 同步 |
| 文件配置多余项去掉 | 删整个表单化「文件配置」页（56 项 schema 视图）与「代理/节点」页；运行时项全交给面板，文件级能力（config.yaml 全文、端口、订阅设置）收进「高级」 |
| 规则可自定义 | 「连接/规则」tab 加自定义规则编辑器，`GET|PUT /api/rules/custom` 写 `config.yaml` 的 `rules`，走 `mihomo -t` 校验 + 备份 + 热重载 |
| 控制面板单独 tab 去掉，从概览跳转 | 删 v1.0.7 的 iframe「控制面板」tab，默认 tab 回到「概览」；概览给「打开控制面板（新窗口）」+「当前窗口跳转」 |
| 启动/停止/重启删减、状态互斥、颜色一致 | 停止态只显示绿色「启动」（`.btn.go`）；运行态只显示红色「停止」（`.btn.danger`）与中性「重启」「重载配置」；顶部状态徽章绿/红同步 |

Nav 从 9 个 tab 减到 6 个：概览 / 订阅 / 连接·规则 / 日志 / 备份 / 高级。概览删掉与面板重复的「快速切换」控件。

## 三、验证（构建机实证）

| 链 | 结果 |
|---|---|
| 后端综合实证 `/root/.hermes/cache/scratch/oc_v108_backend_probe.py` | 8/8 ALL PASS：19/19 键写回、secret 不写回、面板版本查询、在线更新 v1.278.1、回退内嵌、自定义规则落盘 3 条并回读、面板后端端点全 200 |
| 前端真渲染 `/root/.hermes/cache/scratch/ocui_v108_verify.py` | 16/16 ALL PASS：固件全套静态资源 + 真引擎 + Chromium `--dump-dom`，含**两态按钮互斥**（运行态「停止,重启,重载配置」/停止态仅「启动」）、颜色类、tab 结构、YACD 清零、面板跳转、自定义规则区、5 个 API 冒烟 200 |
| Go | `go test ./...` / `go vet ./...` / `go test -race ./...` 全绿；`PT_INTERP` 为空 |
| 出件 | ipk 内无 yacd 文件，`html/index.html` 46,899 B 含 8 处新标记，包内 metadata 与 `bin/openclashd -version` 均 1.0.8 |

## 四、交付物

- `plugins/openclash/metadata.json` 1.0.7 → **1.0.8**；`bins/openclash-x86_64` 静态重编
- 新增 `go/dashboard.go`（面板外部目录/在线更新/自定义规则）；改 `api.go`（通用同步 + 路由 + hDashboards）、`proxy.go`（serveDashboard 外部优先 + 去 YACD + landing）、`main.go`、`store.go`、`html/index.html`、`README.md`
- 出件 `/opt/ikuai4-plugins/output-openclash-v1.0.8/`；push 后 CI 发布 gh-pages，设备 `upgrade_online` 升级（`upgradetype=upgrade`，保留配置）
- 工作区副本 `/opt/ikuai4/openclash/`

## 五、未覆盖 / 边界

- 构建机是「真内核 + 真引擎 + 真浏览器 + 固件静态资源镜像」的本地等价环境，**不是真机**；真机上 `plugin_proxy` 前缀、浏览器缓存强刷、面板在线更新的 `github.com` 可达性需设备侧复核。
- 透明代理流量引导**未在本版实现**（固件缺 TPROXY/REDIRECT 用户态模块），只给结论与三条可执行路径，不擅改固件。
- 面板在线更新依赖设备能访问 `github.com`；不通时保持内嵌 1.278.0，页面明确提示。
- `external-controller` / `secret` 不在面板里改（会自锁控制面），由插件固定。
