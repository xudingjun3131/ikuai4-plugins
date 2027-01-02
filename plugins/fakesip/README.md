# FakeSIP 代码分析与 iKuai 插件实现

上游：<https://github.com/MikeWang000000/FakeSIP>（GPLv3，2025, MikeWang000000）
本插件：`plugins/fakesip`，Go 静态二进制重写，版本 1.0.0。

---

## 1. 它到底是什么

`README.md` 一句话：**Disguise your UDP traffic as SIP protocol to evade DPI detection, using Netfilter Queue (NFQUEUE)**。

它**不是** Clash/Mihomo 的 fake-ip DNS 模式，跟 `dns.enhanced-mode: fake-ip` 没有关系。
"FakeSIP" = 伪造 SIP 协议报文。目标是让运营商的 DPI/QoS 设备把一条普通 UDP 流
（QUIC、游戏、代理、大流量下载等常被限速的对象）**误分类成 SIP/VoIP 语音会话**，
从而按语音优先级放行或解除限速。

## 2. 完整数据路径（逐文件读出来的）

```
                        ┌─ nftables: table ip/ip6 fakesip
   内核 netfilter ──────┤   fs_prerouting / fs_postrouting (hook priority mangle-5)
                        │   ├─ drop icmp time-exceeded
                        │   ├─ 排除私有/本地/非 GUA 地址
                        │   └─ fs_rules: meta l4proto udp ct packets 1-5 queue num 513 bypass
                        └──────────────┬─────────────────────────────
                                       │ NFQUEUE (netlink, NFQNL_COPY_PACKET 全包)
                                       ▼
   src/nfqueue.c callback() ── nfq_get_payload / nfq_get_indev / nfq_get_outdev / nfq_get_packet_hw
                                       │ 组装 sockaddr_ll (PACKET_HOST / PACKET_OUTGOING + 目的 MAC)
                                       ▼
   src/rawsend.c fs_rawsend_handle()
     ├─ src/ipv4pkt.c fs_pkt4_parse / ipv6pkt.c fs_pkt6_parse  → saddr/daddr/TTL/udphdr
     ├─ 方向判断 + hop_estimate(TTL) 门控 (-g 关闭, -y 动态提高 TTL)
     ├─ src/payload.c th_payload_get() → 取一份 SIP INVITE (环形链表轮换)
     ├─ send_payload() × g_ctx.repeat:
     │    ├─ ipv4pkt.c fs_pkt4_make / ipv6pkt.c fs_pkt6_make 构造 IP+UDP+SIP, TTL=g_ctx.ttl
     │    ├─ 入站：saddr/daddr 和端口【互换】(反向包), AF_PACKET SOCK_DGRAM 发 (NO_SNAT)
     │    └─ 出站：saddr/daddr 和端口【不变】(同向包), AF_INET(6) SOCK_RAW IPPROTO_RAW 发 (NEED_SNAT)
     │             然后 sendto_snat() 再发一次原包
     └─ return NF_ACCEPT  ← 真实包始终放行, 从不 DROP / 从不改写
```

初始化顺序（`src/mainfun.c main()`）：
`fs_payload_setup` → `fs_srcinfo_setup` → `fs_rawsend_setup` → `fs_nfq_setup` →
`fs_nfrules_setup` → `fs_signal_setup` → `setpriority(-20)` → `fs_nfq_loop()`。

## 3. 关键机制逐条

### 3.1 只处理每条流的前 5 个包
`src/ipv4nft.c` / `ipv6nft.c`：
```
meta l4proto udp ct packets 1-5 queue num 513 bypass
```
iptables 回退（`ipv4ipt.c` / `ipv6ipt.c`）用
`-m connbytes --connbytes 1:5 --connbytes-dir both --connbytes-mode packets`。
**只在连接建立阶段污染 DPI 的分类表**，之后整条流被记住为 SIP，开销极小。
`queue ... bypass` + `nfq_set_queue_flags(NFQA_CFG_F_FAIL_OPEN)`：队列没用户态程序时直接放行，不会断网。

