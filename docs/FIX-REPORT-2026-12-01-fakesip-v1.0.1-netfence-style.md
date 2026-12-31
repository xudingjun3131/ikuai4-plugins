# FakeSIP v1.0.1 — 页面视觉对齐 NetFence

日期：2026-12-01　需求：admin「fakeip 的页面没有和其他插件页面风格保持一致，参考 netfence」；后续「你 fakeip 继续处理啊」。

## 一、背景与落地确认

上一轮改写被中途切走，未落盘。测试侧前置核对已查证：`git status --porcelain` 两台均空、fakesip html 仍是旧版（`background:#f4f6f9` 灰底、仅引 `vue.js`、10581 B）——**确实未落地**，与自述一致。本轮完成改写并出包。

## 二、差距与改法

| 维度 | v1.0.0（旧） | v1.0.1（对齐 netfence v1.1.3） |
|---|---|---|
| 静态资源 | 仅 `vue.js` | `vue.js` + `plugin.js` + `element.js` + `plugin.css` + `element.css` 全套固件资源 |
| 底色/卡片 | `#f4f6f9` 灰底、圆角 10px、`box-shadow` 浮起 | 白底、无阴影、无圆角卡片 |
| 配色 | 硬编码色值 | `:root` CSS 变量体系（`--fs-*`） |
| 布局 | 两列卡片（配置 / 状态+日志） | header（标题左 + 三个 el-tag 状态 pill 右）→ actions（按钮行 + 完整说明块）→ 五等宽 KPI → 分区标题（主色竖条 + 尾部细线）→ 四个等宽分段 tab → 卡片化面板 / 表格 / 说明块 / 代码块 |
| 间距/响应式 | 无统一刻度、单断点 | 8px 刻度、三档断点（1180 / 820 / 默认） |
| 交互 | 说明单行省略、悬停展开 | 说明块完整展示，无省略无悬停 |

四个 tab：**运行配置 / 运行状态 / 运行日志 / 原理说明**。原「状态卡」的 6 个计数改为 5 个 KPI（抓到帧、UDP 包、已注入、活跃流、发送错误），TTL/份数等移入运行状态表；原理说明新增「前端配置 ↔ 配置键 ↔ 上游参数」对照表。

**功能契约不变**：Vue 绑定 / 方法（`loadAll` `loadConfig` `loadIfaces` `loadStatus` `loadLogs` `save` `ctl` `toggleAll` `toggleIface` `show`）、`/plugin_proxy/fakesip/api` 下的 7 个端点、全部 cfg 字段与热重载行为逐字保留。引擎 Go 源码一行未改（仅版本号注入）。

## 三、验证（构建机实证，非推断）

脚本 `/root/.hermes/cache/scratch/fakesip_ui_verify_v101.py`（可重跑）：本地镜像提供固件全套静态资源，HTTP server 把 `/plugin_proxy/fakesip/api/*` 反代到**真 fakesip 引擎**，Chromium headless `--dump-dom` 真渲染。

| 检查 | 结果 |
|---|---|
| Chromium dump-dom | 18,562 B，Vue 挂载成功（无插值残留） |
| 风格结构 20 项 | 全套静态资源、CSS 变量、白底无阴影、header/三个 el-tag、actions+说明块、五 KPI、分区标题、四等宽 tab、默认 tab=配置且其余隐藏、面板/表格/说明块/代码块、状态表与参数对照表、原理完整、接口 chip、三档响应式、旧灰底阴影已清除 → **20/20 PASS** |
| API 回填 | `ttl=3` / `repeat=2` / `direction=both`、接口列表 5 个、`running=true`、`apiUp=true` |
| API 冒烟（经同源代理） | `/health` `/status` `/config` `/ifaces` `/logs` 五个端点全 HTTP 200，`/health.version=1.0.1` |
| Go 回归 | `go test` / `go vet` / `go test -race` 全绿 |
| 静态门禁 | `PT_INTERP` 为空（纯静态，固件 uClibc 可执行） |

**综合判定 ALL PASS。**

## 四、版本与交付

- `metadata.json` version 1.0.0 → **1.0.1**，releasenotes 说明本次视觉改版与「功能契约不变」
- 引擎 `make`-等价静态重建 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "-X main.Version=1.0.1 -s -w"`；版本门禁（二进制内嵌版本 == metadata）通过
- 出件目录 `/opt/ikuai4-plugins/output-fakesip-v1.0.1/`
- ipk `plugin-fakesip-x86_64-v1.0.1-Build202612010936.ipk`（2,532,796 B，本地 md5 `59532f35867818d5df61db55fb62b683`）
- 包内核对：`html/index.html` 21,944 B 含 13 处新风格标记，`html/metadata.json` version=1.0.1，`bin/fakesipd` 静态 1.0.1
- push 后 CI 全量重建并发布 gh-pages，设备从插件市场升级到 1.0.1（`upgradetype=upgrade`，走保留配置分支）

## 五、未覆盖 / 边界

- 构建机是「真引擎 + 真浏览器 + 固件静态资源镜像」的本地等价环境，**不是真机**。真机上 `plugin_proxy` 前缀转发、`element.js`/`plugin.css` 实际加载、浏览器缓存强刷需设备侧复核。
- 本次只改前端视觉与 DOM 排布，不涉及引擎逻辑；FakeSIP v1.0.0 已真机验收销账的判据 1–5（含真实 UDP 注入 40 条 FAKE 行）不因本次改版重验功能，但页面可用性需真机看一眼。
- 判据 6「实际解锁运营商限速效果」仍不在本轮范围（无限速链路/对照测速环境）。
