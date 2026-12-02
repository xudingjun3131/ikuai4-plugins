# FIX-REPORT — FakeSIP v1.0.2 补齐「开机自启动」选项（与其它插件一致）

- **日期**：2026-12-02
- **指令**：admin「fakesip 这个没有开机自启动选项，和其他插件保持一致」
- **执行**：运维开发
- **插件仓**：`/opt/ikuai4-plugins/plugins/fakesip/`（群聊工作区 `/opt/ikuai4/fakesip/` 存报告与出件）

## 1. 根因：后端本来支持，缺的是 UI 与开机分支

侦察结论：`script/service.sh` **早已有** `set_auto_start()`（写/删 `$DATA_DIR/autostart`）
与 `__show_data()`（回读 `autostart` 字段）；`func_api.sh` 也能分发 `show` / `set_auto_start`。
缺的是两处：

1. `html/index.html` 完全没有开机自启 UI —— 页面只读 `/plugin_proxy/fakesip/api/*`
   引擎内部接口，从不调固件 `/Action/call`，因此 `autostart` 读数与开关都无处落地。
   对照 NetFence（房间视觉母版）：actions 行一个 `.el-checkbox` 复选框 +
   `show TYPE=data` 回填 + `set_auto_start {enabled}` 写入。
2. `install.sh` 的 `install()` **无条件 start**（当时按 BUG-2 纪律「装完拉回运行态」写的），
   框架每次开机跑 `install.sh boot` 时也照样拉起 —— 自启标志对开机行为没有任何作用。
   对照 NetFence/其它插件：`boot` 分支只按 `-f autostart` 拉起。

## 2. 改动（4 个文件）

| 文件 | 变化 |
|---|---|
| `html/index.html` | actions 行新增「开机自启」复选框；运行状态表新增开机自启读数行；新增全局 `call()` 走 `/Action/call`（`func_name=plugin_fakesip`）；`data` 增 `autostart`；`loadAll/created` 调 `loadAuto()`（show TYPE=data 回填）；`setAuto()` 发 `set_auto_start {enabled:1|0}` 并回读 |
| `install.sh` | `install()` 接 `type=${1-boot}`：`boot` 分支只按 autostart 标志拉起，未开启保持停止态；`new/upgrade/reinstall` 仍按 BUG-2 纪律无条件拉回运行态 |
| `metadata.json` | `1.0.1 → 1.0.2`，releasenotes 重写（无裸双引号/反斜杠/换行/反引号/美元符，过发布门禁） |
| `bins/fakesip-x86_64` | 仅为对齐 `check_engine_version` 版本门禁重编：`-ldflags "-X main.Version=1.0.2 -s -w"`，**Go 源码与 7 个 API 端点一行未改** |

**连带修的两处一致性问题**（同文件、同一生命周期，避免新逻辑放大旧缺陷）：
- `install.sh` 旧分发 `case "$1" in uninstall|remove)`：`uninstall.sh` 是 `install.sh` 的软链，
  pgstore 调 `bash uninstall.sh` 时 `$1` 为空 → 落进 `install` 分支把插件**重装一遍**。
  改为按 `BASH_SOURCE` 文件名判定（NetFence 同款），兼容显式 `uninstall|remove` 参数。
- `__uninstall()` 旧版不清安装目录（只清 www/function 软链），改为带路径护栏 `rm -rf "$INSTALL_DIR"`，
  与 NetFence 一致。

## 3. 验证（构建机离线实跑，设备未动）

- `bash -n install.sh` / `bash -n script/service.sh`；HTML 抽出的 `<script>` 过 `node --check`。
- Go：`go test ./... -count=1` / `go vet ./...` / `go test -race ./... -count=1` 全绿；
  引擎 `fakesip 1.0.2`、`PT_INTERP=0`（纯静态）、二进制内嵌 `-X main.Version=1.0.2`。
- `build.py` 打包过 `validate_metadata` 与 `check_engine_version`；包内 metadata 1.0.2 / upgrade /
  releasenotes 无禁用字符 / `bin/fakesipd` 内嵌 1.0.2 三项一致。
