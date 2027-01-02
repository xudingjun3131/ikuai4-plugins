# 出口伪装联动：NetLoom + FakeHTTP + FakeSIP（v1.7.4.3）

## 1. 结论：联合控制放在 NetLoom

三者分工不同：FakeHTTP（TCP 握手伪装，nftables + NFQUEUE 512）与 FakeSIP（UDP
前 5 包注入低 TTL SIP INVITE，AF_PACKET 旁路、不装规则）都是「叶子执行器」，
只负责改首包特征；NetLoom（runhooks）是唯一具备持久服务、UI/REST/MCP、
CA MITM、QUIC 策略、抓包观测与插件同源代理的节点。

因此把联合控制放在 **NetLoom 运维工具箱 →「出口伪装」**（`#tool=camo`），
FakeHTTP / FakeSIP 保持各自独立插件页与配置，由 NetLoom 通过本机
`/usr/ikuai/function/plugin_fakehttp`、`plugin_fakesip` 与 `127.0.0.1` 回环
API 调用，不新增任何监听端口，不碰 WAN 口和 iKuai 自己做出去的 NAT。

## 2. 五类组合场景与落地方式

| 场景 | 落地方式 |
|---|---|
| 1. 全协议出口伪装（TCP→FakeHTTP，UDP→FakeSIP） | `POST /api/egress-camo/apply {mode:"full", preset:"..."}`：FakeHTTP 套用预设并启动；FakeSIP 按同一预设的 IPv4/IPv6/方向写入配置、接口固定为默认路由 WAN 并启用 |
| 2. NetLoom 解密改写 + FakeHTTP 回源伪装 | `mode:"tcp"`（或 `full`）只保留 FakeHTTP；NetLoom 代理/MITM 向远端发起的 TCP 回源经 WAN 命中 FakeHTTP 规则；停掉 FakeSIP 减少无关注入 |
| 3. QUIC 两条腿分流 | `mode:"full", quic_split:true`：FakeSIP 配置 `exclude_ports` 自动加入 443（v1.0.7.8+），UDP/443 留给 NetLoom QUIC 降级策略（尝试把 `quic.enabled/block` 置真）；其余 UDP 仍伪装 SIP。注意 NetLoom QUIC block 只在流量被引到数据面 `udpListen` 时生效，需按 `protocol-platform.md §10` 配 REDIRECT |
| 4. 观测验证闭环 | `POST /api/egress-camo/verify`：汇总 WAN 接口、FakeHTTP 运行/nft 规则、FakeSIP 运行/注入计数/接口/443 排除、NetLoom QUIC 策略，逐项 PASS/FAIL；配合 NetLoom 抓包/会话瀑布/条件抓包做开关 A/B |
| 5. 分设备/分业务编排 | 沿用 OpenClash 1.0.36.0 + NetLoom 1.7.4.1 的单一 NAT 归属（`devices.json` 按 IP+MAC 决定进 NetLoom 还是 OpenClash）；出口统一叠 FakeHTTP + FakeSIP |

## 3. API（复用既有 NetLoom 控制面）

所有端点挂在既有 `/api/...` 下，新固件 API 只绑 `127.0.0.1`（经 OpenResty
`/plugin_proxy/runhooks/` 校验 sess_key 后转发），**不新增端口、不监听 WAN**。

- `GET /api/egress-camo`：返回 `wanIface`、`modes`、`presets`、`fakehttp`、`fakesip`、
  `fakesipConfig`、`quic`、`warnings`、`exposure`。
- `POST /api/egress-camo/apply`：请求体
  `{"mode":"full|tcp|udp|off","preset":"cn_common","exclude_ports":[443],"quic_split":true,"autostart":true,"iface":""}`。
  - `mode=full|tcp`：`plugin_fakehttp apply_preset preset=<id> launch=1`（旧版插件自动回退
    `set_config` + `start`）；
  - `mode=full|udp`：`plugin_fakesip start` 后 `PUT 127.0.0.1:<apiPort>/api/config`，
    `enabled=true`、`interfaces=[wanIface]`、方向/协议族跟随预设、写入 `exclude_ports`；
  - `mode=off` / 非对应腿：调用 `stop`。
- `POST /api/egress-camo/verify`：返回 `{ok, checks[], status}`；`required` 未过即 `ok=false`，
  `optional` 项（如 `fakesip_quic_split`、`netloom_quic_block`）单独展示。

## 4. 端口与安全约束

- NetLoom 控制面已在 `internal/api/server.go` 走既有端口；本功能仅注册 handlers，
  不调用 `net.Listen`。
- FakeSIP 管理 API 默认 `127.0.0.1:19092`（service.sh 经 `/plugin_proxy/fakesip` 暴露给 LAN 会话）。
- FakeHTTP 无监听端口。
- 对插件的所有调用均走固定二进制 + 白名单参数（preset 正则、端口 1..65535、iface 正则），
  不经过 shell，避免命令注入。

## 5. 效果边界（诚实说明）

FakeHTTP / FakeSIP 只伪造握手/前几个包，不改载荷、不改 SNI、不加密；实际能否解除
限速取决于运营商 DPI 是否只做首包/五元组浅层分类。`verify` 只能证明本机配置生效、
进程运行、fakesip 注入计数增长与规则存在，不能证明运营商侧一定被骗过。
当前测试机观察「效果不明显」属可能结果，建议在目标线路做开/关 A/B 测速再决定是否常开；
CGNAT/账号总带宽限速、NAT 会话数限制等场景两者均无效。
