# NetLoom MCP 与条件抓包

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
