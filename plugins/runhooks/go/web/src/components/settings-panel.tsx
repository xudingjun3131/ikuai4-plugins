import { useCallback, useEffect, useState, type ReactNode } from "react"
import { Check, Download, Plus, RefreshCw, Save, Trash2, X } from "lucide-react"

import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { applySettings, requestSettings, settingsAction, type SettingsSnapshot } from "@/lib/parent-bridge"
import { cn } from "@/lib/utils"

/* [v1.1.30] 设置项从插件页弹窗迁入运维工具箱。
   不是把原 DOM 搬过来: 按工具箱内部布局重排为「左分区导航 + 右卡片表单」,
   每个分区独立保存; 固件 API 只存在于插件页, 全部读写经 postMessage 桥接。 */

type SectionId = "service" | "help" | "devices" | "network" | "decrypt" | "record"

const SECTIONS: { id: SectionId; label: string; hint: string }[] = [
  { id: "service", label: "设置", hint: "引擎状态、启动/停止/重启、开机自启与监听端口" },
  { id: "help", label: "使用说明", hint: "观测步骤、CA 安装与全功能解密改写平台" },
  { id: "devices", label: "观测设备", hint: "在线终端、手动添加与分组" },
  { id: "network", label: "网络范围", hint: "接口、端口与定时抓包" },
  { id: "decrypt", label: "解密范围", hint: "域名、目标 IP 与国家地区" },
  { id: "record", label: "记录范围", hint: "路径、方法、UA、JA3 与大小" },
]

function useSettingsSnapshot(): SettingsSnapshot | null {
  const [snap, setSnap] = useState<SettingsSnapshot | null>(null)
  useEffect(() => {
    const onMessage = (e: MessageEvent): void => {
      if (e.source !== window.parent) return
      const d = e.data as Record<string, unknown> | null
      if (!d || d.__netloom !== 1 || d.type !== "settings") return
      setSnap(d.settings as SettingsSnapshot)
    }
    window.addEventListener("message", onMessage)
    requestSettings()
    return () => window.removeEventListener("message", onMessage)
  }, [])
  return snap
}

/* ---------- 通用小组件(工具箱视觉语言: 卡片 / 分区标题 / 栅格表单) ---------- */

function Card({ title, desc, children, action }: {
  title: string; desc?: string; children: ReactNode; action?: ReactNode
}) {
  return (
    <section className="nl-set-card">
      <div className="nl-set-card-head">
        <div>
          <h3>{title}</h3>
          {desc ? <p>{desc}</p> : null}
        </div>
        {action}
      </div>
      <div className="nl-set-card-body">{children}</div>
    </section>
  )
}

function Field({ label, hint, children, wide }: {
  label: string; hint?: string; children: ReactNode; wide?: boolean
}) {
  return (
    <label className={cn("nl-set-field", wide && "nl-set-field--wide")}>
      <span className="nl-set-label">{label}</span>
      {children}
      {hint ? <span className="nl-set-hint">{hint}</span> : null}
    </label>
  )
}

function SaveBar({ onClick, label = "保存", disabled }: {
  onClick: () => void; label?: string; disabled?: boolean
}) {
  return (
    <div className="nl-set-savebar">
      <Button size="sm" onClick={onClick} disabled={disabled} className="gap-1.5">
        <Save size={13} /> {label}
      </Button>
      <span className="nl-set-hint">保存后由插件页写入设备并热重载，右侧会回读最新值</span>
    </div>
  )
}

function ModeSelect({ value, onChange, options }: {
  value: string; onChange: (v: string) => void
  options: { value: string; label: string }[]
}) {
  return (
    <select className="nl-set-input" value={value} onChange={(e) => onChange(e.target.value)}>
      {options.map((o) => <option key={o.value} value={o.value}>{o.label}</option>)}
    </select>
  )
}

const MODE2 = [
  { value: "all_except", label: "全部（除外）" },
  { value: "only", label: "仅命中" },
]
const MODE3 = [
  { value: "off", label: "关闭" },
  { value: "only", label: "仅这些国家" },
  { value: "except", label: "排除这些国家" },
]

/* ---------- 主组件 ---------- */

