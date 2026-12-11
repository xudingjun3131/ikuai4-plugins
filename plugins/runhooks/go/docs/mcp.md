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
- 调试：`rest_send`、`rest_from_flow`

`list_flows` 支持 `device`、`rule_id`、`subscription_id`，返回每条流量的 `attribution.device`、`attribution.rule_ids`、`attribution.subscription_ids`。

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
