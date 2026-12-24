import type {
  DevicesSnapshot,
  FlowDTO,
  FlowFilter,
  FlowsResponse,
} from "@/lib/types"

// [plugin-proxy] <a href> 不经过 fetch/EventSource 包装, 必须在 URL 生成处就带上
// Vite base 前缀(/plugin_proxy/runhooks)。否则真机点「导出 HAR」「下载 CA」会
// 打到网关根路径 /api/... 被 Nginx 404 吃掉, 浏览器只能回退 download 属性存到
// 404 HTML。引擎同时在裸 /api/* 与 /plugin_proxy/runhooks/api/* 两套路径挂载
// (见 internal/api/server.go), 这里统一用带前缀的形式, 不再依赖运行期包装层。
const BASE = (import.meta.env.BASE_URL || "/").replace(/\/+$/, "")
export function apiURL(path: string): string {
  return `${BASE}${path}`
}

/** Same-origin control API (embedded SPA or Vite proxy). */
function statusQueryValue(raw: string): string | null {
  const s = raw.trim()
  if (!s) return null
  if (!/^\d{3}$/.test(s)) return null
  const n = Number(s)
  if (n < 100 || n > 599) return null
  return s
}

export function flowsURL(filter?: FlowFilter): string {
  if (!filter) return apiURL("/api/flows")
  const params = new URLSearchParams()
  if (filter.host.trim()) params.set("host", filter.host.trim())
  if (filter.method.trim()) params.set("method", filter.method.trim())
  const status = statusQueryValue(filter.status)
  if (status !== null) params.set("status", status)
  if (filter.q.trim()) params.set("q", filter.q.trim())
  if (filter.respType.trim()) params.set("resp_type", filter.respType.trim())
  if (filter.op === "or") params.set("op", "or")
  const conds = filter.conds
    .split("\n")
    .map((s) => s.trim())
    .filter(Boolean)
  for (const c of conds) params.append("cond", c)
  const qs = params.toString()
  return apiURL(qs ? `/api/flows?${qs}` : "/api/flows")
}

export function eventsURL(): string {
  return apiURL("/api/events")
}

export function healthURL(): string {
  return apiURL("/api/health")
}

/** [version-drift] 引擎版本，用于检测升级后旧标签页仍在跑旧前端。 */
export async function fetchVersion(signal?: AbortSignal): Promise<string> {
  const res = await fetch(healthURL(), { signal, cache: "no-store" })
  if (!res.ok) {
    throw new Error(`GET /api/health failed: ${res.status}`)
  }
  const d = (await res.json()) as { version?: string }
  return d.version ?? ""
}

export function caPemURL(): string {
  return apiURL("/api/ca.pem")
}

export function captureURL(): string {
  return apiURL("/api/capture")
}

/** [devices-source] 配置层观测设备的权威清单，与 /api/flows 的历史流解耦。 */
export function devicesURL(): string {
  return apiURL("/api/devices")
}

export async function fetchDevices(
  signal?: AbortSignal,
): Promise<DevicesSnapshot> {
  const res = await fetch(devicesURL(), { signal })
  if (!res.ok) {
    throw new Error(`GET /api/devices failed: ${res.status}`)
  }
  return (await res.json()) as DevicesSnapshot
}

export function exportHarURL(): string {
  return apiURL("/api/export/har")
}

// [v1.7.2.23] 全局「只代理 / 记录」开关已从页面移除: 记录与否改由需求组内
// 三态(又代理又记录 / 只代理不记录 / 不代理不记录)决定, 页面不再读写全局
// capture.paused。以下两个函数保留供后端与运维工具链使用(MCP 的
// set_capture_paused 工具、外壳 __align_capture_pause 仍走 /api/capture),
// 前端不再调用 —— 留着它们是为了不把后端 API 契约一起删掉。
export async function fetchCapturePaused(
  signal?: AbortSignal,
): Promise<boolean> {
  const res = await fetch(captureURL(), { signal })
  if (!res.ok) {
    throw new Error(`GET /api/capture failed: ${res.status}`)
  }
  const body = (await res.json()) as { paused?: boolean }
  return Boolean(body.paused)
}

export async function setCapturePaused(paused: boolean): Promise<boolean> {
  const res = await fetch(captureURL(), {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ paused }),
  })
  if (!res.ok) {
    throw new Error(`PUT /api/capture failed: ${res.status}`)
  }
  const body = (await res.json()) as { paused?: boolean }
  return Boolean(body.paused)
}

export async function clearFlows(): Promise<void> {
  const res = await fetch(flowsURL(), { method: "DELETE" })
  if (!res.ok) {
    throw new Error(`DELETE /api/flows failed: ${res.status}`)
  }
}

export function flowDetailURL(id: string): string {
  return apiURL(`/api/flows/${encodeURIComponent(id)}`)
}

/**
 * [perf-defect P1-1] 列表/SSE 用精简 DTO(无 body), 详情按需拉单条完整 DTO。
 * 详细 body/bodyDisplay/WSFrames 只在用户展开某条流量时才取, 避免一次性
 * 把 5000 条全量 body 推给每个客户端。
 */
export async function fetchFlowDetail(
  id: string,
  signal?: AbortSignal,
): Promise<FlowDTO> {
  const res = await fetch(flowDetailURL(id), { signal })
  if (!res.ok) {
    throw new Error(`GET /api/flows/${id} failed: ${res.status}`)
  }
  return (await res.json()) as FlowDTO
}

export async function fetchFlows(
  signal?: AbortSignal,
  filter?: FlowFilter,
): Promise<readonly FlowDTO[]> {
  const res = await fetch(flowsURL(filter), { signal })
  if (!res.ok) {
    throw new Error(`GET /api/flows failed: ${res.status}`)
  }
  const body = (await res.json()) as FlowsResponse
  return body.flows ?? []
}

export function flowIsTruncated(f: FlowDTO): boolean {
  return Boolean(f.request.truncated || f.response.truncated)
}

/** 原始请求 URL 里的 host(透明路径下是目标 IP)。 */
export function flowRawHost(f: FlowDTO): string {
  const raw = f.request.url ?? ""
  try {
    return new URL(raw).host || raw
  } catch {
    return raw
  }
}

/** 展示用主机名: 优先后端解析出的域名, 否则回退到 URL 里的 IP/host。 */
export function flowHost(f: FlowDTO): string {
  return f.domain?.trim() || flowRawHost(f)
}

export function flowPath(f: FlowDTO): string {
  const raw = f.request.url ?? ""
  try {
    const u = new URL(raw)
    return `${u.pathname}${u.search}`
  } catch {
    return raw
  }
}
