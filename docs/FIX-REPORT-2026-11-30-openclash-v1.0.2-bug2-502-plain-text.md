# 修复报告 · OpenClash BUG-2（添加订阅报 SyntaxError Unexpected token p）· v1.0.2

角色：运维开发｜触发：管理员与测试在群内报「openclash 添加订阅报错 / 添加失败: SyntaxError: Unexpected token 'p', "plugin web"... is not valid JSON」
基线：v1.0.1（线上 build 202611291249，设备运行中）｜交付：v1.0.2（线上 build 202611300830）

## 一、结论
报错文本里的 `"plugin web"...` 就是固件 OpenResty 的 `plugin web ui not available: openclash` —— 502 纯文本，不是 JSON。
根因是**升级或引擎停机窗口期端口文件缺失**，叠加**前端无条件把响应当 JSON 解析**。
三处同修后，构建机全项自检全绿、发布链四步全过；**真机复验待测试执行，本报告不写 PASS**。

## 二、根因链（源码级 + 真机状态）
1. 固件 `usr/openresty/lua/webman/plugin_proxy.lua` L37-42：读不到 `/tmp/iktmp/plugin_web/openclash` 时回
   `502 text/plain` + `plugin web ui not available: openclash`；端口文件内容非法则是 `plugin web port invalid`。
2. 前端 `html/index.html` 旧版 `jget` 用 `r.json()`、`jpost` 用 `JSON.parse(t)`，对纯文本直接抛
   `SyntaxError: Unexpected token 'p'` → `addSub()` 的 `.catch` 把它拼成「添加失败: SyntaxError ...」。
   v1.0.1 的 BUG-1 修复只处理了 204/空 body，没覆盖非 JSON 文本。
3. 端口文件为什么会缺：`script/service.sh` 的 `stop()` 会 `rm -f` 它，只在 `start()` 写回；
   `install.sh` 旧版升级分支 `stop` 之后**仅当 autostart 文件存在才 start**。设备
   `plugin_openclash show` 实测 `autostart=0` → 升级到 1.0.1 后引擎是停的、端口文件被删，
   用户此时点「添加订阅」正好命中 502。测试《BLOCKED》报告 §五 也记录过同一形态：
   `install_online` 试探期间 `/api/health` 502 `plugin web ui not available: openclash`。
4. `/tmp/iktmp` 位于 rootfs RAM 盘，运行期被清理同样会让引擎存活但代理 502，旧版无自愈。

本轮真机只读复核（10.10.10.6，登录态）：`show` = `status:1 apiUp:1 coreRunning:1 version:1.0.1
autostart:0 subscriptions:0`；`POST /plugin_proxy/openclash/api/subscriptions` 返回 200 合法 JSON。
即**当前设备已恢复正常**，报错是升级/停机窗口期的瞬时现象，不是持续故障。
复现时创建的那条订阅已 DELETE 清理，订阅列表回到 0 条，现场未留变更。

## 三、修复内容（三处，均在插件范围，不动固件）
- **`html/index.html`**：新增 `parseResp(r)` 统一响应解析，`jget`/`jpost` 都走它。
  204/空 body → `{}`；合法 JSON → 原样返回（**非 2xx 的业务错误 JSON 仍原样返回**，保住
  `addSub()` 里 `!d.ok` 的判断语义）；非 JSON → 抛带 HTTP 状态的中文可读错误，并区分
  「引擎未运行或正在重启」「登录会话失效」「其它非 JSON」。不再出现裸 JS 异常。
- **`install.sh`**：安装/升级完成后**无条件** `plugin_openclash start`，不再依赖 autostart。
  autostart 只决定下次开机是否自启，不该决定升级后是否启动。升级即回到运行态并重建端口文件。
- **`script/service.sh`**：`__show_data()` 开头在 `__alive` 为真时补一次 `__write_port_file`。
  页面 15s 轮询 `show` 会自愈 RAM 盘上被清掉的端口文件；引擎真停时不写，避免代理指向死端口。

版本号 1.0.1 → 1.0.2，`releasenotes` 重写（过 `validate_metadata` 禁字符门禁）。

