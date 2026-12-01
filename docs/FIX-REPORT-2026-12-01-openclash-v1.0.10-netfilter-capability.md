# OpenClash v1.0.10 — netfilter 能力边界纠正与「加上 iptables/nftables」可行性

日期：2026-12-01　指令：admin「把iptables，nftables都加上」。前一轮我按 .ko 模块清单断言「内核不支持透明方案」，本轮解出 vmlinux 后**该结论被推翻**。

## 一、实证方法

从 `build_inputs/vmlinuz_ref`（Linux 5.10.194 bzImage，7458656 B）提取压缩段：扫描 xz 魔术 `fd 37 7a 58 5a 00`，在偏移 15793 解出 34,199,672 B 的 ELF vmlinux，`strings` 查内核符号。产物 `/root/.hermes/cache/scratch/vmlinux317`。

对照两份明文 rootfs（`/tmp/fixp/m0658`、`/tmp/ocdiag/m2245`）：
- `usr/sbin/iptables → xtables-legacy-multi`（uClibc 动态，interp `/lib/ld64-uClibc.so.0`，NEEDED `libxtables.so.12` + `libc.so.0`）
- `usr/lib/iptables/` 共 64 个 .so，全是 iKuai 自研 mark/appmark 与常规 match，**没有** `libxt_TPROXY.so` / `libipt_REDIRECT.so` / `libxt_socket.so`
- `nft` 二进制不存在；`lib/modules/5.10.194/` 135 个 .ko 全是网卡驱动、iKuai 自研模块与 conntrack helper，无 nf_tables / xt_* / tun

## 二、结论（纠正上一版）

| 能力 | 内核侧（vmlinux 符号） | 用户态 | 判定 |
|---|---|---|---|
| xt_TPROXY / tproxy_tg4/6 / nf_tproxy_* | built-in（错误串 `xt_TPROXY: Can be used only with -p tcp or -p udp`、11 个 tproxy 符号、12 个 nf_tproxy 符号） | 缺 `libxt_TPROXY.so` | **内核可用，补 .so 即可** |
| REDIRECT / nf_nat_redirect_ipv4/6 | built-in（4 个符号） | 缺 `libipt_REDIRECT.so` | **内核可用，补 .so 即可** |
| xt_socket | built-in（2 个符号） | 缺 `libxt_socket.so` | **内核可用，补 .so 即可** |
| tun 驱动 | built-in（`tun_chr_*` 10 个、`tun_get_user` 等） | 不需要用户态扩展，需 `/dev/net/tun` 节点 | **可用** |
| nftables / nf_tables | **0 命中**（`nf_tables_` / `nft_do_chain` / `nft_*` 表达式全无），内核也无 `nf_tables.ko` | 缺 `nft` + libnftnl/libmnl | **加不了**：厂商内核没编 nftables 子系统，补用户态工具也无效，除非重编内核 |

即：**上一版「三种透明方案都不可靠」是错的**，错的根源是只看 .ko 清单、没看 built-in。REDIRECT / TPROXY / TUN 的内核侧都具备，缺的是用户态 iptables 扩展（uClibc ABI）。

## 三、「都加上」的处置

- **nftables 加不了**：内核不支持，这不是插件或 rootfs 能补的；如实标注，不造假。
- **iptables 可补但未在本版补**：需从 iptables 源码交叉编译 3 个与 `libxtables.so.12` + uClibc 兼容的扩展 .so，随插件 `install.sh`（root 执行）部署到 `/usr/lib/iptables/`，再下发 REDIRECT/TPROXY 规则。卡点：本机无 uClibc 工具链、无真机加载验证通道，硬塞 glibc 版 .so 在设备上必然加载失败，故不产出未验证产物。列为下一步。
- **本版已落地的实体改动**：概览「流量引导」文案改为 vmlinux 实证口径，写明内核 built-in 支持、缺的三个 .so、nftables 不可行原因，并给出**不需任何 .so 的可用路径**——mihomo TUN 模式（`tun.enable` + `auto-route` + `dns-hijack`，内核驱动已内置，mihomo 自建 tun/路由/DNS 劫持），同时保留显式代理（LAN IP:7890/7891）。
- 功能、API、Go 源码、Vue 逻辑零改动；仅 `html/index.html` + `metadata.json` 1.0.9→1.0.10 + 引擎按版本门禁静态重编。

## 四、验证

- 真 Chromium + 真 mihomo + 固件全套静态资源：20 项渲染检查 ALL PASS（含新增 5 项：内核 built-in 证据、nftables 不可行标注、TUN 路径、旧错误结论清零、端口分流两选项不适用）；5 个 API 冒烟全 200。
- `node --check` OK；`go test ./...` / `go vet ./...` / `go test -race ./...` 全绿；PT_INTERP 为空。
- 包内：新证据文案 1 处、旧错误结论 0 处，metadata 与 `bin/openclashd -version` 均 1.0.10。

## 五、交付与边界

- 出件 `/opt/ikuai4-plugins/output-openclash-v1.0.10/`；push 后 CI 发布 gh-pages，设备 `upgrade_online` 升级（`upgradetype=upgrade`，保留配置）；工作区副本 `/opt/ikuai4/openclash/`。
- **未验**：真机上 `/dev/net/tun` 是否存在、TUN `auto-route` 改默认路由是否安全、uClibc 版 .so 能否加载——均需设备侧复核，本版未触碰固件、未刷机。
