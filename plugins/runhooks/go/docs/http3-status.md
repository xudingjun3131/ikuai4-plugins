# QUIC / HTTP3 接入点现状（v1.7.3.1）

**Status:** 内置 quic-go 完整 MITM 未实现；**QUIC 策略与可插拔接入点已落地**。

- HTTP/1.1、H2 上游、WebSocket 与透明代理由现有 CA MITM 覆盖；HTTPS over TCP 正常工作。
- v1.7.3.1 起 `internal/protocol/quic.go` 提供 `QUICHandler` 接口与 `QUICRegistry`：
  任何基于 quic-go / 自研 TLS1.3 的 QUIC MITM 实现，只需 `Register` 即可接管 UDP/443 流量。
- 未注册 QUICHandler 时，可通过 `/api/protocol/quic` 或 MCP `protocol_dataplane` 设置
  `{"enabled":true,"block":true}` 丢弃 UDP/443 首包，逼客户端回退 TCP/TLS 由现有 MITM 解密；
  统计见 `/api/protocol/overview` 的 `quic.quicBlocked`。
- 强制 QUIC 且不回退 TCP 的客户端无法用策略覆盖，需接入具体 QUICHandler。

更多细节与代码示例见 **[protocol-platform.md](protocol-platform.md#11-quic--http3-接入点)**。
