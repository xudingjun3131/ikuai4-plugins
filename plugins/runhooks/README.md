# 巡流 NetLoom（runhooks 插件）

## v1.7.3.2（2027-01-01）运维工具箱「使用说明」全面更新

- 运维工具箱「使用说明」新增 7 个卡片：全功能解密改写平台总览、管理页/REST/MCP 入口、原生处理器与 UPM 案例、协议描述 DSL 与 Goja crypto、TCP/UDP 数据面与 QUIC 策略、会话密钥与加密备份、故障排查；hint 同步更新；`npm run build` 出新 bundle `index-Brg3M79_.js`，已升级测试机 `192.168.9.1` 并渲染实测通过。

## 文档入口（v1.7.3.1 起）

- **全功能解密改写平台完整使用说明**：[`go/docs/protocol-platform.md`](go/docs/protocol-platform.md)
  （架构、REST 16 路由、MCP 6 工具、DSL 规范、Goja crypto、Handler/扩展开发、TCP/UDP 数据面、QUIC、密钥备份、配额熔断、UPM 案例、故障排查）
- **MCP 与条件抓包**：[`go/docs/mcp.md`](go/docs/mcp.md)
- **引擎基础使用说明**：[`go/docs/USAGE.md`](go/docs/USAGE.md)
- **QUIC/HTTP3 接入点现状**：[`go/docs/http3-status.md`](go/docs/http3-status.md)
- **内置管理页**：`/api/protocol/ui`（打开 NetLoom 插件页后访问 `/plugin_proxy/runhooks/api/protocol/ui`）

## v1.7.3.1（2027-01-01）全功能解密改写平台完整数据面

- TCP/UDP 透明数据面：`SO_ORIGINAL_DST` 读取 REDIRECT 原始目标，`StreamHandler` / `FrameRelay` / `LengthPrefixCodec` 实际接管私有长连接，未命中透明转发；默认关闭，可热启停。
- QUIC/HTTP3 可插拔接入点：`QUICHandler` 注册表 + `QUICPolicy`（丢首包逼回 TCP/TLS 或交给 QUIC MITM 插件）。
- 扩展注册表：`KeyProvider` / `Signer` / `CodecPlugin`，DSL `keyProvider` / `signer` / `plugin` 字段直接引用。
- DSL 增强：`scriptHook`（Goja 受限 JS 变换）、`extractKey`（多轮握手动态密钥入 KeyStore）。
- MCP 新增 6 工具：`protocol_overview` / `protocol_handler` / `protocol_key` / `protocol_spec` / `protocol_dataplane` / `protocol_crypto`。
- 内置 HTML 管理页 `/api/protocol/ui`；密钥 0600 + AES-256-GCM/PBKDF2 加密备份；处理器 `maxRps`/`maxInFlight` 配额。
- 全量 `go test ./...` 通过，静态门禁通过；已升级测试机 `192.168.9.1`。

## v1.7.3.0（2027-01-01）全功能解密改写平台骨架

- 新增独立包 `internal/protocol/`，引擎核心不再含单个 App 业务代码。
- 原生处理器注册表（panic 隔离 + 失败熔断 + 统计 + 热启停），UPM 从 `internal/proxy` 抽离为 `wasu-upm-native`。
- 通用 crypto 原语：RSA PKCS#1 v1.5（含 512 位）、AES-CBC/ECB/GCM、DES/3DES、国密 SM4-CBC/ECB（国标向量通过）、RC4、XOR、MD5/SHA1/SHA256、HMAC、PBKDF2、base64/hex；会话密钥仓库按设备+域名隔离。
- Goja 受限 `crypto` 绑定（纯计算，无 require/网络/文件）；协议描述 DSL（match → decode → mutate → re-encode → resign）；`/api/protocol/*` REST 管理面。


## v1.1.49.8（2026-12-11）

- 原生 MCP 增加设备/规则/订阅条件抓包、归属查询和订阅 CRUD；`list_flows` 支持三维过滤。
- 不同维度 AND、同维 OR、空维度不限；条件仅控制记录，不阻断转发，关闭过滤仍记录归属。
- 新增 `GET/PUT /api/capture/policy` 与 `/api/flows?device=&rule_id=&subscription_id=`。
- 订阅归属匹配快照只在 `applyAll` 重建，避免逐流解析 JSON/编译正则。
- 接入与示例见 `go/docs/mcp.md`。

## v1.1.27（2026-11-26）
修复「运维工具箱 → 编写」页背景过黑、文字看不清：该子页曾硬编码深黑色底，
与全站浅色主题（深色前景字）冲突。现改为白底/浅灰底 + 深色字，强调色换深色系，
与工具箱其它页一致。纯样式改动，逻辑、API、`data-testid` 不变，升级保留配置。

