# Tailcat iKuai 插件

独立插件，不依赖也不控制现有 Tailscale/tailscaled。上游为 Tailscale 官方 Tailcat v0.8.0，BSD 3-Clause。

- 服务端：TCP 端口、TCP/IPv4 端口映射、all、exit-node、perf；页面不提供 SSH、exec、文件服务或 Unix socket 映射。
- 密钥：服务端持久密钥和客户端身份密钥；私钥仅在数据卷 XDG 配置目录，页面只读名称与公开地址/公钥。
- 客户端：仅绑定 127.0.0.1 的端口转发和 ping；不开放 0.0.0.0。
- 启停：手动停止会撤销对应自启项；升级仅恢复用户显式开启的自启项；卸载保留配置与密钥。
- 地址是 bearer capability，含预共享密钥，只应在受信渠道复制，不应公开写入 DNS。

上游：https://github.com/tailscale/tailcat
