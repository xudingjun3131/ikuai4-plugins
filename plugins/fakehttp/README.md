FakeHTTP v0.9.18 —— 将 TCP 连接伪装成 HTTP 流量以规避 DPI。

上游项目：https://github.com/MikeWang000000/FakeHTTP

原理：通过 nftables（新版默认，无需 -z）或 iptables 将 SYN 包送入 NFQUEUE，
由 fakehttp 生成伪装 HTTP/HTTPS 握手报文；仅一端运行即可，不需要对端配合。

安装后配置：
- 伪装域名（FAKEHTTP_HOST）：默认 www.example.com，建议改成常见大站域名
- 网卡接口（FAKEHTTP_IFACE）：留空自动取默认路由接口（通常是 wan1 对应的 eth1）
- IPv4/IPv6、入站/出站按需开启

注意：
- 依赖内核 NFQUEUE 支持（nft_queue / nfnetlink_queue）与 nft >= 0.9.6
- 不能同时运行多个 fakehttp 实例
- 日志写入 log/run.log，可用 -s 静默模式避免写满存储

内置场景预设（即插即用，页面一键套用，不修改网卡接口）：
- 国内通用（推荐）：www.baidu.com，IPv4，入站+出站
- 国内仅出站：www.qq.com，IPv4，仅出站（副作用最小）
- 国内 IPv4+IPv6：www.baidu.com，IPv4+IPv6，入站+出站
- 海外/国际通用：www.microsoft.com，IPv4，仅出站
- 海外 IPv4+IPv6：www.microsoft.com，IPv4+IPv6，仅出站
- 代理/隧道伴随：www.cloudflare.com，IPv4，仅出站（配合 TCP 代理/隧道）
- 下载/PT：www.aliyun.com，IPv4，入站+出站
- 游戏/主机联机：www.qq.com，IPv4，仅出站
