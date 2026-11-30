# 修复报告 · OpenClash v1.0.5 配置页表单化 + 运行模式即时切换

角色：运维开发｜触发：管理员「openclash 的配置不能纯 config.yaml，做一些配置项出来」+「openclash 的配置可以切换代理，全局，规则模式」
基线：v1.0.4（他人提交的滚动修复已上线）｜交付：v1.0.5

## 一、结论
配置页从「裸 config.yaml 文本框 + 4 个端口字段」改成**分组表单（19 个控件）**，并把运行模式做成**三个按钮，点击即时切换**。原文编辑保留为可折叠的高级入口，不删原有能力。纯前端改动，复用后端已有的 `GET/PUT /api/config` 与 `PATCH /api/configs`，未改 Go 源码。构建机 11 项判据全过、发布链全过；**真机页面复验待测试，本报告不写 PASS**。

关于「代理 / 全局 / 规则」的口径：Mihomo 只有三种 mode，本版按标准映射实现——
`rule` 规则模式（按规则分流走代理，即口语里的「代理」用法）、`global` 全局模式（全部走代理）、
`direct` 直连模式（不走代理）。三个按钮上都写了中英文与含义。若管理员指的是别的第四种模式，请指出，我再补。

## 二、改动（plugins/openclash，三文件）
- **表单化配置项**（`html/index.html`）：三组——
  - 运行模式：三模式按钮 + 日志等级下拉
  - 入站 / 局域网：`mixed-port`、`port`、`socks-port`、`redir-port`、`tproxy-port`、`bind-address`，以及 `allow-lan`、`ipv6`、`unify-delay`、`tcp-concurrent`、`sniffer.enable`、`tun.enable` 六个开关
  - DNS：`enable`、`enhanced-mode`、`listen`、`fake-ip-range`，`nameserver` / `fallback` 多行列表
- **读取与保存**：`loadConfigItems()` 走 `GET /api/config` 把 YAML map 填进表单（含嵌套 dns/sniffer/tun 与数组转多行）；`saveConfigItems()` 从 `cfgMap` 深拷贝，只覆盖表单列出的键再 `PUT /api/config`，后端照旧做内核 `-t` 校验、备份 `config.yaml.bak`、热重载。**端口填 0/空 = 删除该键**，多行空值 = 删除该数组；`proxies` / `proxy-groups` / `rules` / `secret` / dns 下未知键（如 `nameserver-policy`）全部保留。
- **模式即时切换**：`switchMode(m)` 乐观更新选中态 → `jpost('/api/configs',{mode:m},'PATCH')` 让内核运行时立即生效（v1.0.1 的后端 `syncPatchToConfigFile` 会把 mode 写回 config.yaml）→ 失败回滚选中态并提示。成功后只 `loadStatus()` 回读概览，不重新拉表单，避免 UI 抖动。
- **高级入口**：原 `config.yaml` 全文编辑、仅校验、校验并保存+热重载三按钮收进可折叠卡片，并在提示里写明「直接编辑全文会重写整个 YAML，注释与键顺序可能变化」。
- metadata `1.0.4 → 1.0.5`，releasenotes 重写（过 `validate_metadata` 禁字符门禁）；按 version-gate 重编 Go 引擎内嵌 `1.0.5`（Go 源码未改）。