### 3.2 防自造包回环
`src/globvar.c` 默认 `fwmark=0x10000`、`fwmask=fwmark`。
所有 raw socket 经 `rawsock_setup()` 设 `SO_MARK=fwmark` + `SO_PRIORITY=7`；
规则链第一条是 `meta mark and mask == fwmark return`，自己注入的包不会再次入队。
`SO_RCVBUF` 设 128（发送 socket 从不 recv），NFQUEUE 的 netlink fd 用 `SO_RCVBUFFORCE` 提到 1MB。

### 3.3 TTL 是核心
默认 `ttl=3`（`globvar.c`）。伪造包在第 3 跳就被丢弃，**永远到不了对端**，所以不会破坏真实 UDP 通信；
但它**会经过运营商的 DPI 设备**（通常在前几跳），足以让 DPI 给这条五元组打上 SIP 标签。
`hop_estimate(ttl)` 用 64/128/255 反推经过的跳数；`-y <pct>` 把 TTL 动态抬到估算跳数的百分比
（`calc_snd_ttl`），`-g` 禁用跳数估计。
配套地，规则链第一条 drop `icmp type time-exceeded` —— 否则低 TTL 包触发的 ICMP 超时报文会暴露/干扰。

### 3.4 地址排除
IPv4 排除 `0/8 10/8 100.64/10 127/8 169.254/16 172.16/12 192.168/16 224/3`：
PREROUTING 按 **源地址** 排除，POSTROUTING 按 **目的地址** 排除。
IPv6 只放行 `2000::/3`（GUA）。即只对「公网 ↔ 本机」的流量动手。

### 3.5 Payload
`src/payload.c` 的 `sip_fmt` / `sdp_fmt` 生成一份 ~300 字节的 SIP INVITE + SDP：
- 随机 `branch` / `tag` / `Call-ID` / `o=` 会话号，避免被 DPI 用固定指纹反识别；
- 地址用文档网段 `203.0.113.x`（TEST-NET-3）和 `198.51.100.x`（TEST-NET-2）；
- `-u sip:...` 指定 URI，`-b <file>` 直接读二进制当 UDP payload；
- `-b/-u` 可多次指定，`fs_payload_setup()` 建成**环形链表**，`th_payload_get()` 每次取下一份；
  注意 payload 在启动时生成一次，运行时只轮换，**不重新随机**。
- 缓冲上限 `BUFFLEN 1200`。

### 3.6 默认参数（`src/globvar.c`）
| 参数 | 默认 | 含义 |
| --- | --- | --- |
| `nfqnum` | 513 | NFQUEUE 队列号 |
| `fwmark` / `fwmask` | 0x10000 / 同 mark | 防回环 |
| `repeat` | 2 | 每个触发包注入几份 |
| `ttl` | 3 | 伪造包 TTL |
| `inbound` / `outbound` | 都开（未指定 -0/-1 时） | 处理方向 |
| `use_ipv4` / `use_ipv6` | 都开 | 协议族 |
| `dynamic_pct` | 0 | -y 关闭 |
| `nohopest` | 0 | -g 关闭 |

其它：`-a` 全接口（忽略 -i）、`-i` 指定接口、`-d` daemon、`-k` 杀进程、
`-s` 静默、`-w` 日志文件、`-f` 跳过装规则、`-z` 强制 iptables 而非 nft。
`nft --version` 探测失败会自动回退 iptables（`src/nfrules.c nft_is_working()`）。

## 4. 为什么能「解锁运营商限速」

1. 运营商 DPI 对 UDP 常按应用类别做策略：QUIC/视频/下载/P2P 限速，VoIP/SIP 通常保障或至少不劣化。
2. 分类往往在**连接头几个包**完成并缓存到五元组。
3. FakeSIP 恰好在这几个包的时间窗里，用**相同五元组**塞进合法的 SIP INVITE，
   让 DPI 把这条流登记成 SIP 会话；后续真实包沿用该分类。
4. 低 TTL + drop ICMP time-exceeded 保证这些包只是「给 DPI 看的诱饵」，不进对端、不产生副作用。
5. 真实包 NF_ACCEPT 原样放行，所以**不改业务报文、不增加延迟、不做代理**。

