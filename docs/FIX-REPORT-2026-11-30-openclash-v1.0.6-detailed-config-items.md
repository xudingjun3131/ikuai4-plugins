# 修复报告 · OpenClash v1.0.6 配置项细化（fake-ip / TUN / 透明代理）与默认不用 fake-ip

角色：运维开发｜触发：管理员「配置尽可能详细，fake-ip，以及 tun，透明模式都要有。最不喜欢 fake-ip 模式」
基线：v1.0.5｜交付：v1.0.6

## 一、结论
配置项由 19 个控件扩到 **56 个**，改为声明式 schema 驱动（`CFG_GROUPS` + 点分路径 + 通用 `pathGet/pathSet/pathDel`），
覆盖 fake-ip 全套、TUN 全套、REDIRECT/TPROXY/iptables 三种透明代理实现与 Sniffer 细节；
并按反馈**默认不使用 fake-ip**（`enhanced-mode` 默认 `redir-host`），提供一键切走按钮。
真 Chromium 14 项判据全过、门禁全过、发布链全过；**真机页面复验待测试，不写 PASS**。

## 二、改动（三文件，纯前端 + 版本号）
- 分组与字段：运行模式与日志等级；核心开关（allow-lan / ipv6 / unify-delay / tcp-concurrent /
  geodata-mode / find-process-mode / auto-detect-interface / routing-mark / global-client-fingerprint /
  profile 两项）；入站与透明代理（mixed-port / port / socks-port / redir-port / tproxy-port /
  bind-address / iptables.enable / iptables.tproxy-port）；DNS 与 fake-ip（enable / enhanced-mode /
  listen / ipv6 / prefer-h3 / use-system-hosts / respect-rules / fake-ip-range / fake-ip-filter /
  fake-ip-filter-mode / default-nameserver / nameserver / fallback / proxy-server-nameserver /
  fallback-filter 两项）；TUN（enable / stack / device / mtu / auto-route / auto-detect-interface /
  strict-route / endpoint-independent-nat / dns-hijack / route-exclude-address /
  route-include-address / include-interface / exclude-interface）；Sniffer（enable /
  override-destination / parse-pure-ip / force-domain / skip-domain / HTTP 嗅探端口 / TLS insecure）。
- 默认不用 fake-ip：`makeCfgForm()` 给 `dns.enhanced-mode` 默认值 `redir-host`；配置未写该键时
  按推荐值展示；顶部状态条绿色显示「未启用 fake-ip」，若当前是 fake-ip 则橙色警示并提供
  「切到 redir-host（不用 fake-ip）并保存」按钮（`disableFakeIp()`：改模式、清 `dns.fake-ip-filter`、
  走完整保存流程）。`fake-ip-range` 等键仍保留可编辑，但 redir-host 下不生效，界面已注明。
- 保存：`saveConfigItems()` 深拷贝 `cfgMap`，按 schema 的点分路径写回，支持 dns/tun/sniffer/
  iptables/profile 嵌套；数字填 0、空文本、空多行 = 删除该键；`pruneEmpty()` 清理空嵌套对象；
  未列出的复杂键（`dns.nameserver-policy`、`proxies`、`rules`、`secret`、tun 下未知键）原样保留。
  后端 `PUT /api/config` 照旧做内核 `-t` 校验、备份 `config.yaml.bak`、热重载。
- 保留：v1.0.5 三模式即时切换、`config.yaml` 原文折叠高级入口，以及 v1.0.2~v1.0.4 的全部修复。
- metadata `1.0.5 → 1.0.6`，releasenotes 重写（过禁字符门禁）；按 version-gate 重编 Go 引擎内嵌 1.0.6（Go 源码未改）。