export function SettingsPanel({ section }: { section: SectionId }) {
  const snap = useSettingsSnapshot()
  const [draft, setDraft] = useState<Partial<SettingsSnapshot>>({})
  const [manual, setManual] = useState({ ip: "", mac: "", name: "" })
  const [groupName, setGroupName] = useState("")
  const [deviceQuery, setDeviceQuery] = useState("")

  useEffect(() => { if (snap) setDraft(snap) }, [snap])

  // 在线设备关键字搜索：主机名 / 终端名 / IP / MAC 任一命中即可，大小写不敏感。
  const deviceKeyword = deviceQuery.trim().toLowerCase()
  const lanDevices = draft.lanDevices ?? []
  const shownDevices = deviceKeyword
    ? lanDevices.filter((d) =>
        `${d.hostname ?? ""} ${d.termname ?? ""} ${d.ip_addr ?? ""} ${d.mac ?? ""}`
          .toLowerCase().includes(deviceKeyword),
      )
    : lanDevices

  const set = useCallback(<K extends keyof SettingsSnapshot>(k: K, v: SettingsSnapshot[K]) => {
    setDraft((prev) => ({ ...prev, [k]: v }))
  }, [])

  const scopeValues = (): Record<string, unknown> => ({
    domainMode: draft.domainMode ?? "all_except", domains: draft.domains ?? "",
    dstIpMode: draft.dstIpMode ?? "all_except", dstIps: draft.dstIps ?? "",
    geoMode: draft.geoMode ?? "off", countries: draft.countries ?? "",
    recordMode: draft.recordMode ?? "all_except", paths: draft.paths ?? "",
    methods: draft.methods ?? "", userAgents: draft.userAgents ?? "",
    ja3: draft.ja3 ?? "", contentTypes: draft.contentTypes ?? "",
    sizeMin: draft.sizeMin ?? "", sizeMax: draft.sizeMax ?? "",
  })

  return (
    <div className="nl-set nl-set--single" data-testid="settings-panel">

      <div className="nl-set-content">
        {!snap ? (
          <div className="nl-set-loading">正在从插件页读取配置…（引擎未启动时插件页离线控制台仍可直接启动引擎）</div>
        ) : null}

        <div className="nl-set-head">
          <h2>{SECTIONS.find((s) => s.id === section)?.label}</h2>
          <span>{SECTIONS.find((s) => s.id === section)?.hint}</span>
          <span className="nl-set-head-status">
            <Badge variant="outline" className="text-[10px]">
              引擎 {Number(snap?.status) === 1 ? "运行中" : "未启动"}
            </Badge>
          </span>
        </div>

        {section === "service" ? (
          <>
            <Card title="引擎控制（启动 / 停止 / 重启）" desc="原插件页顶部状态条整条已撤除：状态读数在「运维工具箱」状态卡，引擎进程生命周期在这里；抓包总开关仍在观测台顶部按钮，互不影响">
              <div className="nl-set-engine" data-testid="settings-engine">
                <span className={`nl-set-engine-state${Number(snap?.status) === 1 ? " is-on" : " is-off"}`} data-testid="settings-engine-state">
                  引擎 {Number(snap?.status) === 1 ? "运行中" : "已停止"}
                </span>
                <Button size="sm" variant="outline" disabled={Number(snap?.status) !== 1}
                  onClick={() => settingsAction("engine-stop")} data-testid="settings-engine-stop">
                  停止引擎
                </Button>
                <Button size="sm" disabled={Number(snap?.status) === 1}
                  onClick={() => settingsAction("engine-start")} data-testid="settings-engine-start">
                  启动引擎
                </Button>
                <Button size="sm" variant="outline" disabled={Number(snap?.status) !== 1}
                  onClick={() => settingsAction("engine-restart")} data-testid="settings-engine-restart">
                  重启引擎
                </Button>
              </div>
              <p className="nl-set-hint">状态由插件层回读；引擎停止时观测台 iframe 不渲染，插件页离线控制台保留唯一启动入口，启动后可回到这里停止 / 重启。</p>
            </Card>
            <Card title="开机自启" desc="设备重启后自动拉起抓包引擎；关闭后开机引擎不启动，但控制台页面依然可用">
              <label className="nl-set-switch-row">
                <input
                  type="checkbox"
                  checked={Number(draft.autostart) === 1}
                  onChange={(e) => {
                    const v = e.target.checked ? 1 : 0
                    set("autostart", v)
                    applySettings("autostart", { autostart: v })
                  }}
                  data-testid="settings-autostart"
                />
                <span>开机自启</span>
                <small>设备重启后自动拉起抓包引擎</small>
              </label>
            </Card>
            <Card title="监听端口" desc="修改端口会自动重启引擎；设备代理填「路由器IP:显式代理端口」">
              <div className="nl-set-grid">
                <Field label="显式代理" hint="浏览器 / 设备手动代理">
                  <input className="nl-set-input" type="number" value={draft.proxyPort ?? 18060}
                    onChange={(e) => set("proxyPort", Number(e.target.value))} />
                </Field>
                <Field label="API / 界面" hint="观测台与 CA 下载">
                  <input className="nl-set-input" type="number" value={draft.apiPort ?? 18061}
                    onChange={(e) => set("apiPort", Number(e.target.value))} />
                </Field>
                <Field label="透明监听" hint="iptables REDIRECT 入口">
                  <input className="nl-set-input" type="number" value={draft.transparentPort ?? 18062}
                    onChange={(e) => set("transparentPort", Number(e.target.value))} />
                </Field>
              </div>
              <SaveBar label="保存端口" onClick={() => applySettings("ports", {
                proxyPort: draft.proxyPort, apiPort: draft.apiPort, transparentPort: draft.transparentPort,
              })} />
            </Card>
          </>
        ) : null}

        {section === "help" ? (
          <>
            <Card title="观测步骤" desc="按顺序配置即可开始抓包，数据全部在网关本地处理">
              <ol className="nl-set-steps">
                <li>在「设置」确认端口与开机自启；引擎的启动/停止/重启与状态读数都在「运维工具箱」（状态卡 + 设置），抓包总开关在观测台顶部按钮。</li>
                <li>在「观测设备」勾选要观测的终端；不选＝不做透明引流，显式代理不受设备列表限制。</li>
                <li>「暂停/继续记录」只控制报文记录，不启动引擎，也不下发或撤除引流规则。</li>
                <li>用顶部「CA 证书」下载 netloom-ca.pem，再按下方对应平台步骤安装并信任。</li>
                <li>在「订阅」粘贴 QuanX / Surge / 纯列表地址，自动适配解密范围与改写规则。</li>
                <li>回到总览、设备星图、会话瀑布、域名洞察查看结果；全屏按钮可铺满整个平台。</li>
                <li>断点改包、单请求编写、脚本模板都在运维工具箱其它分区；需要解开私有加密协议或改写非 HTTP 流量时，继续看下方「全功能解密改写平台」。</li>
              </ol>
              <p className="nl-set-note">
                解密范围 / 记录范围可按域名、目标 IP、国家地区、路径、方法、UA、JA3、内容类型、大小精细过滤；
                路由器自身流量已排除。HTTP 不需要 CA；HTTPS 解密和 HSTS 站点访问需要信任 CA。
              </p>
            </Card>

            <Card title="全功能解密改写平台（v1.7.3.1）总览" desc="在 CA MITM 之上，把私有加密协议的加解密与改写能力全部收敛到网关本地，不依赖外部中转">
              <p className="nl-set-note">
                NetLoom 不只是「看明文」：原生协议处理器在规则/脚本之前把私有加密 body 还原为明文，之后的规则、Goja 脚本、断点改包都能直接处理 JSON；
                也可对非 HTTP 私有 TCP/UDP 长连接按帧接管。所有能力<strong>默认关闭</strong>，按 host / path / 方法 / 设备精确启用，避免全流量重型加解密吃满 CPU。
              </p>
              <p className="nl-set-note">
                <strong>三类使用入口</strong>：① 内置管理页 <code>/plugin_proxy/runhooks/api/protocol/ui</code>（打开本页后直接访问，免构建、可点选操作）；
                ② REST <code>/plugin_proxy/runhooks/api/protocol/*</code>（16 组路由）；③ 官方 MCP 工具 <code>protocol_*</code>（6 个）。
              </p>
              <p className="nl-set-note">
                <strong>已支持算法</strong>：RSA PKCS#1 v1.5（含 512 位私有协议）、AES-CBC/ECB/GCM、DES/3DES、国密 SM4-CBC/ECB、RC4、XOR、
                MD5/SHA1/SHA256、HMAC-MD5/SHA1/SHA256、PBKDF2、base64/hex；传输层覆盖 HTTP/1.1、H2 上游、WebSocket、TCP/UDP 透明流与 QUIC 策略/可插拔接入点。
              </p>
              <p className="nl-set-note">
                <strong>原理边界（网络层做不到）</strong>：客户端内存/本地权益改写（Frida/Xposed、改 APK/SO/MMKV）、SSL Pinning 与自定义 TrustManager、
                设备内 mTLS 客户端私钥、TEE/白盒 SO 不可导出密钥、服务端二次计费验签（如搜狐 SDK 联合会员购买页）。这些不属于 netloom 可覆盖范围，
                网关既看不到也改不了客户端自身的校验结果。
              </p>
            </Card>

            <Card title="协议平台管理页 / REST / MCP 入口" desc="配置实时生效，升级保留配置；LAN API 需 API Key，经固件同源代理使用浏览器会话">
              <ol className="nl-set-steps">
                <li><strong>可视化管理页</strong>：浏览器打开 <code>https://&lt;网关IP&gt;/plugin_proxy/runhooks/api/protocol/ui</code>，
                  可查看并操作处理器开关与配额、TCP/UDP 数据面、QUIC 策略、密钥仓库与加密备份、扩展注册、协议描述、在线 crypto 诊断。</li>
                <li><strong>REST 总览</strong>：<code>GET /plugin_proxy/runhooks/api/protocol/overview</code> 返回 handlers / streams / keys / quic / quicHandlers / dataplane / extensions / capabilities；
                  算法清单 <code>GET .../capabilities</code>；在线纯计算诊断 <code>POST .../crypto</code>（<code>{'{"op":"hash","algo":"md5","data":"hello"}'}</code>）。</li>
                <li><strong>处理器操作</strong>：<code>POST .../handlers/&lt;name&gt;</code> <code>{'{"enabled":true}'}</code>；
                  配额 <code>POST .../handlers/&lt;name&gt;/limits</code> <code>{'{"maxRps":50,"maxInFlight":8}'}</code>（0=不限）；
                  重置统计 <code>POST .../handlers/&lt;name&gt;/reset</code>。</li>
                <li><strong>协议描述热注册</strong>：<code>GET .../specs</code> 列出；<code>POST .../specs</code> 提交 Spec JSON 立即注册，无需重启；
                  文件持久化在 <code>&lt;data-dir&gt;/protocol/specs/*.json</code>。</li>
                <li><strong>MCP 工具（6 个）</strong>：<code>protocol_overview</code>（总览）、<code>protocol_handler</code>（启停/配额/重置）、
                  <code>protocol_key</code>（密钥读写删与加密备份）、<code>protocol_spec</code>（新增/更新协议描述）、
                  <code>protocol_dataplane</code>（TCP/UDP 与 QUIC 配置）、<code>protocol_crypto</code>（纯计算加解密诊断）。
                  接入鉴权见「API 密钥」分区与 <code>docs/mcp.md</code>；仅 v1.7.3.1+ 引擎提供这些工具。</li>
              </ol>
            </Card>

            <Card title="原生处理器与内置 UPM 案例" desc="按优先级命中，panic 隔离 + 连续失败熔断，单个协议异常不会拖垮抓包主链路">
              <p className="nl-set-note">
                内置 <code>wasu-upm-native</code> 是华数TV UPM 加密通道的原生实现，完整替代历史上的外部 18993 中转：
                在 <code>/um</code> 登录响应替换公钥并置 <code>encryptV=2</code>，<code>/e</code>、<code>/p</code> 请求置 <code>V=2</code> 并用引擎私钥解密→服务端公钥重加密转发；
                响应解开后把 <code>price/originalPrice/isFee</code> 归零再签名回写客户端。客户端密钥对固定内嵌，重启免重新登录，运行期不经过任何外部中转。
              </p>
              <p className="nl-set-note">
                在管理页或 <code>GET .../handlers</code> 观察每个处理器 <code>hits / mutated / errors / panics / rejected / avgLatencyMs / circuitOpen / lastError</code>。
                出现 <code>circuitOpen:true</code> 说明连续失败已熔断，先查 <code>lastError</code>（多为密钥不匹配或加密口径变化），
                用 <code>POST .../crypto</code> 逐算法核对后再关闭/重置。
              </p>
            </Card>

            <Card title="协议描述 DSL 与 Goja 脚本 crypto" desc="大多数「解密 → 改字段 → 重加密 → 重签名」场景只需写一份 JSON，不必重编引擎">
              <p className="nl-set-note">
                流水线：<code>match → decode（编解码+解密）→ mutate（JSON 合并/删键/字面量替换）→ encode（重编码+加密）→ resign（HMAC/MD5 重签）→ scriptHook（Goja 受限 JS 变换）</code>。
                <code>decode/encode</code> 支持 <code>codec</code>（raw/base64/base64url/hex）、<code>cipher</code>（aes-cbc/ecb/gcm、des-cbc、3des-cbc、sm4-cbc/ecb、rc4、xor）、
                <code>keyFrom</code>（从 KeyStore 取密钥）与 <code>plugin</code>（自定义 CodecPlugin）；
                <code>extractKey</code> 可从响应 JSON 字段提取动态会话密钥，支持多轮握手；<code>keyProvider</code> / <code>signer</code> 引用扩展注册表中的插件。
              </p>
              <pre className="nl-set-note">{`POST /plugin_proxy/runhooks/api/protocol/specs
{
  "name": "demo-app-vip", "enabled": true, "priority": 50, "phase": "both",
  "match": {"hosts": ["api.demo.tv"], "paths": ["/v2/play"], "methods": ["POST"]},
  "decode": {"codec": "base64", "cipher": "aes-cbc", "keyFrom": {"scope":"demo","name":"k"},
             "iv": "00112233445566778899aabbccddeeff", "ivEncoding": "hex"},
  "mutate": {"json": {"isVip": 1, "price": 0}, "remove": ["previewLimit"]},
  "encode": {"codec": "base64", "cipher": "aes-cbc", "keyFrom": {"scope":"demo","name":"k"},
             "iv": "00112233445566778899aabbccddeeff", "ivEncoding": "hex"},
  "resign": {"algo": "hmac-sha256", "key": "sign-key", "header": "X-Sign", "format": "hex"},
  "extractKey": {"scope": "demo", "name": "k", "field": "data.key"}
}`}</pre>
              <p className="nl-set-note">
                <strong>Goja 脚本全局 <code>crypto</code></strong>（纯计算，无 require / 网络 / 文件，输入上限 4 MiB）：
                <code>b64encode/b64decode/hexencode/hexdecode</code>、<code>md5/sha1/sha256</code>、
                <code>hmac(algo,key,data)</code>、<code>deriveKey(secret,length)</code>、<code>xor(data,key)</code>、
                <code>symmetric(algo,keyB64,ivB64,dataB64,decrypt)</code>、
                <code>rsaEncrypt / rsaDecrypt / rsaSign</code>（参数均 base64，返回 base64）。
                例：<code>flow.request.headers['X-Sign'] = crypto.hmac('sha256','mykey', flow.request.body || '');</code>
              </p>
            </Card>

            <Card title="TCP/UDP 透明数据面与 QUIC 策略" desc="承接 HTTP(S) 之外的私有长连接与 QUIC/HTTP3；默认关闭，按需开启">
              <ol className="nl-set-steps">
                <li><strong>开启前准备</strong>：数据面本身不会自动改防火墙。先在网关配置 iptables/nftables REDIRECT 把目标流量引到 <code>tcpListen</code>（如 <code>0.0.0.0:18070</code>）；UDP 同理指向 <code>udpListen</code>（如 <code>0.0.0.0:18071</code>）。</li>
                <li><strong>配置方式</strong>：<code>POST /plugin_proxy/runhooks/api/protocol/dataplane</code> 或 MCP <code>protocol_dataplane</code>：
                  <code>{'{"enabled":true,"tcpListen":"0.0.0.0:18070","udpListen":"0.0.0.0:18071","quic":{"enabled":true,"block":false}}'}</code>。
                  热更新即时生效，统计见 <code>overview.dataplane</code>（tcpConns / tcpPassthru / udpPackets / quicHandled / quicBlocked / errors）。</li>
                <li><strong>帧改写</strong>：TCP 侧通过 <code>SO_ORIGINAL_DST</code> 读取 REDIRECT 原始目标，按 <code>StreamHandler</code> 匹配后调用 <code>OnStream</code> 接管；
                  未命中则透明转发。内置 <code>LengthPrefixCodec</code> + <code>FrameRelay</code> 处理长度前缀帧的双向解码→改写→重编码。</li>
                <li><strong>QUIC 两条路径</strong>：① 策略回退 <code>quic.enabled=true, quic.block=true</code> 丢弃 UDP/443 首包，逼客户端回退 TCP/TLS 由现有 CA MITM 解密；
                  ② 注册 <code>QUICHandler</code> 插件并设 <code>quic.intercept=true</code>，由 QUIC MITM 实现接管。强制 QUIC 不回退的客户端只能走第 ② 条。</li>
              </ol>
            </Card>

            <Card title="会话密钥与加密备份" desc="密钥按 scope+name 隔离、文件权限 0600；备份 AES-256-GCM + PBKDF2 加密，口令不落盘">
              <p className="nl-set-note">
                写入：<code>PUT .../keys</code> <code>{'{"scope":"app","name":"k","value":"...","ttlSec":3600}'}</code>；
                <code>GET .../keys</code> 查看；<code>DELETE .../keys</code> 删除。DSL 的 <code>keyFrom / extractKey</code> 与原生 Handler 共用同一仓库。
              </p>
              <p className="nl-set-note">
                导出：<code>POST .../keys/export</code> <code>{'{"passphrase":"你的强口令"}'}</code> → 得到 <code>backup</code> 字符串；
                导入：<code>POST .../keys/import</code> <code>{'{"passphrase":"你的强口令","backup":"..."}'}</code>。
                MCP 对应 <code>protocol_key</code> 的 <code>exportWith / importWith / backup</code> 参数。
              </p>
            </Card>

            <Card title="协议平台故障排查" desc="按顺序定位，先看总览与统计，再动配置">
              <ol className="nl-set-steps">
                <li><strong>处理器不生效</strong>：查 <code>GET .../overview</code> 的 <code>handlers[].enabled / circuitOpen / lastError</code>，确认 <code>match</code>（host/path/method）与 <code>priority</code>。</li>
                <li><strong>反复熔断</strong>：看 <code>lastError</code>，多为密钥不匹配或加解密口径变化；用 <code>POST .../crypto</code> 逐算法核对称/哈希/RSA 输出。</li>
                <li><strong>改包后服务端报签名错</strong>：补 <code>resign</code>（hmac/md5/sha1/sha256 + header + hex/base64）或注册 <code>Signer</code> 插件；确认签名覆盖的原文与 header 名。</li>
                <li><strong>私有 TCP 没被接管</strong>：确认数据面 <code>enabled=true</code>、iptables REDIRECT 指向 <code>tcpListen</code>、对应 <code>StreamHandler</code> 已启用且 <code>tcpConns</code> 增长。</li>
                <li><strong>客户端仍走 QUIC</strong>：设 <code>quic.block=true</code> 或注册 QUICHandler；查看 <code>quicBlocked</code>。</li>
                <li><strong>脚本报 crypto undefined</strong>：引擎需 ≥ v1.7.3.0；脚本里只使用上表纯计算 API，不要用 <code>require</code> / <code>fetch</code>。</li>
              </ol>
              <p className="nl-set-note">
                完整字段说明、开发接入示例与版本兼容请见仓库文档 <code>plugins/runhooks/go/docs/protocol-platform.md</code>；
                测试机 <code>192.168.9.1</code> 已升级到 v1.7.3.1，本页说明与线上能力一一对应。
              </p>
            </Card>

            <Card title="ca证书安装说明" desc="只分发 netloom-ca.pem 公钥证书，不要分享任何 CA 私钥；CA 证书从页面顶部「CA 证书」按钮下载">
              <p className="nl-set-note">
                按下方对应平台步骤安装并信任。Android 有两处互相独立的 CA 存储：系统设置的「用户凭据」(<code>/data/misc/user/0/cacerts-added/</code>) 与系统证书目录 (<code>/system/etc/security/cacerts/</code>)；非 Root 必须先装前者，Root 设备两处都要装。安装后仍无法解密的常见原因：浏览器使用了独立证书库、App 不信任用户 CA、证书固定（Certificate Pinning）、
                当前域名被解密范围排除。Firefox 需在“设置 → 隐私与安全 → 证书 → 查看证书 → 证书机构”中单独导入并允许标识网站。
              </p>
              <p className="nl-set-note">
                安卓非 Root 要看 App 的 HTTPS 明文：仅装用户 CA 不够（Android 7+ 默认不信任用户 CA、证书固定仍生效），
                需要对目标 App <strong>改包</strong>，把本页下载的 netloom-ca.pem 写进它的 Network Security Config。
                非 Root 下不存在「装一个插件 APK 就让其它 App 信任 CA」的方案；本页不提供任何 APK 下载。
              </p>
            </Card>

            <Card title="非 Root 安卓 App 解密判定" desc="网关只能看到经过它的流量；HTTPS 明文能否解开，由客户端是否信任 NetLoom CA 决定">
              <ol className="nl-set-steps">
                <li><strong>先做判定</strong>：按上方装好用户 CA → 用系统浏览器访问一个 HTTPS 站点。浏览器能看到明文、目标 App 看不到，说明问题在 App 侧（不信任用户 CA / 证书固定），网关侧再做什么也改变不了客户端的校验结果。</li>
                <li><strong>可解范围</strong>：HTTP 明文；系统浏览器与已单独导入 CA 的 Firefox；targetSdk &lt; 24 的老 App；自身 Network Security Config 显式信任 user CA 的 App。</li>
                <li><strong>不可解范围</strong>：Android 7+ 且 targetSdk ≥ 24 默认不信任用户 CA 的 App；启用证书固定（Certificate Pinning）或双向认证（mTLS）的 App；使用独立证书库的 App。装用户 CA、刷系统证书目录、网关 MITM 都不能绕过客户端自身的校验。</li>
                <li><strong>要看这类 App 的明文，非 Root 下只能对目标 App 逐个改包</strong>：<code>apktool d target.apk -o t</code> → 在 <code>t/res/xml/</code> 建 <code>network_security_config.xml</code>（base-config 的 trust-anchors 加 <code>certificates src="user"</code>，或把 netloom-ca.pem 放进 <code>res/raw/</code> 用 <code>src="@raw/netloom_ca"</code>）→ 在 <code>AndroidManifest.xml</code> 的 application 节点加 <code>android:networkSecurityConfig="@xml/network_security_config"</code> → <code>apktool b t -o patched.apk</code> → 用自己的 key 重签名 → <code>adb install patched.apk</code>。</li>
                <li><strong>改包边界</strong>：每个 App 单独做、会破坏原签名校验与完整性检查，加固 App 可能回编译失败；证书固定还需额外 hook（如注入 Frida Gadget）；本页不提供任何 APK 下载，也不存在「装一个插件就通杀」的方案。抓包（IP / 域名 / SNI / 流量统计）不受此限制，网关天然可见。</li>
              </ol>
            </Card>

            <Card title="Windows 10 / 11" desc="安装到“受信任的根证书颁发机构”，需要管理员权限">
              <ol className="nl-set-steps">
                <li>把 netloom-ca.pem 下载到“下载”目录。</li>
                <li>右键开始菜单，打开“终端（管理员）”或“Windows PowerShell（管理员）”。</li>
                <li>执行：<code>certutil -addstore -f Root "%USERPROFILE%\Downloads\netloom-ca.pem"</code></li>
                <li>也可用证书管理器导入：Win+R 运行 certlm.msc → 受信任的根证书颁发机构 → 证书 → 所有任务 → 导入。</li>
                <li>关闭并重新打开浏览器。仍报错时确认证书位于“受信任的根证书颁发机构”，不要放入“个人”。</li>
              </ol>
            </Card>

            <Card title="macOS" desc="写入系统钥匙串并设为信任根证书">
              <ol className="nl-set-steps">
                <li>把 netloom-ca.pem 下载到 Downloads 目录。</li>
                <li>在“终端”执行：<code>sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain "$HOME/Downloads/netloom-ca.pem"</code></li>
                <li>输入 Mac 管理员密码。也可双击证书导入“系统”钥匙串，再在“钥匙串访问”中把该证书设为“始终信任”。</li>
                <li>完全退出并重新打开浏览器；Firefox 仍需按上方说明在其独立证书库中导入。</li>
              </ol>
            </Card>

            <Card title="Linux" desc="系统证书库生效后，Chrome/Chromium 等使用系统库的浏览器可直接使用">
              <ol className="nl-set-steps">
                <li>Debian / Ubuntu：执行 <code>sudo cp netloom-ca.pem /usr/local/share/ca-certificates/netloom-ca.crt</code>，再执行 <code>sudo update-ca-certificates</code>。这里必须使用 .crt 扩展名。</li>
                <li>Fedora / RHEL / CentOS：执行 <code>sudo cp netloom-ca.pem /etc/pki/ca-trust/source/anchors/netloom-ca.pem</code>，再执行 <code>sudo update-ca-trust</code>。</li>
                <li>重新启动浏览器。Chrome/Chromium 如仍报错，打开 <code>chrome://settings/certificates</code>，在“证书机构”中导入并信任。</li>
                <li>Firefox 默认使用自己的证书库，需要单独导入；curl 等工具若使用自定义 CA 路径，也要同步更新。</li>
              </ol>
            </Card>

            <Card title="Android（非 Root）" desc="在系统设置安装用户 CA（必需步骤，无需 Root）；用户 CA 与系统 CA 是两处不同存储">
              <ol className="nl-set-steps">
                <li>把 netloom-ca.pem 下载到手机，进入“设置 → 安全 → 更多安全设置 → 加密与凭据 → 安装证书 → CA 证书”。不同品牌名称可能略有差异。</li>
                <li>选择 netloom-ca.pem，按提示设置锁屏密码并确认安装；系统会提示“网络可能受到监控”，这是用户 CA 的正常提示。这一步装的是<strong>用户 CA</strong>，证书落在 <code>/data/misc/user/0/cacerts-added/</code>（不同版本路径可能略有差异）。</li>
                <li>这一步<strong>不能跳过</strong>，Root 设备同样要先装：系统 CA 目录是另一处独立存储（<code>/system/etc/security/cacerts/</code>，Android 14+ 为 Conscrypt APEX 内的信任库），Magisk / KernelSU 的系统 CA 模块正是从用户 CA 目录扫描后合并注入的；只在系统目录放一份、系统设置里没装，模块就没有来源。</li>
                <li>先用系统浏览器验证 HTTPS。Android 7 及以上，面向该版本开发的 App 默认不信任用户 CA；非 Root 无法强制这类 App 使用它。</li>
                <li>证书固定（Pinning）仍可能导致 App 拒绝连接；安装 CA 不等于绕过 App 的证书固定。</li>
              </ol>
            </Card>

            <Card title="Android（Root）" desc="两处都要装：系统设置里的用户 CA + 系统 CA 目录；仍不能保证绕过证书固定">
              <ol className="nl-set-steps">
                <li><strong>先按上方「Android（非 Root）」在系统设置里安装一次用户 CA</strong>，并备份原始证书文件。两个路径不一样：用户 CA 在 <code>/data/misc/user/0/cacerts-added/</code>，系统 CA 在 <code>/system/etc/security/cacerts/</code>；两处都要有，只装一处不算完成。</li>
                <li>推荐用可信的 Magisk / KernelSU / APatch 系统 CA 模块（MoveCertificate 类）：它在开机时扫描用户 CA 目录并合并进系统信任库，重启即生效，不改动只读分区。Android 14+ 系统库已迁到 <code>/apex/com.android.conscrypt/cacerts/</code>，传统直接写 <code>/system/etc/security/cacerts/</code> 可能不生效，优先走模块。</li>
                <li>手动方式仅用于自己编译、可 remount 的设备：执行 <code>openssl x509 -subject_hash_old -in netloom-ca.pem</code> 取哈希值，把证书重命名为 <code>哈希值.0</code>，复制到 <code>/system/etc/security/cacerts/</code>，设置 root:root / 0644 并恢复该目录要求的 SELinux 标签，随后重启。动态分区设备不要强行挂载只读 system。</li>
                <li>重启后到“设置 → 受信任的凭据”，<strong>分别切到「用户」和「系统」两个标签页</strong>，两处都应能看到 netloom-ca；只出现在「用户」说明系统注入没成功，需检查模块或重启。</li>
                <li>证书固定（Pinning）与双向认证仍可能导致个别 App 拒绝连接；装两处 CA 不等于绕过 App 自身的校验。</li>
              </ol>
            </Card>
          </>
        ) : null}

        {section === "devices" ? (
          <>
            <Card title="已选设备" desc={`当前 ${(draft.selectedDevices ?? []).length} 台；不选＝不抓任何设备`}
              action={<Button size="sm" variant="outline" className="h-7 gap-1 text-[11px]"
                onClick={() => settingsAction("refresh-devices")} data-testid="settings-devices-refresh">
                <RefreshCw size={12} /> 刷新列表</Button>}>
              <div className="nl-set-chips">
                {(draft.selectedDevices ?? []).length === 0
                  ? <span className="nl-set-empty">暂无已选设备</span>
                  : (draft.selectedDevices ?? []).map((d, i) => (
                    <span className="nl-set-chip" key={`${d.ip}-${i}`}>
                      <b>{d.name || d.ip}</b>
                      {d.mac ? <small>{d.mac}</small> : null}
                      <button type="button" onClick={() => settingsAction("remove-selected", { index: i })} aria-label="移除"><X size={11} /></button>
                    </span>
                  ))}
              </div>
              <div className="nl-set-chips nl-set-chips--groups">
                {(draft.groups ?? []).length === 0 ? <span className="nl-set-empty">暂无分组</span> :
                  (draft.groups ?? []).map((g) => (
                    <span className="nl-set-chip nl-set-chip--group" key={g.name}>
                      <button type="button" onClick={() => settingsAction("apply-group", { name: g.name })}>{g.name}（{g.devices?.length ?? 0}）</button>
                      <button type="button" onClick={() => settingsAction("del-group", { name: g.name })} aria-label="删除分组"><Trash2 size={11} /></button>
                    </span>
                  ))}
              </div>
            </Card>
            <Card title="在线设备" desc="列表来自 DHCP 租约 + ARP 表；静态 IP 设备需先与路由器通信过">
              <div className="nl-set-row" style={{ marginBottom: 8 }}>
                <input
                  className="nl-set-input"
                  style={{ maxWidth: 320 }}
                  type="search"
                  placeholder="搜索主机名 / IP / MAC"
                  aria-label="搜索在线设备"
                  data-testid="settings-devices-search"
                  value={deviceQuery}
                  onChange={(e) => setDeviceQuery(e.target.value)}
                />
                {deviceKeyword ? (
                  <span className="nl-set-hint" data-testid="settings-devices-match">
                    匹配 {shownDevices.length} / {lanDevices.length} 台
                  </span>
                ) : null}
              </div>
              <div className="nl-set-devices">
                {lanDevices.length === 0 ? (
                  <span className="nl-set-empty">暂无在线设备，可在下方手动添加</span>
                ) : shownDevices.length === 0 ? (
                  <span className="nl-set-empty" data-testid="settings-devices-no-match">无匹配设备，试试别的关键词</span>
                ) : shownDevices.map((d, i) => {
                  const checked = (draft.selectedDevices ?? []).some(
                    (s) => (d.mac && s.mac === d.mac) || (d.ip_addr && s.ip === d.ip_addr),
                  )
                  return (
                    <label className={cn("nl-set-device", checked && "nl-set-device--on")} key={`${d.ip_addr}-${i}`}>
                      <input type="checkbox" checked={checked}
                        onChange={() => settingsAction("toggle-device", { device: d })} />
                      <b>{d.hostname || d.termname || "未命名设备"}</b>
                      <span className="nl-set-mono">{d.ip_addr}</span>
                      <span className="nl-set-mono">{d.mac}</span>
                      {checked ? <Check size={13} className="nl-set-check" /> : null}
                    </label>
                  )
                })}
              </div>
            </Card>
            <Card title="手动添加与分组" desc="填 IP 即可添加；存为分组会把当前已选设备一起保存">
              <div className="nl-set-grid">
                <Field label="IP"><input className="nl-set-input" placeholder="192.168.9.23" value={manual.ip}
                  onChange={(e) => setManual({ ...manual, ip: e.target.value })} /></Field>
                <Field label="MAC（可选）"><input className="nl-set-input" placeholder="可选" value={manual.mac}
                  onChange={(e) => setManual({ ...manual, mac: e.target.value })} /></Field>
                <Field label="名称（可选）"><input className="nl-set-input" placeholder="可选" value={manual.name}
                  onChange={(e) => setManual({ ...manual, name: e.target.value })} /></Field>
              </div>
              <div className="nl-set-row">
                <Button size="sm" className="gap-1.5" disabled={!manual.ip}
                  onClick={() => { settingsAction("add-manual", manual); setManual({ ip: "", mac: "", name: "" }) }}>
                  <Plus size={13} /> 添加并保存
                </Button>
              </div>
              <div className="nl-set-row">
                <input className="nl-set-input" style={{ maxWidth: 200 }} placeholder="分组名" value={groupName}
                  onChange={(e) => setGroupName(e.target.value)} />
                <Button size="sm" variant="outline" className="gap-1.5" disabled={!groupName}
                  onClick={() => { applySettings("group", { groupName }); setGroupName("") }}>
                  <Save size={13} /> 存为分组
                </Button>
              </div>
            </Card>
          </>
        ) : null}

        {section === "network" ? (
          <>
            <Card title="接口与端口" desc="留空＝全部接口；端口默认 80,443">
              <div className="nl-set-grid">
                <Field label="接口 / VLAN" hint="如 lan1,lan2">
                  <input className="nl-set-input" value={draft.interfaces ?? ""}
                    onChange={(e) => set("interfaces", e.target.value)} />
                </Field>
                <Field label="端口" hint="逗号分隔">
                  <input className="nl-set-input" value={draft.ports ?? "80,443"}
                    onChange={(e) => set("ports", e.target.value)} />
                </Field>
              </div>
              <SaveBar label="保存网络范围" onClick={() => applySettings("network", {
                interfaces: draft.interfaces ?? "", ports: draft.ports ?? "80,443",
              })} />
            </Card>
            <Card title="定时抓包" desc="按路由器本地时间生效"
              action={<Badge variant="outline" className="text-[10px]">
                {Number(draft.inWindow) === 1 ? "当前在时段内" : "当前不在时段内"}</Badge>}>
              <label className="nl-set-switch-row">
                <input type="checkbox" checked={Boolean(draft.schedEnabled)}
                  onChange={(e) => set("schedEnabled", e.target.checked)} />
                <span>启用定时抓包</span>
              </label>
              <div className="nl-set-grid">
                <Field label="开始"><input className="nl-set-input" placeholder="09:00" value={draft.schedStart ?? "09:00"}
                  onChange={(e) => set("schedStart", e.target.value)} /></Field>
                <Field label="结束"><input className="nl-set-input" placeholder="18:00" value={draft.schedStop ?? "18:00"}
                  onChange={(e) => set("schedStop", e.target.value)} /></Field>
              </div>
              <div className="nl-set-row">
                <span className="nl-set-label">快捷</span>
                <Button size="sm" variant="outline" className="h-7 text-[11px]"
                  onClick={() => set("schedDays", (draft.weekDays ?? []).map((d) => d.v))}>每天</Button>
                <Button size="sm" variant="outline" className="h-7 text-[11px]"
                  onClick={() => set("schedDays", (draft.weekDays ?? []).filter((d) => d.v <= 5).map((d) => d.v))}>工作日</Button>
                <Button size="sm" variant="outline" className="h-7 text-[11px]"
                  onClick={() => set("schedDays", (draft.weekDays ?? []).filter((d) => d.v >= 6).map((d) => d.v))}>周末</Button>
                <span className="nl-set-hint">已选 {(draft.schedDays ?? []).length} 天</span>
              </div>
              <div className="nl-set-chips">
                {(draft.weekDays ?? []).map((d) => {
                  const on = (draft.schedDays ?? []).includes(d.v)
                  return (
                    <button key={d.v} type="button" className={cn("nl-set-day", on && "nl-set-day--on")}
                      onClick={() => {
                        const cur = draft.schedDays ?? []
                        set("schedDays", on ? cur.filter((v) => v !== d.v) : [...cur, d.v])
                      }}>{d.n}</button>
                  )
                })}
              </div>
              <SaveBar label="保存时段" onClick={() => applySettings("schedule", {
                schedEnabled: draft.schedEnabled ?? false, schedStart: draft.schedStart ?? "09:00",
                schedStop: draft.schedStop ?? "18:00", schedDays: draft.schedDays ?? [],
              })} />
            </Card>
          </>
        ) : null}

        {section === "decrypt" ? (
          <>
            <Card title="域名" desc="命中规则的主机才做 HTTPS 解密">
              <div className="nl-set-grid">
                <Field label="模式"><ModeSelect value={draft.domainMode ?? "all_except"} options={MODE2}
                  onChange={(v) => set("domainMode", v)} /></Field>
                <Field label="域名列表" hint="逗号分隔，支持 * 通配" wide>
                  <input className="nl-set-input" placeholder="*.taobao.com,api.github.com"
                    value={draft.domains ?? ""} onChange={(e) => set("domains", e.target.value)} />
                </Field>
              </div>
            </Card>
            <Card title="目标 IP" desc="CIDR 或单 IP">
              <div className="nl-set-grid">
                <Field label="模式"><ModeSelect value={draft.dstIpMode ?? "all_except"} options={MODE2}
                  onChange={(v) => set("dstIpMode", v)} /></Field>
                <Field label="IP 列表" hint="逗号分隔" wide>
                  <input className="nl-set-input" placeholder="203.0.113.0/24,198.51.100.7"
                    value={draft.dstIps ?? ""} onChange={(e) => set("dstIps", e.target.value)} />
                </Field>
              </div>
            </Card>
            <Card title="国家地区" desc="需先下载 GEOIP 数据"
              action={<Badge variant="outline" className="text-[10px]">
                {Number(draft.geoLoaded) === 1 ? "GEOIP 已加载" : "GEOIP 未下载"}</Badge>}>
              <div className="nl-set-grid">
                <Field label="模式"><ModeSelect value={draft.geoMode ?? "off"} options={MODE3}
                  onChange={(v) => set("geoMode", v)} /></Field>
                <Field label="国家码" hint="两位国别码，逗号分隔" wide>
                  <input className="nl-set-input" placeholder="CN,US" value={draft.countries ?? ""}
                    onChange={(e) => set("countries", e.target.value)} />
                </Field>
              </div>
              <div className="nl-set-row">
                <Button size="sm" variant="outline" className="gap-1.5" onClick={() => settingsAction("geoip-update")}>
                  <Download size={13} /> 更新 GEOIP 数据
                </Button>
              </div>
              <SaveBar label="保存解密范围" onClick={() => applySettings("scope", scopeValues())} />
            </Card>
          </>
        ) : null}

        {section === "record" ? (
          <Card title="记录过滤" desc="下面任一项命中即视为「命中」；留空＝不限">
            <div className="nl-set-grid">
              <Field label="匹配模式"><ModeSelect value={draft.recordMode ?? "all_except"} options={MODE2}
                onChange={(v) => set("recordMode", v)} /></Field>
              <Field label="路径正则" hint="逗号分隔" wide>
                <input className="nl-set-input" placeholder="^/api/,^/v[0-9]+/" value={draft.paths ?? ""}
                  onChange={(e) => set("paths", e.target.value)} /></Field>
              <Field label="方法" hint="POST,PUT">
                <input className="nl-set-input" value={draft.methods ?? ""}
                  onChange={(e) => set("methods", e.target.value)} /></Field>
              <Field label="UA 包含" hint="逗号分隔">
                <input className="nl-set-input" value={draft.userAgents ?? ""}
                  onChange={(e) => set("userAgents", e.target.value)} /></Field>
              <Field label="JA3" hint="仅透明路径可算" wide>
                <input className="nl-set-input" value={draft.ja3 ?? ""}
                  onChange={(e) => set("ja3", e.target.value)} /></Field>
              <Field label="内容类型" hint="json,image,video,xml">
                <input className="nl-set-input" value={draft.contentTypes ?? ""}
                  onChange={(e) => set("contentTypes", e.target.value)} /></Field>
              <Field label="响应最小（B）">
                <input className="nl-set-input" type="number" value={draft.sizeMin ?? ""}
                  onChange={(e) => set("sizeMin", e.target.value)} /></Field>
              <Field label="响应最大（B）" hint="0＝不限">
                <input className="nl-set-input" type="number" value={draft.sizeMax ?? ""}
                  onChange={(e) => set("sizeMax", e.target.value)} /></Field>
            </div>
            <SaveBar label="保存记录范围" onClick={() => applySettings("scope", scopeValues())} />
          </Card>
        ) : null}

      </div>
    </div>
  )
}