局限（代码里看得出的）：只对 UDP 有效；依赖 DPI 会被 SIP 首包「带偏」；
若运营商按五元组之外的特征（包长、时序、加密指纹）分类，或根本不限速 UDP，则无效。
这是**绕过策略**，不是加密或抗封锁，效果必须真机按运营商验证。

## 5. 读代码时发现的几个点（不是缺陷清单，是移植时需要决策的地方）

- `fs_srcinfo_put()`（`src/srcinfo.c`）**在整个仓库里没有任何调用点**，只有
  `fs_srcinfo_get()` 在 `rawsend.c:425` 被调用。因此 `srci` 表恒为空，出站方向的
  hop 估计永远走 `src_ttl=0 → hop_estimate=64` 分支：功能不坏（`-y=0` 时 TTL 仍取 3），
  但 `-y` 动态 TTL 对出站实际不生效。本插件不做这个未完成的机制，改用固定/配置 TTL。
- 出站分支在注入伪装包后，又 `sendto_snat(..., pkt_data, pkt_len)` 手动重发原包，
  而回调同样 `return NF_ACCEPT`。即原包可能发出两份（带 mark 的那份不再入队）。
  本插件是旁路抓包、不接管转发，**不重发原包**，只额外注入伪装包，语义更干净。
- `ipv6pkt.c fs_pkt6_make` 里 `udph->len = udp_payload_size` 未做 `htons`，
  与 IPv4 分支的 `htons` 不一致。本插件两族都按网络字节序写。
- `ipv6nft.c fs_nft6_setup` 里 `fs_execute_command(nft_cmd, 0, nft_conf_buff)` 被执行了**两次**
  （第二次返回值未检查），属于冗余。
- IPv6 解析不处理扩展头（`ip6_nxt != IPPROTO_UDP` 直接跳过），本插件同样简化。
- `check_newest_ver`/`-k` 等与内核模块无关；`fs_kill_running()` 通过遍历 `/proc` 找同名进程。

## 6. 本插件的实现与差异

iKuai 4.0.317 加固固件实测有 `iptables`/`ip6tables`、`libxt_NFQUEUE.so`、
`libnetfilter_queue.so.1`、`libmnl.so.0`、`libnfnetlink.so.0`，**但没有 `libxt_connbytes.so`、
没有 `nft` 命令**，且内核是否内建 `nfnetlink_queue` 无法从静态镜像确认。
直接编译上游 C 版会卡在 `-m connbytes 1:5` 规则装不上。

因此本插件用 **Go 静态二进制（CGO_ENABLED=0）+ AF_PACKET 旁路抓包** 复刻同一机制：

| 上游 | 本插件 | 原因 |
| --- | --- | --- |
| NFQUEUE 拦截 + `ct packets 1-5` | AF_PACKET SOCK_RAW 抓包 + 用户态流表 `FlowTable` 计前 N 包 | 不依赖 connbytes / nfnetlink_queue / 不改防火墙规则，避免与 `ik_core.ko` 的 netfilter hook 冲突 |
| 内核侧 mark 防回环 | 抓包时按「TTL == 配置值 且 payload 与自造的任一份完全相同」跳过 | 旁路看不到 mark；payload + TTL 组合等价 |
| `sendto_snat` 处理 SNAT | 直接复用抓到帧的 L2/L3 五元组 | AF_PACKET 在接口上看到的是 SNAT 之后的真实帧，无需自己处理 |
| 出站重发原包 | 不重发 | 旁路不接管转发 |
| `hop_estimate` / `-y` | 固定 TTL（可配） | 上游该机制出站方向本就未生效（见 §5） |
| `-b` 自定义 payload / `-u` URI | `payload_file` / `sip_uri` 配置项 | 对齐 |
| 命令行 | Web 管理页 + HTTP API + `service.sh` 启停 | iKuai 插件契约 |

保留：只处理 UDP、只处理每流前 5 包、双向注入方向语义（入站反向包/出站同向包）、
私有/非 GUA 地址排除、SIP INVITE 报文格式与随机化、TEST-NET 地址、1200 字节上限、
默认 TTL 3 / repeat 2、真实包不动。

