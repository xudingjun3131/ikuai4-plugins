# OpenClash v1.0.9 — 流量引导文案纠正（功能零改动）

日期：2026-12-01　提问：admin「openclash 里面写了三种方法让流量接进来，第二种端口分流，只能外网线路和下一跳网关，要选择哪种方式？」

## 结论

**两种都不要选 —— 在这台设备上都不适用。** v1.0.8 概览里写的「② 在 iKuai 的端口分流 / 策略路由里把 LAN 网段指向 7892」是错的，本版只改这段文案。

## 固件源码证据

- `menu.json`：「端口分流」func_name = **`stream_ipport`**，路径 `/diversionStrategyPortFlow`。
- `usr/ikuai/script/stream_ipport.sh`：
  - `type == 0` → 校验 `interface ifnames_wan or ifnames_vpn or ifnames_gre`（**外网线路**）
  - `type == 1` → 校验 `nexthop ip`（**下一跳网关**）
  - `type=1` 实际动作：`ip rule add from all fwmark <mark> table <mark> prio 15000` + `ip route add default via "$nexthop" table <mark>`
- `usr/ikuai/script/rc` 注释：`iptables -t mangle -A PREROUTING ... -j STREAM_IPPORT_NEW  # 端口分流 标记 connmark`
- i18n 帮助文本明确优先级链：`静态路由 > 域名分流 > 端口分流 > 协议分流 > 多线负载 > 默认网关`

即：端口分流是**多 WAN 策略路由选路**（打 connmark → ip rule/ip route），不是 DNAT/REDIRECT，不能把流量重定向到本机 7892 端口。

| 选项 | 实际行为 | 对 openclash 的结果 |
|---|---|---|
| 外网线路 (type=0) | 匹配流量从指定 WAN/VPN/GRE 口直接发出 | 完全绕过本机 mihomo，等于没走代理 |
| 下一跳网关 (type=1) | `ip route add default via <网关IP>`，把流量交给内网另一台网关设备 | 填 iKuai 自己的 IP 会成环或不生效；`nexthop` 是 IP 不是端口，填不了 7892 |

只有把 mihomo 部署到**另一台旁网关**、由它做透明代理时，才选「下一跳网关」并填那台设备的内网 IP。

## 顺带核实的两个不成立项

- **方法③ DNS 指向**：默认 `config.yaml` 的 `dns` 段只有 `enable` / `enhanced-mode` / `fake-ip-range` / `nameserver`，**没有 `dns.listen`**，mihomo 的 DNS 只服务内部 fake-ip 解析，iKuai 没有可指向的 DNS 端口；且 DNS 只解决域名解析，TCP 流量仍需代理。
- **透明方案**：两份 rootfs 的 `usr/lib/iptables/` 缺 `libxt_TPROXY.so` / `libxt_REDIRECT.so`，内核模块清单里也没有 `tun.ko` / tproxy → REDIRECT、TPROXY、mihomo TUN 三种都不可靠。

**本机形态唯一可行**：客户端显式代理指向 iKuai LAN IP:7890（HTTP/HTTPS 混合）或 7891（SOCKS5），并确认 LAN 到该端口可达。另需先在 MetaCubeXD 面板导入订阅并写规则（默认 `proxies: []` + `MATCH,DIRECT` 全直连）。

## 改动与验证

- 只改 `html/index.html` 概览「流量引导」卡片（把三选一改成准确口径，写明两个选项为何不适用、DNS 与 TUN 边界）；`metadata.json` 1.0.8 → 1.0.9；引擎按版本门禁静态重编 `-X main.Version=1.0.9`。**Go 源码、API、Vue 逻辑零改动。**
- 真 Chromium + 真引擎 + 固件静态资源渲染 18 项全 PASS（含新增两项：「两个选项都不能用在这里」存在、旧「指向 7892」已清零）；5 个 API 冒烟全 200；`node --check` OK；`go test` / `go vet` / `go test -race` 全绿；PT_INTERP 为空。
- 包内核对：新文案命中、`指向 7892` 计数 0、包内 metadata 与 `bin/openclashd -version` 均 1.0.9。

## 交付

- 出件 `/opt/ikuai4-plugins/output-openclash-v1.0.9/`，push 后 CI 发布 gh-pages，设备 `upgrade_online` 升级（`upgradetype=upgrade`，保留配置）
- 工作区副本 `/opt/ikuai4/openclash/`

## 边界

构建机实证基于固件解包源码，未在真机点端口分流页面；设备侧若要全局透明代理需另加旁网关设备或改固件内核模块，本版不涉及。