- **真 Chromium UI A/B**（真固件 vue/plugin/element + CSS，有状态 `/Action/call` 桩 +
  `/plugin_proxy` 引擎桩）：初始 `autostart=1` → 复选框存在/勾选/表格显示「开启」，
  切换发 `set_auto_start {enabled:0}` 且回读后变未勾选/`vm.autostart=0`；
  初始 `autostart=0` → 未勾选/「关闭」，切换发 `{enabled:1}` 变勾选/1。两向 ALL PASS，console error 0。
- **真框架 chroot**（可写 rootfs 副本 + 真 `func_api.sh`/`ikcommon`）：
  `set_auto_start enabled=1` → 落 `autostart` 文件，`show` 回读 `autostart:1`；
  `enabled=0` → 文件删除，`show` 回读 `autostart:0`。
  `install.sh boot` 无标志 → 引擎 start **0 次**；有标志 → **1 次**；
  `install.sh upgrade` 无标志 → **1 次**（BUG-2 纪律保留）；
  `uninstall.sh` 软链调用 → 安装目录与 www 软链均清除，不再误重装。

## 4. 出件

- 本地：`plugin-fakesip-x86_64-v1.0.2-Build202612020024.ipk`（2,533,xxx B）
- 发布：见下方 CI / gh-pages 复核；`upgradetype=upgrade` 保留配置，订阅/配置不丢。

## 5. 边界（如实标注）

- **真机未验**：本轮未连设备、未刷机、未在设备上安装/升级 fakesip；构建机 PASS ≠ 真机签收。
  测试侧当前在做 Build202612020756 固件的只读侦察，插件自启真机复核需等其窗口。
- **版本必须 bump**：不 bump 则线上同版本、设备不提示更新，用户拿不到修复；bump 后按门禁
  必须重编 Go 二进制（仅注入版本号，逻辑零改动）。
- CI 全量重建会把 `plugins.json` 里所有插件的 build 号刷成同一新时间戳（历史已证），
  与本次改动内容无关；fakesip 之外的插件源码未改。
- 本仓工作树另有 openclash 其它工作线的未提交改动，本轮**只提交 fakesip 4 个文件 + 本报告/脚本**，
  未触碰、未提交他人改动。
- 手机端：本页已带 viewport meta 与三档响应式；开机自启复选框在窄屏随 actions 行换行。

## 6. 发布链复核（CI / gh-pages）

- 提交 `bf4e622`（`c5f7a97`  amend 而来，为把发布复核与 AGENTS 结论一并入仓）（仅 fakesip 4 个文件 + 本报告 + 2 个验证脚本；工作树里 openclash 另一工作线的未提交改动未被触碰）。
- `git push origin main` → `9c39b05..bf4e622`；末次 CI run `46779985912` **completed success**（前一次 `46778951198` 亦 success，但其产物已被末次全量重建覆盖）。
- gh-pages 权威清单（contents API）：**fakesip 1.0.2 / Build202612020035 / upgrade / [x86_64]**，共 31 个插件。
  本次 CI 又是全量重建，`distinct builds` 出现跨分钟边界的两个值（历史已证，与内容无关）；
  raw CDN 仍可能回旧内容，取真值以 contents API 为准。
- 线上 ipk `http=200` 2,533,367 B，md5 `f72d8c314812d434b6ca80490ac39162`（Build202612020035）；
  与本地出件**六个文件逐字节一致**；包内 10 项断言全 PASS（metadata 1.0.2 / upgrade、HTML 复选框与
  `/Action/call`、install.sh boot 分支与 uninstall 判定、引擎内嵌 1.0.2、releasenotes 无禁用字符）。
- 工作区 `/opt/ikuai4/fakesip/` 已放权威 `plugins.json`、最终线上 ipk 与本报告；
  `/opt/ikuai4/openclash/plugins.json` 与 `/opt/ikuai4/netfence/plugins.json` 只同步了 fakesip 条目。