## 四、自检实测（构建机）
| 项 | 结果 |
| --- | --- |
| 真 Chromium headless 跑 `parseResp` 七分支 | 7/7 PASS：502 两种纯文本均给中文提示、204→{}、200 合法 JSON 原样、200 非法 JSON 带 HTTP 200、200 HTML→会话失效、400 业务错误 JSON 原样返回 |
| Node 22 全局 Response 交叉跑同一函数 | 7/7 PASS（与上逐项一致） |
| `go test ./... -count=1` / `go vet ./...` / `go test -race ./...` | 全绿（Go 源码未改，仅按门禁重编二进制） |
| `bash -n` install.sh / service.sh | 均 OK |
| `make build-go`（CGO_ENABLED=0） | 内嵌 `-X main.Version=1.0.2`，PT_INTERP 段数 0 |
| 门禁 A `python3 build.py plugins build` 全量 | exit 0，All plugins built successfully |
| 门禁 B metadata 改 9.9.9 | exit 1，正确报 `[version-gate] 拒绝打包`；已还原 1.0.2 |
| ipk 包内 7 项结构 | 齐（bin/mihomo、bin/openclashd、html/index.html、html/logo.png、html/metadata.json、install.sh、script/service.sh），无 harness 混入 |
| 包内关键行回读 | metadata=1.0.2；index.html 含 parseResp；install.sh 无条件 start；service.sh 含自愈；二进制内嵌 1.0.2 且与源码逐字节一致、PT_INTERP=0 |

## 五、发布链四步（线上真值）
- commit `3ccdbc8`（5 文件：bins 重编、index.html、install.sh、metadata、service.sh），push `723f7a8..3ccdbc8 main -> main`。
- CI run `46382148301` head_sha `3ccdbc8` **completed success**；gh-pages deploy `6f1aa49`，message 内 head_sha = `3ccdbc83e373a03cc17152b309b1615e55214dbb`。
- GitHub API `contents/plugins.json?ref=gh-pages`（raw 绕 CDN）：30 条，openclash **version 1.0.2 / build 202611300830 / upgradetype upgrade**；`contents/ipk` 有同名 ipk。
- 下载线上 `plugin-openclash-x86_64-v1.0.2-Build202611300830.ipk`（28,745,421 B，md5 `a8438340804cd79b917a1923b0d2c40c`）解包复核，关键四件与二进制版本/静态全部命中，与本地编译产物一致。

## 六、交接测试（真机复验式，未执行不写 PASS）
设备当前 1.0.1 运行、autostart=0、订阅 0 条、配置锚点保留。按序：

1. 点「更新软件源」强刷 → 清单应见 `newversion=1.0.2` → 走 `upgrade_online` 保留配置升级。
2. **验 install.sh 修复**：升级完成后不做任何手工启动，直接 `plugin_openclash show` 应为
   `status:1 apiUp:1 version:1.0.2`；`/plugin_proxy/openclash/api/health` 200；
   `autostart` 仍为 0（保持原值，不该被升级改成 1）。这条是 BUG-2 的主判据。
3. **验前端修复**：执行 `plugin_openclash stop` 制造停机窗口 → 刷新管理页点「添加订阅」填任意 URL
   → 期望提示为可读中文「插件引擎未运行或正在重启…」，**不再出现 `SyntaxError` / `Unexpected token 'p'`**；
   控制台零 JS 报错。
4. `plugin_openclash start` 恢复（或验证 show 自愈：引擎存活时手工删端口文件，15s 内应重建）→
   再点添加订阅应成功返回 200 JSON、列表出现条目；测完删除该测试订阅，订阅数回到 0。
5. 回归不退化：v1.0.1 的 BUG-1 三按钮（setMode / setLogLevel / selectProxy）仍不误报失败、
   mode 刷新不回退；配置与订阅锚点未丢；备份/恢复、日志、代理组选节点正常。

任一异常回具体报错文本与 `/Action/call` 回读结果。异常时保持 1.0.1 可回退（线上旧包仍在 gh-pages）。

## 七、边界
- 未真机刷入 1.0.2，未做 §六 的浏览器点击复验；构建机与发布链全绿只证明包内字节、结构、
  逻辑与线上可达性合法。**不写 PASS / 不写整版签收**。
- 本轮未改固件、未刷机、未动 WAN/激活字节；设备现场仅一次复现 POST + DELETE 清理，已还原。
- `parseResp` 对非 2xx 的合法 JSON 仍原样返回（未改成抛错），避免改变 `addSub` 等调用方既有语义。