## 三、验证（构建机）
| 项 | 结果 |
| --- | --- |
| 真 Chromium + 固件自带 Vue 2 / plugin.css / element.css，mock 后端跑真实 Vue 方法 | **14/14 PASS** |
| 默认 fake-ip 口径 | 配置未写 enhanced-mode 时表单为 `redir-host`、状态条为绿色 ok |
| 规模 | `cfgFieldCount=56`、DOM 56 个 label、56 个控件 |
| 覆盖 | fake-ip / TUN（stack、dns-hijack）/ REDIRECT、TPROXY、iptables TPROXY / Sniffer 字段全在 |
| 一键切走 | PUT body 的 `dns.enhanced-mode=redir-host`、`fake-ip-filter` 被删除；`fake-ip-range`、
  `nameserver-policy`、`secret`、`proxies`、`rules`、tun 下未知键全部保留；回读表单为 redir-host |
| 回归 | 三模式按钮仍 3 个且 PATCH `/api/configs` 生效 |
| 嵌套写入 | `tun.stack=gvisor`、`tun.route-exclude-address` 两行数组、`sniffer.sniff.HTTP.ports` 数组、
  `dns.nameserver` 数组均写到正确路径 |
| `parseResp` 七分支 / `go test` / `go vet` / `go test -race` / `bash -n` / HTML 解析 | 全绿 |
| 门禁 A 全量构建 / 门禁 B（隔离副本改 9.9.9） | exit 0 / exit 1 正确拦截 |
| 包内回读 | metadata=1.0.6；index.html 新/旧关键行 18 处、旧能力 11 处、install.sh 与 service.sh 的 BUG-2 修复仍在；二进制内嵌 1.0.6、PT_INTERP=0 |

注：本轮门禁 B 首次与后台构建脚本并发，出现 metadata 竞态（一度被写成 9.9.9）；已还原为 1.0.6，
并改用**隔离副本**重跑门禁 B 得 exit 1，主工作区全程不再被门禁脚本改动。

## 四、发布链四步（线上真值）
- commit `5cbcdfe`（4 文件：bins 重编、index.html、metadata、docs 报告），push `176541b..5cbcdfe main -> main`。
- CI run `46429647697` head_sha `5cbcdfe` **completed success**；gh-pages deploy `29aba44`，message 内 head_sha = `5cbcdfe56caa6fe1a8a88eaf5fbd2f759ef64307`。
- GitHub API `contents/plugins.json?ref=gh-pages`（raw 绕 CDN）：openclash **version 1.0.6 / build 202611301334 / upgradetype upgrade**；`contents/ipk` 有同名 ipk。
- 站点 CDN `xudingjun3131.github.io` 连探 7 次仍 404（Pages CDN 传播滞后，历史多次出现），改用
  `raw.githubusercontent.com/.../gh-pages/ipk/...` 下载成功 **28,751,885 B，md5 `ef42f26edd9719ac005abb852693d5ed`**，
  解包复核 metadata=1.0.6、releasenotes 含 56 项与默认不用 fake-ip、index.html 关键行命中、二进制内嵌 1.0.6 且 PT_INTERP=0。
  该 raw 包已同步 server `/opt/ikuai4`；设备按清单拼站点 URL 时需等 CDN 同步完成再升级。

## 五、交接测试（真机复验式）
1. 更新软件源 → 升级到 1.0.5 → 1.0.6（保留配置），确认 `show.version=1.0.6`、订阅条数不变。
2. 配置页应显示 56 个配置项与三模式按钮；顶部状态条对 fake-ip 的显示与实际 `dns.enhanced-mode` 一致。
3. 若当前是 fake-ip，点「切到 redir-host」→ 确认 `-t` 校验通过、`/api/config` 读回
   `enhanced-mode=redir-host`、`fake-ip-filter` 已删、`proxies/rules/secret` 不丢。
4. 改 `tun.stack`、`tun.route-exclude-address`（两行）、`sniffer.sniff.HTTP.ports`、`nameserver` →
   保存 → 读回 YAML 确认嵌套路径与数组正确。
5. 回归三模式切换、原文折叠编辑、502 中文提示、开关与三按钮同行、长列表滚动。

## 六、边界
- 未真机刷入 1.0.6、未做浏览器点击复验；**不写 PASS / 不写整版签收**。
- 保存表单走 `PUT /api/config` 全量 map 回写，`yaml.Marshal` 会规范化键顺序并丢注释（既有边界）。
- 未改固件、未刷机、未动 WAN/激活字节；本轮对设备零写操作。
