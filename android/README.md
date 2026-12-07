# 安卓改包样本 APK（验证用）

NetLoom 运维工具箱 → 使用说明 → ca证书安装说明 中的「下载（验证用样本）」指向本目录的
`fdroid-netloom-ca-patched.apk`。

- 来源：F-Droid 官方 APK 经 `apk-mitm 1.3.0` 改包，注入 `netloom-verify-ca.pem`
  到 Network Security Config 的 trust-anchors，patch 常见证书固定实现，重签名 v1/v2/v3。
- 用途：**验证样本**，用于证明「非 Root 安卓改包后 App 的 HTTPS 明文可见」。
  配套 CA 是临时自签 CA（CN 含 TEMP，30 天有效），debug keystore 签名。
- **不是 NetLoom 通用客户端，也不是可直接用于抓任意 App 的产品件**。
  实际要抓某个 App：从 NetLoom 页面顶部「CA 证书」按钮下载设备自身的
  `netloom-ca.pem`，再用改包工具（`apk-mitm --certificate netloom-ca.pem <目标.apk>`）
  对该 App 单独重打包；每个 App 都要单独做。
- 边界：重签名导致自动更新失效、Play Integrity/SafetyNet/签名风控可能拒绝、
  自定义/native 证书固定与双向认证 mTLS 仍可能失败。
- 只分发 CA 公钥证书；生产 CA 私钥永不分发。
