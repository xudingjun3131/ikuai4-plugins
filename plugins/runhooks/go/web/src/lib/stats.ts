import type { DevicesSnapshot, FlowDTO } from "@/lib/types"

/**
 * 观测台数据模型: 会话/流量由 /api/flows 聚合，但「设备」以 /api/devices
 * 的配置层权威清单为准。历史上设备也由 flows 按 clientAddr 聚合，导致
 * 清空流、引擎重启、或记录条件未命中时设备数变 0，跳板机一条流又被算成设备。
 */

export const BUCKETS = 24

export type DeviceStat = {
  addr: string
  short: string
  /** 配置层登记名(devices.json)，未登记则缺省 */
  name?: string
  count: number
  bytes: number
  errors: number
  topHost: string
  lastAt: number
  spark: number[]
}

export type Bucket = { t: number; label: string; count: number; bytes: number }

export type HostStat = {
  host: string
  /** 该域名对应的目标 IP(透明路径下 URL 里带的), 无则空 */
  ip: string
  count: number
  bytes: number
  errors: number
  avgMs: number
}

export type StatusMix = {
  ok: number
  redirect: number
  clientErr: number
  serverErr: number
  pending: number
}

export type Stats = {
  total: number
  bytes: number
  devices: DeviceStat[]
  buckets: Bucket[]
  hosts: HostStat[]
  status: StatusMix
  methods: { name: string; count: number }[]
  errorRate: number
  from: number
  to: number
  spanMs: number
}

function ts(s?: string): number {
  if (!s) return 0
  const n = Date.parse(s)
  return Number.isNaN(n) ? 0 : n
}

export function bytesOf(f: FlowDTO): number {
  return (f.request.size ?? 0) + (f.response.size ?? 0)
}

export function durationMs(f: FlowDTO): number {
  const a = ts(f.startedAt)
  const b = ts(f.doneAt)
  if (!a || !b) return 0
  return Math.max(0, b - a)
}

export function isError(f: FlowDTO): boolean {
  const s = f.response.status ?? 0
  return Boolean(f.error) || s >= 400 || f.state === "error"
}

/** 原始 URL 里的 host(透明路径下通常是目标 IP)。 */
export function rawHostOf(f: FlowDTO): string {
  const raw = f.request.url ?? ""
  try {
    return new URL(raw).host || raw
  } catch {
    return raw
  }
}

/** 分组/展示用的主机名: 优先后端解出的域名, 否则退回 URL 里的 IP/host。 */
export function hostOf(f: FlowDTO): string {
  return f.domain?.trim() || rawHostOf(f)
}

/** clientAddr 形如 192.168.1.23:54321, 去掉端口作为「设备」身份。 */
export function shortAddr(addr: string): string {
  if (!addr) return "未知设备"
  if (addr.startsWith("[")) {
    const i = addr.indexOf("]")
    return i > 0 ? addr.slice(0, i + 1) : addr
  }
  const idx = addr.lastIndexOf(":")
  return idx > 0 && /^\d+$/.test(addr.slice(idx + 1)) ? addr.slice(0, idx) : addr
}

