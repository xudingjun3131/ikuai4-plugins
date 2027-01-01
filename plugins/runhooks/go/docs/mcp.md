# NetLoom MCP 与条件抓包

## 规则粘贴导入（v1.2.1.0）

规则页新增「粘贴」按钮：JSON / YAML 自动识别，支持单条规则、规则数组、rules 包装对象，以及外部工具规则导出包（paths/host/method/regrexPath/regularAction 结构）。REST：`POST /api/rules/import`（body `{format:"auto", text:...}`）；MCP 工具 `import_rules` 同能力（共 26 工具）。

- `modifyBody` → body_replace：`matchKey`→from、`modifyValue`→to、`mode=regular`→regex 执行；正则里的 PCRE 风格 `\uXXXX`、`\/` 转义自动翻译为 RE2，编译失败回退字面量。
- `modifyHeader` → header（set/remove）。
- `paths[].host/method` → match；带 scheme 的 `regrexPath` 拆出路径部分，纯通配视为不限路径。
- 缺 `enabled` 默认启用；缺 `id` 自动 `imp-*`；`sub-*` id 拒绝（订阅管理）。
- 引擎 `body_replace` 新增 `regex` 字段，默认关闭（完全兼容旧行为）。

## API 密钥（v1.1.49.9）

引擎支持 API Key 鉴权，供 AI 客户端从局域网直接调 MCP / REST：

- **生成入口**：插件页 → 运维工具箱 → 「API 密钥」tab（生成/列表/吊销；明文只在生成时显示一次，引擎侧只落 sha256）。REST：`POST /api/auth/keys {"name":...}` → `{key, token}`，`GET /api/auth/keys`，`DELETE /api/auth/keys/<id>`。
- **LAN 控制 API**：service.sh 启动时自动加 `-api-lan-addr <lan1>:18061`（绑 lan1 真实 IP，禁 0.0.0.0）。该监听**严格门禁**：`X-Plugin-Proxy: 1`（固件会话）与本机来源放行；`/api/health` 豁免；其余请求必须带 `Authorization: Bearer <key>` 或 `X-API-Key: <key>`，无 key 一律 401（不 fail-open，一个 key 都没有时也先去 UI 生成）。
- **密钥管理端点** `/api/auth/keys*` 拒绝纯 API-Key 调用（403，防自我提权）——管理只留给固件会话/本机。
- **MCP**：`http://<lan1-IP>:18061/mcp` 带上述头即可；**REST 同理**（规则/订阅/脚本/条件抓包全部可由 AI 远程维护）。MCP 维护工具：`upsert_rule` / `delete_rule` / `set_rule_enabled`、`list_script_templates` / `apply_script_template` / `add_script` / `get_script` / `list_scripts` / `remove_script`（共 25 工具）。

Hermes 配置示例：

```yaml
mcp_servers:
  netloom:
    url: "http://192.168.9.1:18061/mcp"
    headers:
      Host: "localhost"
      Authorization: "Bearer nlk_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
    timeout: 180
    connect_timeout: 30
```

curl 验证：

```bash
curl -s http://192.168.9.1:18061/mcp \
  -H "X-API-Key: nlk_..." \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"probe","version":"0"}}}'
```

## 接入（2026-12-11 真机实测口径）

### 经 iKuai 插件代理（推荐，实测可用）

`http://<设备IP>/plugin_proxy/runhooks/mcp`，沿用固件会话鉴权。

**客户端必须把 `Host` 头覆盖为 `localhost` 或 `127.0.0.1`**，否则返回 403 `invalid Host header`（引擎 Host 白名单仅接受 localhost/127.0.0.1）。curl 验证：

```bash
curl -s http://192.168.9.1/plugin_proxy/runhooks/mcp \
  -H 'Host: localhost' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"probe","version":"0"}}}'
```

Hermes 配置示例（HTTP 传输支持 `headers`）：

```yaml
mcp_servers:
  netloom:
    url: "http://192.168.9.1/plugin_proxy/runhooks/mcp"
    headers:
      Host: "localhost"
    timeout: 180
    connect_timeout: 30
```

### 直连引擎端口

新版固件（4.0.318 Build202612111641）插件 API 只绑 `127.0.0.1`，经 OpenResty 同源代理对外；引擎实际端口 PROXY `18060` / TRANSPARENT `18062` / API `18061`。旧文档写的 `http://<lan1-IP>:18081/mcp` 直连在当前固件不可达（ConnectionRefused），不要照抄。

