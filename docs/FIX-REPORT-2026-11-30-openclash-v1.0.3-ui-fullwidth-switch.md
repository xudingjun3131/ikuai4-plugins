# 修复报告 · OpenClash v1.0.3 界面布局（平铺盛满左右 / 操作按钮不换行 / 启用改滑动开关）

角色：运维开发｜触发：管理员「订阅列表的操作三个按钮都换行了，可以把整个 openclash 的页面平铺盛满左右」+「启用开和关改成一个左右按钮绿色和红色分别表示开和关的状态」
基线：v1.0.2（设备已在运行，autostart=0，订阅 2 条）｜交付：v1.0.3

## 一、结论
三条界面诉求全部落地，纯前端改动，不动后端与固件。真 Chromium 加载**固件自带 Vue 2 与真实 CSS** 在 1920 / 1280 / 1024 三种视口量测全过；构建门禁、包内回读、发布链全过。**真机页面点击复验待测试，本报告不写 PASS**。

## 二、改动（均在 plugins/openclash，三文件）
- **页面平铺**：`.oc-wrap` 由 `max-width:1180px;margin:0 auto` 改为 `max-width:none;width:100%;margin:0`，宽屏不再两侧留白。
- **操作按钮不换行**：操作列表头 `width:200px` → `238px`，操作单元格改为 `.ops`（`display:flex;gap:6px;flex-wrap:nowrap`，按钮 `padding:6px 10px` 且 `flex:0 0 auto`），另给 `td button.btn{white-space:nowrap}` 兜底其它表格。
- **启用改左右滑动开关**：原文字按钮「开/关」换成 52×26 的 `.sw` 开关——绿色 `#22a06b` 代表开（圆形滑块靠右 29px、左侧显示「开」），红色 `#d9453d` 代表关（滑块靠左 3px、右侧显示「关」）；带 `aria-pressed` 与中文 title。
- **点击即时反馈**：`toggleSub()` 先乐观翻转 `s.enabled` 再发 PUT，成功 `loadSubs()` 回读，失败回滚原值并 `note('修改失败: …')`，避免开关点下去要等请求回来才变色。
- metadata `1.0.2 → 1.0.3`，releasenotes 重写（过 `validate_metadata` 禁字符门禁）；按 version-gate 重编 Go 引擎内嵌 `1.0.3`（源码未改）。

## 三、验证（构建机，实测）
| 项 | 结果 |
| --- | --- |
| 真 Chromium + 固件真实 vue.js / plugin.js / element.js / plugin.css / element.css，注入两条订阅后量测 DOM | 1920 视口：`wrapW=1920 wrapL=0 wrapR=1920`；三个操作按钮 `top=[601,601,601]` 同一行；开关 `开=rgb(34,160,107)` / `关=rgb(217,69,61)`；滑块 `29px` / `3px`；文字显示与隐藏正确；Vue 实例存在且模板编译正常 |
| 窄屏回归 1280 / 1024 | 容器宽度均等于视口全宽；三按钮 top 分别 `[601,601,601]` / `[622,622,622]` 同一行；绿红与滑块位置不变 |
| Node 验 `toggleSub` | 7/7 PASS：成功场景即时翻转、PUT 带 enabled=true、method=PUT、loadSubs 调用；失败场景即时翻转后回滚、提示「修改失败」 |
| 回归 v1.0.2 `parseResp` 七分支 | 7/7 PASS（502 纯文本 / 204 空 / 合法 JSON / 非法 JSON / HTML / 400 业务错误） |
| `go test ./...` / `go vet ./...` / `go test -race ./...` | 全绿 |
| `bash -n` install.sh / service.sh、`HTMLParser` 解析 index.html | 均 OK |
| 门禁 A `python3 build.py plugins <out>` 全量 | exit 0，All plugins built successfully |
| 门禁 B metadata 改 9.9.9 | exit 1，`[version-gate] 拒绝打包`；已还原 1.0.3 |
| ipk 包内 7 项结构 + 关键行回读 | 齐；metadata=1.0.3；index.html 含 `max-width:none` / `.ops` / `.sw` / `parseResp`；install.sh 无条件 start 与 service.sh 端口自愈仍在；二进制内嵌 1.0.3、PT_INTERP=0 |

## 四、发布链四步（线上真值）
- commit `f7d8164`（4 文件：bins 重编、index.html、metadata、docs 报告），push `a2479b2..f7d8164 main -> main`。
- CI run `46387204057` head_sha `f7d8164` **completed success**；gh-pages deploy `e7335f2`，message 内 head_sha = `f7d81644beb1a07c52f7baae972f9f153b4b59fa`。
- GitHub API `contents/plugins.json?ref=gh-pages`（raw 绕 CDN）：openclash **version 1.0.3 / build 202611300905 / upgradetype upgrade**；`contents/ipk` 有同名 ipk。
- 下载线上 `plugin-openclash-x86_64-v1.0.3-Build202611300905.ipk`（28,746,126 B，md5 `274453aa86a03a786584d0ea34b918f7`；CDN 首探 404、第 4 次 200，与历史 Pages 缓存滞后一致）解包复核：metadata=1.0.3、index.html 布局关键行 10 处命中、BUG-2 两处修复仍在、二进制内嵌 1.0.3 且 PT_INTERP=0。包与本报告已同步 server `/opt/ikuai4`。

## 五、交接测试（真机复验式）
设备当前 1.0.2 运行、autostart=0、订阅 2 条。按序：

1. 「更新软件源」→ 应见 `newversion=1.0.3` → `upgrade_online` 保留配置升级，确认 `show.version=1.0.3` 且 `status:1 apiUp:1`、订阅条数仍为 2、autostart 仍为 0（v1.0.2 的 install.sh 修复不回归）。
2. 打开插件管理页：宽屏（含 1920）下内容应铺满左右、无两侧大片留白。
3. 「订阅」页：三条订阅行的「更新 / 编辑 / 删除」应在同一行；启用列应显示绿(开)/红(关)滑动开关，点击即时变色并回读生效（`toggleSub` PUT 后列表刷新）。
4. 在 1280、1024 宽度下重复 2/3，确认不换行。
5. 回归 v1.0.1 的 mode 三按钮与 v1.0.2 的 502 中文提示（stop 制造窗口点添加订阅，不再出现 SyntaxError）。

任一异常回具体截图与控制台报错。

## 六、边界
- 未真机刷入 1.0.3、未做浏览器点击复验；构建机与发布链全绿只证明包内字节、结构与线上可达性合法。**不写 PASS / 不写整版签收**。
- 未改固件、未刷机、未动 WAN/激活字节；本轮未对设备做任何写操作，设备保持 1.0.2 运行、订阅 2 条。