## 三、验证（构建机，实测）
| 项 | 结果 |
| --- | --- |
| 真 Chromium + 固件自带 Vue 2 / plugin.css / element.css，mock `GET/PUT /api/config` 与 `PATCH /api/configs` 跑真实 Vue 方法 | **11/11 PASS** |
| 表单填充 | `mode=rule`、`mixed_port=7890`、`dns.nameserver` 转两行、`dns.enable/tun.enable` 嵌套布尔正确、`cfgLoaded=true` |
| 三模式按钮 | 3 个、`top` 全 385 同一行；初始 primary 落在「规则模式」 |
| 模式切换 | `PATCH /api/configs` 请求体 `{mode:'global'}`、method=PATCH；选中态与模拟文件 mode 同步为 global；请求失败回滚到 global |
| 全量回写 | `PUT /api/config` 的 body 里 `mode=global`、`mixed-port=7900`、`port` 被删除、`dns.nameserver=['1.1.1.1','9.9.9.9']`、空 `fallback` 被删除；`dns['nameserver-policy']`、`tun.stack='mixed'`、`secret`、`proxies`、`proxy-groups`、`rules` 全部保留 |
| 回归 v1.0.2 `parseResp` 七分支 | 7/7 PASS |
| `go test ./...` / `go vet ./...` / `go test -race ./...` | 全绿 |
| `bash -n` install.sh / service.sh、`HTMLParser` 解析 index.html | 均 OK |
| 门禁 A `python3 build.py plugins <out>` 全量 | exit 0，All plugins built successfully |
| 门禁 B metadata 改 9.9.9 | exit 1，`[version-gate] 拒绝打包`；已还原 1.0.5 |
| ipk 包内 7 项 + 关键行 | 齐；metadata=1.0.5；index.html 21 处新/旧关键行命中（含 v1.0.2 的 BUG-2、v1.0.3 的布局与开关、v1.0.4 的滚动修复）；原 textarea/校验/保存 13 处仍在；install.sh 无条件 start 与 service.sh 端口自愈仍在；二进制内嵌 1.0.5、PT_INTERP=0 |

## 四、发布链四步（线上真值）
- commit `4a993d6`（4 文件：bins 重编、index.html、metadata、docs 报告），push `c371c11..4a993d6 main -> main`。
- CI run `46402051745` head_sha `4a993d6` **completed success**；gh-pages deploy `9223b26`，message 内 head_sha = `4a993d6b0674125594891f228aff916058a52022`。
- GitHub API `contents/plugins.json?ref=gh-pages`（raw 绕 CDN）：openclash **version 1.0.5 / build 202611301040 / upgradetype upgrade**；`contents/ipk` 有同名 ipk。
- 下载线上 `plugin-openclash-x86_64-v1.0.5-Build202611301040.ipk`（28,748,955 B，md5 `4269118b47510dec57b3e4de293f6717`）解包复核：metadata=1.0.5、index.html 表单/模式/历史修复共 27 处关键行命中、install.sh 与 service.sh 的 BUG-2 修复仍在、二进制内嵌 1.0.5 且 PT_INTERP=0。包与本报告已同步 server `/opt/ikuai4`。

## 五、交接测试（真机复验式）
1. 「更新软件源」→ 应见 `newversion=1.0.5` → `upgrade_online` 保留配置升级；确认 `show.version=1.0.5`、`status:1 apiUp:1`，订阅条数与配置锚点未丢，autostart 不变。
2. 打开「配置」页：应看到表单化配置项与三个模式按钮；确认 `config.yaml` 原文编辑区默认折叠，点开仍可用（仅校验 / 校验并保存+热重载）。
3. 依次点「规则 / 全局 / 直连」，每次确认：按钮选中态即时变化、`/clash/configs.mode` 回读等于所点模式、刷新页面后 `/api/config` 的 `mode` 键仍是该值（后端同步写回生效）。
4. 改 `mixed-port`、开关 `allow-lan`、把 `nameserver` 改成两行 → 点「保存并热重载」→ 确认 `-t` 校验通过、`config.yaml.bak` 生成、`/api/config` 读回新值，且 `proxies` / `proxy-groups` / `rules` / `secret` 条数与内容不变。
5. 回归：v1.0.4 长列表滚动、v1.0.3 的开关与三按钮同行、v1.0.2 的 502 中文提示、v1.0.1 的三按钮不误报失败。

任一异常回具体截图与控制台报错。

## 六、边界
- 未真机刷入 1.0.5、未做浏览器点击复验；构建机与发布链全绿只证明包内字节、结构与线上可达性合法。**不写 PASS / 不写整版签收**。
- 保存表单走 `PUT /api/config` 全量 map 回写，`yaml.Marshal` 会规范化键顺序并丢注释（v1.0.1 已记录的既有边界），语义等价、字段不丢；在意注释的用户请用折叠的原文入口。
- 未改固件、未刷机、未动 WAN/激活字节；本轮未对设备做任何写操作。