### stdio

在设备上执行 `runhooks -mcp-stdio`；需保留原 `-data-dir`、`-scope-file`、`-devices-file` 参数。

REST 同样走代理前缀：`/plugin_proxy/runhooks/api/capture/policy`、`/plugin_proxy/runhooks/api/flows`。不要把管理口做公网 NAT。

## MCP 工具

- 流量：`list_flows`、`get_flow`、`clear_flows`、`set_capture_paused`
- 条件抓包：`get_capture_policy`、`set_capture_policy`、`list_devices`
- 规则：`list_rules`、`add_host_block_rule`
- 订阅：`list_subscriptions`、`add_subscription`、`set_subscription`、`update_subscription`、`remove_subscription`
- 需求组：`list_groups`、`get_group`、`create_group`、`update_group`、`delete_group`、`set_group_enabled`、`add_group_domains`、`remove_group_domains`
- 需求组 Git 同步：`get_group_git_sync`、`set_group_git_sync`、`run_group_git_sync`
- 调试：`rest_send`、`rest_from_flow`

`list_flows` 支持 `device`、`rule_id`、`subscription_id`，返回每条流量的 `attribution.device`、`attribution.rule_ids`、`attribution.subscription_ids`。

## 需求组（groups）

`capture_policy.domains` / `capture_policy.groups` 是需求组算出来的派生值：`groups.Store` 把已启用（`enabled=true`）的组按「组内 AND、组间 OR」合并后，先同步解密范围（`ApplyScope`）、引流设备（`ApplyDevices`）、订阅激活，最后才写 `capture.Config`。因此**改这两个字段唯一正确的入口是需求组工具**，直接 `set_capture_policy` 会被组重放覆盖。需求组工具写成功即生效，无需重启引擎。

- `list_groups`：列出全部组（含实时错误 `errors`）、合并后的 `effective` 条件与 `known_devices`。
- `get_group {id}`：单组 + 错误。
- `create_group`：建组。`enabled` 省略默认 `true`；填了 `domains` 且没给 `domain_mode` 时自动按「仅这些域名」（`only`）处理。
- `update_group {id, ...}`：局部更新，**未提交字段保持原值**，显式 `[]`/`""` 才是清空。
- `set_group_enabled {id, enabled}`：勾选/取消勾选。
- `add_group_domains {id, domains}`：追加域名（自动转小写、去重），省略 `domain_mode` 时把组切到 `only`，加完立即进入解密范围与记录白名单。
- `remove_group_domains {id, domains}`：移除域名。
- `delete_group {id}`：删组并重算条件。

组字段：`name`、`enabled`、`rule_ids`、`scripts`、`custom_rule_ids`、`custom_scripts`、`devices`（`[{ip,mac,name}]`）、`domain_mode`（`all` 全部域名 / `only` 仅 `domains`）、`domains`（支持 `*.example.com` / `.example.com`）、`capture_mode`（`proxy_record` 默认 / `proxy_only` 只代理不记录 / `off` 不代理不记录）。

示例：建组并只抓两个域名：

```json
// create_group
{"name": "某 App 抓包", "rule_ids": ["imp-42713540"], "domains": ["api.example.com", "*.example.com"]}
// add_group_domains
{"id": "grp-1a2b3c4d5e", "domains": ["login.example.com"]}
```

注意：`domain_mode` 为 `only` 但 `domains` 为空 = 一个域名都不记录（不是全选）；`domain_mode=all` 时 `domains` 不生效（写入仍会回显 `warnings`）。未启用的组只保存、不参与条件。

## 需求组 Git 仓库同步

需求组可从 Git 仓库同步（纯 Go 实现，设备无需安装 git），仓库约定「一个需求组一个顶层文件夹」：

```
<需求组名称>/group.json   # 组元数据: id / enabled / rule_ids / custom_rule_ids / devices / domain_mode / domains / capture_mode / scripts ...
<需求组名称>/<script>.js  # 该组绑定的脚本, 与文件夹内实际脚本文件一一对应
```

