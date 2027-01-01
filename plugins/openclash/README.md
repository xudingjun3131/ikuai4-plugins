# OpenClash for iKuai OS V4

内置 Mihomo(Clash.Meta) 内核 + 双 Dashboard 的 iKuai 插件，前后端都在插件包里，不依赖外部服务。

## 组成

| 部分 | 说明 |
| --- | --- |
| `bins/mihomo-x86_64` | MetaCubeX/mihomo v1.19.34 `compatible` 静态二进制（PT_INTERP 为空） |
| `bins/openclash-x86_64` | Go 静态控制面 `openclashd`（`CGO_ENABLED=0`），版本由 `-X main.Version` 注入 |
| `go/webui/mxd` | MetaCubeXD v1.278.0 `compressed-dist.tgz` 解包内容 |
| `html/index.html` | 插件管理页（订阅 / 配置 / 代理 / 连接 / 日志 / 备份 / 高级） |
| `script/service.sh` | 框架服务契约：start / stop / restart / reload / show / set_auto_start / set_ports / refresh_sub |
| `install.sh` | 建立 www / function 软链；升级保留 `$EXT_PLUGIN_CONFIG_DIR/openclash` |

两个 Dashboard 都编译进 `openclashd`（`//go:embed all:webui`），运行时无需落盘静态资源。

## 请求链路

```
浏览器 ──/plugin_proxy/openclash/──> OpenResty ──127.0.0.1:19091──> openclashd
                                          │
                                          ├─ /ui/*            → MetaCubeXD（内嵌静态）
                                          ├─ /api/*           → 控制面 REST API
                                          └─ /clash/*         → ReverseProxy → 127.0.0.1:9090（Mihomo RESTful）
                                                               Authorization 在代理层注入，密钥不出现在前端
```

- `openclashd` 用端口文件 `/tmp/iktmp/plugin_web/openclash` 告诉固件同源代理目标端口。
- 管理口在新固件（`BUILD_DATE >= 202611181800`）只绑 `127.0.0.1`，旧固件绑 `0.0.0.0`。
- 内核以 `-ext-ctl 127.0.0.1:9090 -secret <随机>` 启动，覆盖 config.yaml 里的同名项，避免用户改配置后控制面失联。
- MetaCubeXD 的 `config.js` 在服务端注入同源后端地址，打开面板免配置；v1.0.8 起只保留 MetaCubeXD，不再内置 YACD。
- 面板可在线更新：引擎从上游 GitHub Release 拉 `compressed-dist.tgz` 解压到 `<DataDir>/webui/mxd/`（存储卷、升级保留），`serveDashboard` 优先读外部目录、缺失回退内嵌；`DELETE /api/dashboard` 可回退。
- 面板 `PATCH /configs` 的运行时键由引擎同步写回 `config.yaml`（`external-controller` / `secret` 跳过），重启不回退。自定义规则走 `GET|PUT /api/rules/custom` 写 `rules` 并热重载。

## 功能

- 订阅：多条订阅、单条/全量更新、启用开关、转换模板（订阅级 + 全局）、UA、定时自动更新（分钟）、更新结果与节点/组/规则计数回显。
- 订阅合并：只覆盖 `proxies / proxy-groups / rules / rule-providers / proxy-providers / sub-rules`，保留本地端口、DNS、TUN、`external-controller`、`secret`。无组时自动合成 `PROXY` select 组。
- 配置：原样编辑 YAML、调用内核 `-t` 实跑校验、通过后备份旧配置（`config.yaml.bak`）并热重载（`PUT /configs`），失败不落盘。
- 常用设置：混合 / SOCKS / 重定向端口、allow-lan、运行模式、日志等级。
- 代理组：列出 Selector / URLTest / Fallback / LoadBalance / Relay 组，点节点切换，组延迟测试。
- 连接与规则：连接列表、单条/全部断开、规则表。
- 日志：内核 / 引擎日志尾部 N 行。
- 备份恢复：tar.gz（config.yaml / .bak / subscriptions.json / settings.json），服务端 `Content-Disposition: attachment`，恢复后自动重载。
- 高级：默认面板、自动更新间隔、全局转换模板、UA、管理口/内核控制口（写 ports.conf 后重启）。

## 构建

```bash
cd go
export PATH=/usr/local/go/bin:$PATH
go mod tidy
make build-go          # VERSION 从 ../metadata.json 单点读取，输出 ../bins/openclash-x86_64
cd ../..               # 回到插件仓根
python3 build.py .verify-oneplug .verify-out    # 单插件打包（第一个参数是插件父目录）
```

发布门禁（来自 `references/plugin-release-verification.md`）：

1. `check_elf_interp()` 拒绝带 `ld-linux` PT_INTERP 的 glibc 动态二进制。
2. `validate_metadata()` 拒绝 releasenotes/upgradetype 里的裸双引号 / 反斜杠 / 换行 / 反引号 / `$`。
3. `check_engine_version()` 比对二进制内 `-X main.Version=<ver>` 与 `metadata.version`，不一致直接 `exit 1`。
4. 单插件 `plugins.json` 只含该插件，不投到工作区根目录。

## 版本

- 1.0.8 — 只保留 MetaCubeXD；面板配置写回 config.yaml、面板在线更新、自定义规则、概览按钮状态互斥、流量引导说明。前端撤销独立控制面板 tab，概览跳转。
- 1.0.0 — 首个版本：`mihomo v1.19.34` + `MetaCubeXD v1.278.0` + `YACD v0.3.8`，x86_64。
- 仅 `arch: ["x86_64"]`；arm64 / mipsle 需要对应架构的 mihomo 静态二进制与 `bin` 映射后另行发布。

## v1.0.35.0 — nftables 原生适配 + MetaCubeXD v1.281.1

- `script/transparent_nft.sh`：内核已支持 nf_tables + nft_* 模块与 `/usr/sbin/nft v1.0.6`，优先用 `table ip openclash` 下发 NAT PREROUTING(-100) / FILTER PREROUTING(-150) 链，实现 DNAT/REDIRECT、TPROXY+mark、socket transparent/wildcard 回程排除、LAN 源与 BYPASS 收敛、WAN/自身 IP guard；自动加载 `/lib/modules/5.10.194/nft/*.ko`，旧内核自动回退 iptables-legacy，可用 `OC_FW_BACKEND=iptables|nftables|auto` 覆盖。状态输出 `firewall_backend`、`nft_rules`。
- MetaCubeXD 内嵌升级到上游最新 `v1.281.1`（`go/webui/mxd`），`dashboardBootstrap` 把面板顶部「面板版本」在线检查/升级按钮桥接到插件 `/api/dashboard` 与 `/api/dashboard/update`（CDN 优先、GitHub 回退、SHA256 校验、原子换入 `<DataDir>/webui/mxd`），解决过去拦截 GitHub API 导致面板内无在线更新的问题；内核版本按钮保持不触发危险二进制替换。
- 管理页「流量接管」显示真实防火墙后端，面板在线更新说明同步更新。