### 文件
```
plugins/fakesip/
  metadata.json            插件清单 (x86_64, upgradetype=upgrade)
  install.sh               装/升级/卸载: 建 www 与 function 软链, 保留 config.json
  script/service.sh        ikcommon 动作分发 + 端口文件 + show 状态
  html/index.html          Vue 2 管理页 (配置/状态/日志)
  bins/fakesip-x86_64      Go 静态引擎 (v1.0.0)
  go/                      Go 源码 + 单元/竞态测试
  logo.png                 占位图标 (非 AI 生成, 可替换)
  NOTICE                   上游致谢与许可证说明
```

### 配置映射（前端 → 引擎 → 上游）
| 前端 | JSON | 上游 |
| --- | --- | --- |
| 监听接口 | `interfaces` | `-i` / `-a` |
| 处理方向 | `direction` | `-0` / `-1` |
| 协议族 | `ipv4` / `ipv6` | `-4` / `-6` |
| 伪装包 TTL | `ttl` | `-t` |
| 每包注入份数 | `repeat` | `-r` |
| 每条流前 N 包 | `max_packets` | `ct packets 1-5` |
| SIP URI | `sip_uri` | `-u` |
| 自定义 payload 文件 | `payload_file` | `-b` |
| 日志级别 | `log_level` | `-s` |

API（只绑回环 127.0.0.1:19092，经固件 `/plugin_proxy/fakesip/api/...` 同源访问）：
`GET/PUT /api/config`、`GET /api/status`、`GET /api/logs?lines=N`、`GET /api/ifaces`、
`GET /api/health`、`POST /api/engine/start|stop`。保存配置后热重载（重启抓包 socket，不重启进程）。
端口文件 `/tmp/iktmp/plugin_web/fakesip` 每次 `show` 重建（RAM 盘会被清理）。

## 7. 验证状态

- `go vet ./...` 通过；`go test ./... -count=1` 与 `go test -race ./... -count=1` 通过。
  用例覆盖：SIP INVITE 格式与 Content-Length、自定义 URI 校验、payload 轮换与自造包识别、
  IPv4/IPv6 帧构造与回读、IP/UDP 校验和、反向包交换、私有网段排除、流表前 N 包与双向归一化、
  配置校验与落盘回读。
- `CGO_ENABLED=0 GOOS=linux GOARCH=amd64` 静态二进制，`PT_INTERP` 无（不依赖 uClibc/glibc 动态加载器）。
- `build.py` 打包 ipk 与 `validate_metadata` / `check_engine_version` 双门禁复核，
  包内 `bin/fakesipd`、`html/index.html`、`html/metadata.json`、`script/service.sh`、`install.sh` 齐备，
  包内 `metadata.version=1.0.0` 与二进制内嵌版本一致。
- **构建机端到端实跑**（`AF_PACKET` 真抓包 + 真注入，非 mock）：引擎启动后
  `/api/health` 报 1.0.0、端口文件写入 19192；发 6 个不同五元组的 UDP 包后
  `flows=6`、`injected=12`（6 流 × repeat 2）、`errors=0`；配置 PUT 改 ttl 后热重载生效并落盘回读；
  非法配置返回 400；`/api/engine/stop` 后 `running=false`。
- **真 Chromium + 固件自带 Vue 2 渲染量测**（本地静态镜像 + 引擎 API 代理）：13 项判据 ALL PASS —
  Vue 挂载无插值残留、配置/状态两卡、保存按钮、接口 chip、原理说明、状态徽章「运行中」、
  引擎返回的接口列表、以及从 Vue 实例读回的 `ttl=3` / `repeat=2` / `direction=both` / `running=true`。
- **未在 iKuai 真机刷入验证**：AF_PACKET 权限、接口名、实际解锁效果都需真机确认；
  引擎启动失败不会拖垮管理页（页面会显示 `last_error`）。

### 3.7 排除端口（v1.0.7.8）
配置项 `exclude_ports`（如 `[443]`）：源或目的端口命中列表的 UDP 流不注入 SIP 伪包。
与 NetLoom 的 QUIC 策略配合做「两条腿分流」：UDP/443 交给 NetLoom `quic.block`
丢首包逼回 TCP/TLS 进入 CA MITM/协议改写，其余 UDP（游戏/语音/普通 UDP）仍由
FakeSIP 伪装成 SIP；两条流表按端口隔离，互不打架。