- 文件夹名 = 需求组名称（以文件夹名为准，`group.json` 的 `name` 不一致时回显 warning）。
- 同步时按 `group.json` 的 `id` 匹配已有组（改名后仍更新原组）；没有合法 `id` 时复用本地同名组，或按文件夹名生成确定性 ID。
- 文件夹内 `*.js` 逐个写入脚本库并登记为组脚本；脚本/组配置未变化时不重复写入。
- 上次同步管理的组/脚本记在账本里：仓库里删掉的组会删除；删掉的脚本在不再被任何需求组引用后才从脚本库移除。
- 认证方式：`none`（公开仓库）/ `basic`（用户名 + 密码/访问令牌，HTTPS）/ `ssh`（私钥 PEM 或 OpenSSH 格式，可带口令；地址没带用户名时用配置里的 `username`，默认 `git`）。密钥只写不读，`get_group_git_sync` 只返回 `has_password` / `has_private_key` / `has_passphrase`；更新配置时密钥字段留空表示保持原值。

工具：

- `get_group_git_sync`：读配置（密钥掩码标记）与最近一次同步结果。
- `set_group_git_sync {url?, branch?, auth_type?, username?, password?, private_key?, passphrase?}`：局部更新配置，省略字段保持原值；保存即校验（basic 需用户名+密码，ssh 需可解析的私钥）。
- `run_group_git_sync`：立即拉取仓库并同步，返回 `groups_added/updated/removed`、`scripts_written/removed`、`warnings`、commit。

REST（WebUI 同款）：`GET/PUT /api/groups/git-sync`、`POST /api/groups/git-sync/run`。配置与账本落在 `<dataDir>/git-sync/config.json`（0600）。

## 条件语义

- 不同维度：设备 **AND** 规则 **AND** 订阅。
- 同一维度多个值：OR。
- 空维度：不限制。
- `enabled=false`：不做条件过滤，但仍给新流量记录归属。
- 条件只决定是否保存流量，**不阻断代理转发**，也不影响已有流量。

示例：只保存手机访问命中规则 `r1` 且命中订阅 `sub-123` 的流量：

```json
{
  "enabled": true,
  "devices": [{"ip": "192.168.9.100", "mac": "aa:bb:cc:dd:ee:ff", "name": "手机"}],
  "rule_ids": ["r1"],
  "subscription_ids": ["sub-123"]
}
```

对应 REST：`GET/PUT /api/capture/policy`。查询：`/api/flows?device=手机&rule_id=r1&subscription_id=sub-123`。

设备身份来自插件现有 `devices.json`；IP 可独立匹配，MAC/名称通过该表关联。规则归属来自当前启用的引擎规则链；订阅归属来自启用订阅的适配产物，匹配器仅在订阅变更时重建。


## 协议解密改写平台 MCP 工具（v1.7.3.1）

NetLoom v1.7.3.1 起新增 6 个官方 MCP 工具，接入方式与上文完全一致（Streamable HTTP + 固件会话或 API Key）：

| 工具 | 参数 | 用途 |
|---|---|---|
| `protocol_overview` | 无 | 总览：handler/配额/密钥/流/数据面/QUIC/扩展/能力 |
| `protocol_handler` | `name`、`enabled?`、`maxRps?`、`maxInFlight?`、`resetStats?` | 启停原生处理器、设置限流配额、重置统计 |
| `protocol_key` | `scope?`、`name`、`value?`、`ttlSec?`、`delete?`、`exportWith?`、`importWith?`、`backup?` | 会话密钥读写删与加密备份（PBKDF2+AES-256-GCM） |
| `protocol_spec` | `spec`（协议描述对象） | 新增/更新配置化协议描述并热注册 |
| `protocol_dataplane` | `enabled?`、`tcpListen?`、`udpListen?`、`quic?` | 配置 TCP/UDP 透明数据面与 QUIC 策略（默认关闭） |
| `protocol_crypto` | `op`、`algo`、`data`、`dataEnc?`、`key?`、`keyEnc?`、`iv?`、`ivEnc?`、`outEnc?` | 纯计算加解密诊断 |

对应的 REST 端点全部在 `/api/protocol/*`（16 组路由，含内置管理页 `/api/protocol/ui`），
完整字段、DSL 规范与开发接入示例见 **[protocol-platform.md](protocol-platform.md)**。

> 注意：以上工具仅在运行时 **v1.7.3.1+** 的引擎上可用；旧版（如 1.7.2.50）MCP 工具集不含 `protocol_*`。
