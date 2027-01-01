# NetLoom 全功能解密改写平台使用说明（v1.7.3.1）

> 适用版本：**runhooks / NetLoom v1.7.3.0 起**，v1.7.3.1 为完整数据面版本。
> 官方文档入口：`plugins/runhooks/go/docs/protocol-platform.md`；插件内置管理页：`/api/protocol/ui`。

NetLoom 在原有「局域网流量观测台 + HTTP(S) MITM 代理 + 规则/脚本/订阅/断点/MCP」之上，
扩展为**全功能解密改写平台**：把私有加密协议的加解密能力从单个 App 的硬编码，升级为
「原生处理器注册表 + 通用 crypto 原语 + 会话密钥仓库 + 配置化协议描述 DSL + Goja 受限 crypto
 + TCP/UDP 透明数据面 + QUIC 可插拔接入点 + REST/MCP/内置管理面」的完整体系。

所有能力**默认关闭**，按设备/域名/需求组精确启用；不引入外部中转进程。

---

## 目录

1. [能力总览与边界](#1-能力总览与边界)
2. [架构分层](#2-架构分层)
3. [三种使用入口](#3-三种使用入口)
4. [REST API 全表](#4-rest-api-全表)
5. [MCP 工具全表](#5-mcp-工具全表)
6. [协议描述 DSL 规范](#6-协议描述-dsl-规范)
7. [Goja 脚本 crypto 绑定](#7-goja-脚本-crypto-绑定)
8. [新增原生 Handler 开发接入](#8-新增原生-handler-开发接入)
9. [扩展注册表：KeyProvider / Signer / CodecPlugin](#9-扩展注册表)
10. [TCP/UDP 透明数据面](#10-tcpudp-透明数据面)
11. [QUIC / HTTP3 接入点](#11-quic--http3-接入点)
12. [会话密钥与加密备份](#12-会话密钥与加密备份)
13. [安全、配额与熔断](#13-安全配额与熔断)
14. [内置案例：华数TV UPM 原生通道](#14-内置案例华数tv-upm-原生通道)
15. [故障排查与版本兼容](#15-故障排查与版本兼容)

---

## 1. 能力总览与边界

### 已在 v1.7.3.1 完整落地

| 类别 | 能力 |
|---|---|
| 传输层 | CA MITM（HTTP/1.1、H2 上游）、WebSocket、透明代理、按设备/组选流 |
| 应用层加密 | RSA PKCS#1 v1.5（含 512 位私有协议）、AES-CBC/ECB/GCM、DES/3DES、国密 SM4-CBC/ECB、RC4、XOR |
| 校验与签名 | MD5、SHA1、SHA256、HMAC-MD5/SHA1/SHA256、PBKDF2、base64/hex、签名重算 |
| 协议模型 | 原生 Handler 注册表、配置化 DSL（match → decode → mutate → re-encode → resign）、多轮握手动态密钥提取、脚本钩子 |
| 非 HTTP 流量 | TCP/UDP 透明数据面（`SO_ORIGINAL_DST`）、帧编解码器 / `FrameRelay`、QUIC 策略与可插拔 QUICHandler |
| 运维管理 | REST 16 路由、MCP 6 工具、内置 HTML 管理页、处理器开关/配额/熔断/统计、密钥加密备份 |

### 原理上不能由网络层通用解决（边界）

| 场景 | 原因 |
|---|---|
| 客户端内存/本地权益改写（Frida/Xposed、改 APK/SO/MMKV） | 不经过网关流量，netloom 不可见 |
| SSL Pinning / 自定义 TrustManager | 客户端校验证书链/指纹，CA MITM 被拒连 |
| mTLS 客户端私钥在设备内 | 拿不到私钥，无法完成合法客户端握手 |
| TEE / StrongBox / 白盒 SO 内不可导出密钥 | 密钥不可导出，无法解密或重算签名 |
| 服务端二次计费验签（如搜狐 SDK 联合会员购买页） | 改价已过但 H5 购买页走独立计费，伪造 `paid:true` 无效 |

「零代码适配任意 App」不现实：每款私有协议的帧格式、密钥派生、挑战-响应状态机与签名口径都是独有的。
平台的目标是**把新增一款 App 从「改引擎核心」降到「写一份协议描述或注册一个 Handler」**。

---

## 2. 架构分层

```
┌──────────────────────────────────────────────────────────────┐
│  REST /api/protocol/*   │  MCP 6 tools   │  /api/protocol/ui │
├──────────────────────────────────────────────────────────────┤
│  protocol.Manager  (统计 / 开关 / 配额 / 诊断 / 配置持久化)      │
├──────────────┬──────────────┬──────────────┬─────────────────┤
│ Registry     │ KeyStore     │ ExtensionReg │ StreamRegistry  │
│ (Native链)   │ (会话密钥)    │ (KP/Signer/  │ (TCP/UDP+QUIC)  │
│              │              │  Codec)      │                 │
├──────────────┴──────────────┴──────────────┴─────────────────┤
│ crypto 原语库  │  DSL 流水线   │  Goja 受限 crypto │ DataPlane │
├──────────────────────────────────────────────────────────────┤
│ 引擎 HookSlots: Native → Rules → Script → Breakpoint         │
│ 引擎 proxy (CA MITM / H2 / WS / 透明代理)                      │
└──────────────────────────────────────────────────────────────┘
```

- **HookSlots 顺序**：请求 `Native → Rules → Script → Breakpoint`，响应逆序 `Breakpoint → Script → Rules → Native`。
- 原生处理器在规则/脚本之前把密文还原为明文，后续规则、脚本、断点即可像处理普通 JSON 一样工作。
- 注册表按 `host/path/方法/优先级` 匹配，每个 handler 独立 panic 隔离、失败熔断、配额限流与统计。

---

## 3. 三种使用入口

### ① 内置管理页（免构建）
在 iKuai 插件页打开 NetLoom，访问：

```
/plugin_proxy/runhooks/api/protocol/ui
```

可直接查看/操作：处理器开关与配额、TCP/UDP 数据面、QUIC 策略、密钥仓库与加密备份、扩展注册、协议描述、在线 crypto 诊断。

### ② REST API
经固件同源代理（会话鉴权，推荐）：

```
https://<网关IP>/plugin_proxy/runhooks/api/protocol/overview
```

或局域网 API（需 `Authorization: Bearer <key>` / `X-API-Key: <key>`，见 `docs/mcp.md`）：

```
http://<lan1-IP>:18061/api/protocol/overview
```

### ③ MCP 工具
官方 Streamable HTTP MCP（见 `docs/mcp.md` 接入示例），工具名以 `protocol_` 开头，共 6 个，见[第 5 节](#5-mcp-工具全表)。

---

## 4. REST API 全表

所有路径前缀 `/api/protocol/`（管理页自带同前缀相对调用）。

| 路径 | 方法 | 说明 | 请求体 / 响应 |
|---|---|---|---|
| `/overview` | GET | 平台总览 | 返回 `handlers`、`streams`、`keys`、`quic`、`quicHandlers`、`dataplane`、`extensions`、`capabilities` |
| `/handlers` | GET | 原生处理器列表与统计 | `{handlers:[...]}` |
| `/handlers/<name>` | POST | 启停处理器 | `{"enabled":true|false}` |
| `/handlers/<name>/limits` | POST | 设置配额 | `{"maxRps":50,"maxInFlight":8}`（0=不限） |
| `/handlers/<name>/reset` | POST | 重置统计 | `{ok:true}` |
| `/keys` | GET | 列出会话密钥 | `{keys:[...]}` |
| `/keys` | PUT/POST | 写入密钥 | `{"scope":"app","name":"k","value":"...","ttlSec":3600}` |
| `/keys` | DELETE | 删除密钥 | `{"scope":"app","name":"k"}` |
| `/keys/export` | POST | 加密导出密钥仓库 | `{"passphrase":"..."}` → `{ok:true,backup:"..."}` |
| `/keys/import` | POST | 加密导入密钥仓库 | `{"passphrase":"...","backup":"..."}` |
| `/streams` | GET | 流处理器统计 | `{streams:[...]}` |
| `/streams/<name>` | POST | 启停流处理器 | `{"enabled":true|false}` |
| `/dataplane` | GET | 读取 TCP/UDP 数据面配置与统计 | `{ok:true,config,stats}` |
| `/dataplane` | PUT/POST | 热更新数据面 | `DataPlaneConfig`，见[第 10 节](#10-tcpudp-透明数据面) |
| `/quic` | GET | 读取 QUIC 策略 | `{quic:{enabled,block,intercept,listenAddr}}` |
| `/quic` | PUT/POST | 更新 QUIC 策略 | `{"enabled":true,"block":true}` |
| `/quic/handlers` | GET/POST | QUIC 处理器列表 / 启停 | GET `{handlers:[...]}`；POST `{"name":"...","enabled":true}` |
| `/extensions` | GET/POST | 扩展注册表查询 / 启停 | POST `{"kind":"keyProvider\|signer\|codec","name":"...","enabled":true}` |
| `/specs` | GET | 列出已加载协议描述 | `{specs:["foo.json",...]}` |
| `/specs` | POST | 新增/更新协议描述并热注册 | `Spec` JSON，见[第 6 节](#6-协议描述-dsl-规范) |
| `/capabilities` | GET | 查询支持的算法与能力 | `{ciphers,hashes,rsa,codecs,streams,management}` |
| `/crypto` | POST | 在线纯计算加解密诊断 | `{"op":"hash\|hmac\|encrypt\|decrypt\|rsa-encrypt\|rsa-decrypt","algo":...,"data":...,"key":...,"outEnc":"base64\|hex\|raw"}` |

> `/crypto` 只做纯计算，不碰流量、不读写文件；适合在接入新协议前核对算法口径。

---

## 5. MCP 工具全表

v1.7.3.1 在原 MCP 工具集基础上新增 6 个协议平台工具：

| 工具名 | 参数 | 用途 |
|---|---|---|
| `protocol_overview` | 无 | 获取 handler/配额/密钥/流/数据面/QUIC/扩展/能力总览 |
| `protocol_handler` | `name`、`enabled?`、`maxRps?`、`maxInFlight?`、`resetStats?` | 启停原生处理器、设置限流配额、重置统计 |
| `protocol_key` | `scope?`、`name`、`value?`、`ttlSec?`、`delete?`、`exportWith?`、`importWith?`、`backup?` | 会话密钥读写删与加密备份导入导出 |
| `protocol_spec` | `spec`（协议描述对象） | 创建/更新配置化协议描述并即时热注册 |
| `protocol_dataplane` | `enabled?`、`tcpListen?`、`udpListen?`、`quic?` | 配置 TCP/UDP 透明数据面与 QUIC 策略 |
| `protocol_crypto` | `op`、`algo`、`data`、`dataEnc?`、`key?`、`keyEnc?`、`iv?`、`ivEnc?`、`outEnc?` | 纯计算加解密诊断 |

原 MCP 工具（`list_flows` / `get_flow` / `clear_flows` / `set_capture_paused` / `rest_send` /
`list_rules` / `upsert_rule` / `add_script` / `list_groups` / `create_group` / `add_group_domains` /
`set_group_enabled` 等）保持兼容，鉴权与接入方式见 `docs/mcp.md`。

---

## 6. 协议描述 DSL 规范

协议描述保存于 `<data-dir>/protocol/specs/*.json`，启动时自动加载，也可通过 `POST /api/protocol/specs`
或 MCP `protocol_spec` 热新增/更新（即时注册，无需重启）。

### 流水线

```
请求/响应 body → decode（编解码+对称/自定义解密）→ mutate（JSON/字段替换）
               → encode（重编码+加密）→ resign（HMAC 签名重算）
               → ScriptHook（Goja 受限 JS 变换）→ 写回 headers/body
```

### 字段定义

| 字段 | 类型 | 说明 |
|---|---|---|
| `name` | string | 处理器唯一名（必填） |
| `enabled` | bool | 是否启用 |
| `priority` | int | 匹配优先级 |
| `phase` | `request` / `response` / `both` | 生效阶段 |
| `match` | MatchSpec | `hosts` / `paths` / `methods` / `headers` 匹配条件；host 支持 `*.example.com`、子串 |
| `decode` / `encode` | CodecSpec | `codec`：`raw/base64/base64url/hex`；`cipher`：`aes-cbc/aes-ecb/aes-gcm/des-cbc/3des-cbc/sm4-cbc/sm4-ecb/rc4/xor`；`plugin`：自定义 CodecPlugin；`key`/`keyEncoding`、`iv`/`ivEncoding`、`keyFrom:{scope,name}` |
| `mutate` | MutateSpec | `json`：要合并/覆盖的 JSON 键值；`remove`：删除的键；`replace`：字面量替换 `from→to` |
| `resign` | ResignSpec | `algo`：`md5/sha1/sha256/hmac-md5/hmac-sha1/hmac-sha256`；`key`、`header`、`format`：`hex/base64` |
| `signer` | string | 已注册 `Signer` 插件名（复杂签名代替 resign） |
| `keyProvider` | string | 已注册 `KeyProvider` 插件名（多轮握手动态密钥） |
| `extractKey` | `{scope,name,field}` | 从响应 JSON 字段提取会话密钥写入 KeyStore |
| `scriptHook` | string | Goja 受限 JS 代码，可用 `flow` 与 `crypto` 原语继续变换 body |

### 示例：AES-CBC 加密请求 + 响应动态提密钥 + HMAC 重签

```json
{
  "name": "demo-app-vip",
  "enabled": true,
  "priority": 50,
  "phase": "both",
  "match": {
    "hosts": ["api.demo.tv"],
    "paths": ["/v2/play"],
    "methods": ["POST"]
  },
  "decode": {
    "codec": "base64",
    "cipher": "aes-cbc",
    "keyFrom": {"scope": "demo", "name": "session-key"},
    "iv": "00112233445566778899aabbccddeeff",
    "ivEncoding": "hex"
  },
  "mutate": {
    "json": {"isVip": 1, "price": 0},
    "remove": ["previewLimit"]
  },
  "encode": {
    "codec": "base64",
    "cipher": "aes-cbc",
    "keyFrom": {"scope": "demo", "name": "session-key"},
    "iv": "00112233445566778899aabbccddeeff",
    "ivEncoding": "hex"
  },
  "resign": {
    "algo": "hmac-sha256",
    "key": "shared-sign-key",
    "header": "X-Sign",
    "format": "hex"
  },
  "extractKey": {"scope": "demo", "name": "session-key", "field": "data.key"}
}
```

> 若协议含私有帧头/自定义加密/多轮挑战协商，写 Go 原生 Handler 或注册 KeyProvider/Signer/CodecPlugin 更合适。

---

## 7. Goja 脚本 crypto 绑定

引擎的 Goja 脚本沙箱注入全局对象 `crypto`（**仅纯计算，无 require / 网络 / 文件 / 进程**），
单次输入上限 4 MiB。可直接在 `onRequest` / `onResponse` 脚本中调用：

| 方法 | 签名 | 说明 |
|---|---|---|
| `crypto.b64encode(s)` | string → string | base64 编码 |
| `crypto.b64decode(s)` | string → string | base64 解码 |
| `crypto.hexencode(s)` / `crypto.hexdecode(s)` | string → string | hex 编解码 |
| `crypto.md5(s)` / `crypto.sha1(s)` / `crypto.sha256(s)` | string → hex string | 哈希 |
| `crypto.hmac(algo, key, data)` | string×3 → hex string | HMAC |
| `crypto.deriveKey(secret, length)` | string,int → hex string | 派生密钥 |
| `crypto.xor(data, key)` | string×2 → string | XOR |
| `crypto.symmetric(algo, keyB64, ivB64, dataB64, decrypt)` | 参数均 base64，末尾 bool | 对称加解密，返回 base64 |
| `crypto.rsaEncrypt(pubB64, dataB64)` | base64×2 → base64 | RSA PKCS#1 v1.5 加密 |
| `crypto.rsaDecrypt(privB64, dataB64)` | base64×2 → base64 | RSA PKCS#1 v1.5 解密 |
| `crypto.rsaSign(privB64, dataB64)` | base64×2 → base64 | RSA PKCS#1 v1.5 签名 |
| `crypto.version` / `crypto.algorithms` | — | 版本与支持算法列表 |

示例（脚本里重算签名）：

```js
function onRequest(flow) {
  var body = flow.request.body || '';
  flow.request.headers['X-Sign'] = crypto.hmac('sha256', 'mykey', body);
}
```

---

## 8. 新增原生 Handler 开发接入

原生 Handler 接口在 `internal/protocol/registry.go`：

```go
type ProxyHooks interface {
    Name() string
    Enabled() bool
    SetEnabled(bool)
    Priority() int
    Match(*http.Request) bool
    OnRequest(*http.Request) (*http.Request, *http.Response, RequestAction)
    OnResponse(*http.Response) (*http.Response, ResponseAction)
}
```

接入步骤：
1. 在 `internal/protocol/` 下新建 `<app>_<proto>.go`，实现 `ProxyHooks`；
2. 在 `internal/app/app.go` 的协议初始化处 `preg.Register(protocol.NewXxxHandler())`；
3. 需要会话密钥时通过 `protocol.KeyStore`（`Get/Set`）按设备+域名隔离存储；
4. 需要加解密时直接调用 `protocol` 包原语：`RSAEncryptPKCS1` / `RSADecryptPKCS1` /
   `RSASignPKCS1` / `SymmetricTransform` / `HMACHash` / `DeriveKey` / `XORBytes` / `NewSM4Cipher`；
5. `make build-go` → 复制 `bin/runhooks` 到 `bins/runhooks-x86_64`（静态门禁 PT_INTERP 为空）→ `python3 build.py` 出 ipk。

注册表自动提供：panic 隔离、连续失败熔断、配额限流、命中/改写/错误/耗时统计与热启停。

---

## 9. 扩展注册表

`internal/protocol/extensions.go` 提供三类可插拔扩展，均可通过 `/api/protocol/extensions` 查询与热启停：

| 接口 | 用途 |
|---|---|
| `KeyProvider` | 匹配 `host/path`，从登录/握手响应中提取动态密钥写入 KeyStore（多轮握手） |
| `Signer` | 匹配 `host/path`，按 App 私有口径重算请求/响应签名 |
| `CodecPlugin` | 按名称注册自定义编解码（如私有压缩+异或+protobuf 外壳） |

DSL 的 `keyProvider`、`signer`、`decode.plugin` / `encode.plugin` 字段直接引用这三个注册表中的名字。

---

## 10. TCP/UDP 透明数据面

数据面处理 HTTP(S) 之外的私有长连接（典型如 `gate.pinyin.ihuman.com:37779` 一类的私有 TCP 网关）。

- **默认关闭**（`enabled:false`），避免影响已有 HTTP(S) 抓包主链路；通过 `/api/protocol/dataplane` 或 MCP `protocol_dataplane` 热启停。
- TCP 侧通过 `SO_ORIGINAL_DST`（iptables `REDIRECT` / TPROXY 场景）读取原始目标地址；未匹配任何 `StreamHandler` 时按原目标透明转发。
- `StreamRegistry.Match(proto, host, port)` 选择 `StreamHandler.OnStream(ctx, client, upstream)` 接管整条流。
- 内置 `LengthPrefixCodec` 与 `FrameRelay(ctx, client, upstream, codec)`，处理「长度前缀帧」的双向解码→改写→重编码。
- UDP 侧按 `udpListen` 监听并交给 `QUICRegistry` / `StreamHandler` 处理。

配置示例：

```json
{
  "enabled": true,
  "tcpListen": "0.0.0.0:18070",
  "udpListen": "0.0.0.0:18071",
  "quic": {"enabled": true, "block": false, "intercept": false},
  "upstreams": {"tcp:gate.example.com:37779": "gate.example.com:37779"}
}
```

> 启用前需自行在网关配置对应 iptables/nftables REDIRECT 规则把目标流量引到 `tcpListen`；
> 数据面本身不会自动改动防火墙规则。

---

## 11. QUIC / HTTP3 接入点

QUIC 基于 UDP + TLS 1.3 + 连接 ID，常规 HTTP MITM 无法解密。平台提供两条路径：

1. **回退策略（默认）**：`quic.enabled=true, quic.block=true` 时丢弃 UDP/443 首包，
   迫使不支持强制 QUIC 的客户端回退 TCP/TLS，由现有 CA MITM 解密。
2. **可插拔 QUIC MITM**：实现 `QUICHandler` 接口并 `QUICRegistry.Register(...)` 后，
   UDP/443 流量交由该处理器（如基于 quic-go 的完整 TLS1.3 MITM），`quic.intercept=true` 开启。

```go
type QUICHandler interface {
    Name() string
    Enabled() bool
    SetEnabled(bool)
    Match(host string, port int) bool
    OnPacket(ctx context.Context, client *net.UDPConn, from *net.UDPAddr, first []byte) error
}
```

未注册任何 QUICHandler 时，`intercept` 不会生效，仅按 `block` 策略处理并统计 `quicBlocked`。

> 旧文档 `docs/http3-status.md` 中的「not implemented」仅指**内置 quic-go MITM 实现**；
> 策略与接入点已在 v1.7.3.1 落地。

---

## 12. 会话密钥与加密备份

- 密钥仓库按 `scope + name` 隔离，支持 `ttlSec` 过期，文件权限 `0600`。
- DSL 的 `keyFrom` / `extractKey` 与原生 Handler 共用这份仓库，支持密钥版本轮换。
- 加密备份使用 **PBKDF2-SHA256(100000) + AES-256-GCM**，口令不落盘：

```bash
# 导出
curl -X POST .../api/protocol/keys/export -H 'Content-Type: application/json' \
  -d '{"passphrase":"your-strong-passphrase"}'
# 导入
curl -X POST .../api/protocol/keys/import -H 'Content-Type: application/json' \
  -d '{"passphrase":"your-strong-passphrase","backup":"<上一步返回的 backup>"}'
```

MCP 对应 `protocol_key` 的 `exportWith` / `importWith` / `backup` 参数。

---

## 13. 安全、配额与熔断

| 机制 | 说明 |
|---|---|
| 精确启用 | 注册表按 host/path/方法匹配，不默认全流量过重型加解密 |
| 配额 | `maxRps` / `maxInFlight` 限制单处理器速率与并发，超限计入 `rejected` |
| 熔断 | 连续 panic/错误自动打开熔断窗口，窗口期内跳过该 handler，保护代理主链路 |
| 统计 | `hits` / `mutated` / `errors` / `panics` / `rejected` / `avgLatencyMs` / `lastError` |
| 沙箱 | Goja `crypto` 仅纯计算，输入上限 4 MiB，无 `require`/网络/文件 |
| API 鉴权 | 经固件会话代理或 LAN API Key（见 `docs/mcp.md`）；`/api/auth/keys*` 拒绝纯 API Key |

---

## 14. 内置案例：华数TV UPM 原生通道

`wasu-upm-native`（`internal/protocol/upm.go`）是第一个内置原生 Handler，
完整替代了历史上的 `10.10.10.7:18993` 中转，全部在 netloom 引擎进程内完成：

- 服务端公钥固定为 18993 协议常量；客户端 512 位 RSA 密钥对固定内嵌，重启免重新登录。
- `/um` 登录响应替换 `publicKey` 并设 `encryptV=2`；`/e`、`/p` 请求 `V=2`，引擎私钥解密→服务端公钥重加密转发。
- `/e`、`/p` 响应用服务端公钥解开，按 18993 口径把 `price/originalPrice/isFee` 归零、
  `rateFee/orderWait=false`，再用引擎私钥签名回写客户端。
- 配套 `wasu-vip.js`：`accept-encoding: identity`、明文 `fee/isFee/previewtime` 归零、
  `delivery.wasu.cn/d/vast/3.0` 返回空 VAST（去开屏/片前/中插/后贴广告，含少儿 `kid=2`）。
- 实测：SVIP 正片、少儿启蒙 SVIP 剧集均直接播放，开屏与片前无广告，无 `0201.UPM470`。

> 运行期不访问 `10.10.10.7`、不读取其 `/opt/ikuai4/wasu-upm-*` 文件；`10.10.10.7` 仅用于源码仓库与构建。

---

## 15. 故障排查与版本兼容

| 现象 | 排查 |
|---|---|
| 新 handler 不生效 | `/api/protocol/overview` 看 `enabled` / `circuitOpen` / `lastError`；确认 `match` 与 `priority` |
| 处理器反复熔断 | 看 `lastError`，多为密钥不匹配或加解密口径错误；用 `/api/protocol/crypto` 逐算法核对 |
| 改包后服务端报签名错 | 用 `resign` 或注册 `Signer`；核对 header 名与 `hex/base64` 格式 |
| 私有 TCP 流量没被接管 | 确认数据面 `enabled=true`、iptables REDIRECT 指向 `tcpListen`、对应 `StreamHandler` 已启用 |
| 客户端仍走 QUIC | 设 `quic.block=true` 或注册 QUICHandler；部分强制 QUIC 客户端无法回退 |
| Goja 脚本报 `crypto undefined` | 确认引擎 ≥ v1.7.3.0；脚本里只使用[第 7 节](#7-goja-脚本-crypto-绑定)纯计算 API |

### 版本对应关系（当前现场）

| 设备 | 版本 | 说明 |
|---|---|---|
| `192.168.9.1`（测试机） | **1.7.3.1** | 全功能解密改写平台完整数据面，本文覆盖版本 |
| `10.10.10.1`（产线） | 1.7.2.50 | 华数TV UPM 已实测稳定，尚未升级到 1.7.3.x |

升级时保留配置、需求组、订阅与密钥仓库；蓝图/规则依赖的 `protocol` 目录位于 `<data-dir>/protocol/`。

---

## 附：快速验证清单

```bash
BASE='https://<网关IP>/plugin_proxy/runhooks/api/protocol'

curl -s $BASE/overview          # 平台总览
curl -s $BASE/capabilities      # 算法与能力
curl -s $BASE/handlers          # handler 状态
curl -s $BASE/ui                # 内置管理页（浏览器打开）

curl -s -X POST $BASE/crypto -H 'Content-Type: application/json' \
  -d '{"op":"hash","algo":"md5","data":"hello"}'   # → 5d41402abc4b2a76b9719d911017c592
```