function clock(t: number): string {
  const d = new Date(t)
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`
}

type DeviceAcc = {
  addr: string
  count: number
  bytes: number
  errors: number
  lastAt: number
  hosts: Map<string, number>
  spark: number[]
}

type HostAcc = {
  count: number
  bytes: number
  errors: number
  totalMs: number
  done: number
  ips: Map<string, number>
}

export function buildStats(
  flows: readonly FlowDTO[],
  snapshot?: DevicesSnapshot,
  bucketCount = BUCKETS,
): Stats {
  const times = flows.map((f) => ts(f.startedAt)).filter((t) => t > 0)
  const to = times.length ? Math.max(...times) : Date.now()
  const min = times.length ? Math.min(...times) : to
  // 至少 5 分钟的观测窗口, 避免只有两三条流时时间轴被压成一根柱子
  const spanMs = Math.max(to - min, 5 * 60_000)
  const from = to - spanMs
  const step = spanMs / bucketCount

  const buckets: Bucket[] = Array.from({ length: bucketCount }, (_, i) => {
    const t = from + i * step
    return { t, label: clock(t), count: 0, bytes: 0 }
  })

  // [devices-source] 先把配置层的观测设备放进 devMap：即使一条流都没有，
  // 顶部统计与设备星图也必须稳定显示这些设备。
  const authoritative = snapshot?.devices ?? []
  // [devices-source] 权威清单未就绪(source=unavailable)时同样禁止用 flows 反推设备，
  // 否则首屏失败会静默退回 v1.7.0.7 的旧错误算法(跳板机一条流算成一个设备)。
  const strictDevices =
    snapshot !== undefined &&
    (snapshot.scope === "selected" || snapshot.source === "unavailable")
  const devMap = new Map<string, DeviceAcc>()
  for (const dev of authoritative) {
    const s = shortAddr(dev.ip)
    if (devMap.has(s)) continue
    devMap.set(s, {
      addr: dev.ip,
      count: 0, bytes: 0, errors: 0, lastAt: 0,
      hosts: new Map<string, number>(),
      spark: Array.from({ length: bucketCount }, () => 0),
    })
  }
  const hostMap = new Map<string, HostAcc>()
  const methodMap = new Map<string, number>()
  const status: StatusMix = { ok: 0, redirect: 0, clientErr: 0, serverErr: 0, pending: 0 }
  let bytes = 0
  let errors = 0

  for (const f of flows) {
    const t = ts(f.startedAt)
    const b = bytesOf(f)
    const host = hostOf(f) || "—"
    const err = isError(f)
    const short = shortAddr(f.clientAddr ?? "")
    bytes += b
    if (err) errors += 1

    if (t > 0) {
      const idx = Math.min(bucketCount - 1, Math.max(0, Math.floor((t - from) / step)))
      buckets[idx]!.count += 1
      buckets[idx]!.bytes += b
    }

    // flows 只补会话/字节指标，不决定设备是否存在
    let d = devMap.get(short)
    if (!d && !strictDevices) {
      d = {
        addr: f.clientAddr ?? short,
        count: 0, bytes: 0, errors: 0, lastAt: 0,
        hosts: new Map<string, number>(),
        spark: Array.from({ length: bucketCount }, () => 0),
      }
      devMap.set(short, d)
    }
    if (d) {
      d.count += 1
      d.bytes += b
      if (err) d.errors += 1
      if (t > d.lastAt) d.lastAt = t
      d.hosts.set(host, (d.hosts.get(host) ?? 0) + 1)
      if (t > 0) {
        const idx = Math.min(bucketCount - 1, Math.max(0, Math.floor((t - from) / step)))
        d.spark[idx] = (d.spark[idx] ?? 0) + 1
      }
    }

    const h = hostMap.get(host) ?? { count: 0, bytes: 0, errors: 0, totalMs: 0, done: 0, ips: new Map<string, number>() }
    h.count += 1
    // 记录该域名下出现过的原始目标 IP, 供「域名 + IP」双行展示
    const rawHost = rawHostOf(f)
    if (rawHost && rawHost !== host) {
      h.ips.set(rawHost, (h.ips.get(rawHost) ?? 0) + 1)
    }
    h.bytes += b
    if (err) h.errors += 1
    const ms = durationMs(f)
    if (ms > 0) {
      h.totalMs += ms
      h.done += 1
    }
    hostMap.set(host, h)

    const m = (f.request.method ?? "—").toUpperCase()
    methodMap.set(m, (methodMap.get(m) ?? 0) + 1)

    const s = f.response.status ?? 0
    if (s >= 500) status.serverErr += 1
    else if (s >= 400) status.clientErr += 1
    else if (s >= 300) status.redirect += 1
    else if (s >= 200) status.ok += 1
    else status.pending += 1
  }

  const metaByShort = new Map(authoritative.map((d) => [shortAddr(d.ip), d] as const))
  const devices: DeviceStat[] = [...devMap.entries()]
    .map(([short, d]) => {
      let topHost = "—"
      let topN = 0
      for (const [h, n] of d.hosts) {
        if (n > topN) {
          topN = n
          topHost = h
        }
      }
      return {
        addr: d.addr,
        short,
        name: metaByShort.get(short)?.name,
        count: d.count,
        bytes: d.bytes,
        errors: d.errors,
        topHost,
        lastAt: d.lastAt,
        spark: d.spark,
      }
    })
    .sort((a, b) => b.bytes - a.bytes || b.count - a.count)

  const hosts: HostStat[] = [...hostMap.entries()]
    .map(([host, h]) => {
      let ip = ""
      let ipN = 0
      for (const [candidate, n] of h.ips) {
        if (n > ipN) { ipN = n; ip = candidate }
      }
      return {
        host,
        ip,
        count: h.count,
        bytes: h.bytes,
        errors: h.errors,
        avgMs: h.done ? h.totalMs / h.done : 0,
      }
    })
    .sort((a, b) => b.count - a.count)

  const methods = [...methodMap.entries()]
    .map(([name, count]) => ({ name, count }))
    .sort((a, b) => b.count - a.count)

  return {
    total: flows.length,
    bytes,
    devices,
    buckets,
    hosts,
    status,
    methods,
    errorRate: flows.length ? (errors / flows.length) * 100 : 0,
    from,
    to,
    spanMs,
  }
}

export function formatSize(n: number): string {
  if (n <= 0) return "0 B"
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(2)} MB`
  return `${(n / (1024 * 1024 * 1024)).toFixed(2)} GB`
}

export function formatMs(ms: number): string {
  if (ms <= 0) return "—"
  if (ms < 1000) return `${Math.round(ms)} ms`
  return `${(ms / 1000).toFixed(2)} s`
}
