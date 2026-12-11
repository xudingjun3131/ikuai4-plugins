# NetLoom MCP 与条件抓包

## 接入

NetLoom 引擎原生提供 MCP Streamable HTTP：

- 直接 HTTP：`http://<lan1-IP>:18081/mcp`
- 经 iKuai 插件代理：`/plugin_proxy/runhooks/mcp`（沿用固件会话鉴权）
- stdio：在设备上执行 `runhooks -mcp-stdio`；需保留原 `-data-dir`、`-scope-file`、`-devices-file` 参数。

Hermes 配置示例：

```yaml
mcp_servers:
  netloom:
    url: "http://192.168.9.1:18081/mcp"
    timeout: 180
    connect_timeout: 30
```

API 只绑定 lan1 真实 IPv4，禁止改成 `0.0.0.0`，不要把管理口做公网 NAT。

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