### 前端改动后的完整发布链
1. 改 `go/web/src/**` → `cd plugins/runhooks/go/web && npm run build`
2. `rm -rf ../internal/webui/dist && mkdir -p ../internal/webui/dist && cp -a dist/. ../internal/webui/dist/`
   （Go `//go:embed all:dist` 读的是 `internal/webui/dist`，不是 `web/dist`）
3. 改 `plugins/runhooks/metadata.json` 的 `version`
4. `cd plugins/runhooks/go && make build-go`（VERSION 单点读 metadata）
5. `cp bin/runhooks ../bins/runhooks-x86_64`（静态门禁：PT_INTERP 必须为空）
6. `python3 build.py <src> <out>`（version-gate 校验引擎内嵌版本 == metadata）

### 本地渲染自测
`dist/index.html` 的资源路径带 `/plugin_proxy/runhooks/` 前缀，静态 server 需剥掉该前缀，
否则 JS 404、React 不挂载。用 `#tool=rest` hash 深链直达「编写」页：
`chromium --headless --no-sandbox --virtual-time-budget=8000 --window-size=1280,900 --screenshot=...`
再用 PIL 主体灰度 + 裁剪放大 tesseract OCR 验证背景与文字可读性。

## v1.1.28（2026-11-26）
修复开启代理后 github.com / v2ex.com / google.com 等站点打不开、x.com 能打开。

- 根因：MITM leaf 证书有效期 24h，但 `Authority.Certificate()` 命中内存缓存直接返回、
  从不检查 `NotAfter`；引擎连续运行超过 24h 后证书全部过期，浏览器报证书错误。
  HSTS 站点不允许「继续前往」故打不开，非 HSTS 站点可手动绕过故看似正常。
- 修复：缓存命中校验剩余有效期，已过期或不足 1h 按需重签，写锁双检防并发；
  未过期仍复用缓存。新增 3 个回归测试（FAIL→PASS 坐实）。
- 自测：`go test ./...`（ca 全绿）、`go vet ./...`、`go test -race ./internal/ca`；
  本机新引擎端到端 `/api/health` 1.1.28、leaf notAfter=now+24h、四域名走代理全通。
- 升级保留配置，规则与订阅不丢。

## v1.1.29（2026-11-26）
界面调整：观测台顶部 ribbon 的「全屏观测台 / 退出全屏」按钮从中间移到最右侧，
排在「CA 证书」之后。纯按钮顺序调整，功能 / `data-testid` / 点击行为不变。
Chromium 真渲染复核 8 个按钮坐标：CA x=1288、全屏 x=1386（最后一个）。升级保留配置。

## v1.1.30（2026-11-28）
设置项整体迁入运维工具箱并做页面适配。

- 原插件页「设置与使用说明」弹窗的 7 组选项全部搬到工具箱新增的「设置」分区，改为
  左分区导航 + 右卡片表单布局；原弹窗 DOM 与悬停展开死 CSS 已删除。
- 固件 API 只在插件页可达，故扩展 postMessage 桥接：`settings-request` 回传配置快照、
  `settings-apply` 按分区白名单保存、`settings-action` 代理即时动作，全部复用原有 Vue 方法。
- 引擎未启动时的离线入口改为先拉起引擎再用 `#tool=settings` 深链进入设置页。
- 自测：`npm run build`（TS + vite）通过；Chromium 真渲染复核 7 分区、快照回填、
  次级工具含「设置」、无 JS 报错；父页面 + iframe 双层环境复核桥接消息
  （`settings-apply(ports/autostart)`、`settings-action(refresh-devices)`）全部到达。
- 升级保留配置，规则与订阅不丢。

## v1.1.31（2026-11-28）
设置项改为运维工具箱横向 tab，并去重。

- 删除 ribbon 顶部「设置」按钮与独立的「设置」聚合页；原设置 7 组拆成横向 tab
  直接挂在工具箱次级工具行，共 12 个 tab（窄屏横向滚动）。
- 「规则订阅」与工具箱原有「订阅」tab 操作同一份订阅数据，判定重复并删除，订阅统一走原 tab。
- 设置内容改单栏卡片布局，去掉左分区导航。
- 修复离线点设置时 `loadInitData` 重写 `uiUrl` 抹掉工具深链的问题（测试侧 ④）：
  `baseUiUrl()` / `toolHash()` 单点计算，深链目标改为 `#tool=service`。
- 自测：Chromium 真渲染 12 横向 tab、订阅仅 1 项、ribbon 设置按钮残留 0、6 分区卡片与
  快照回填正确、桥接消息到位、无 JS 报错；深链三场景回归全 PASS。
- 升级保留配置，规则与订阅不丢。

## v1.1.32（2026-11-28）
运维工具箱横向 tab 按估计使用频次重排（浏览 → 规则 → 订阅 → 观测设备 → 断点改包 → 编写 → 解密范围 → 记录范围 → 网络范围 → 脚本 → 使用说明 → 服务与端口），「服务与端口」固定在最后。仅顺序调整，功能不变。
