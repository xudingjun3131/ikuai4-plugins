import { useCallback, useEffect, useRef, useState } from "react"

import {
  clearFlows,
  eventsURL,
  fetchDevices,
  fetchVersion,
  fetchFlowDetail,
  fetchFlows,
} from "@/lib/api"
import {
  emptyDevicesSnapshot,
  emptyFlowFilter,
  type DevicesSnapshot,
  type FlowDTO,
  type FlowFilter,
  type SSEEventType,
} from "@/lib/types"
import { classifyResponseType } from "@/lib/resp-type"

function upsertFlow(list: readonly FlowDTO[], next: FlowDTO): FlowDTO[] {
  const idx = list.findIndex((f) => f.id === next.id)
  if (idx === -1) {
    return [next, ...list]
  }
  const copy = list.slice()
  copy[idx] = next
  return copy
}

function flowMatchesFilter(f: FlowDTO, filter: FlowFilter): boolean {
  const method = filter.method.trim()
  if (method && (f.request.method ?? "").toUpperCase() !== method.toUpperCase()) {
    return false
  }
  const statusRaw = filter.status.trim()
  if (statusRaw) {
    const n = Number(statusRaw)
    if (!Number.isNaN(n) && (f.response.status ?? 0) !== n) {
      return false
    }
  }
  const host = filter.host.trim().toLowerCase()
  if (host) {
    const hay = `${f.request.url ?? ""} ${f.domain ?? ""}`.toLowerCase()
    if (!hay.includes(host)) {
      return false
    }
  }
  const q = filter.q.trim().toLowerCase()
  if (q) {
    const hay = `${f.request.method ?? ""} ${f.request.url ?? ""} ${f.domain ?? ""} ${f.error ?? ""}`.toLowerCase()
    if (!hay.includes(q)) {
      return false
    }
  }
  // 响应类型下拉：只看响应 Content-Type，与后端 store.ClassifyResponseType 同分类。
  const respType = filter.respType.trim()
  if (respType && classifyResponseType(f.response.headers) !== respType) {
    return false
  }
  const rawConds = filter.conds
    .split("\n")
    .map((s) => s.trim())
    .filter(Boolean)
  if (rawConds.length === 0) return true
  const check = (raw: string): boolean => {
    const parts = raw.split(":")
    const field = (parts[0] ?? "q").toLowerCase()
    let op = "contains"
    let value = parts.slice(1).join(":")
    if (parts.length >= 3) {
      op = parts[1]!.toLowerCase()
      value = parts.slice(2).join(":")
    }
    let actual = ""
    switch (field) {
      case "method":
        actual = f.request.method ?? ""
        break
      case "status":
        actual = String(f.response.status ?? "")
        break
      case "host":
      case "url":
      case "q":
        actual = `${f.request.url ?? ""} ${f.domain ?? ""}`
        break
      case "highlight":
        actual = `${f.highlightColor ?? ""} ${f.highlightLabel ?? ""}`
        break
      default:
        actual = `${f.request.method ?? ""} ${f.request.url ?? ""}`
    }
    if (op === "eq" || op === "=") {
      return actual.toLowerCase() === value.toLowerCase()
    }
    if (op === "neq" || op === "!=") {
      return actual.toLowerCase() !== value.toLowerCase()
    }
    return actual.toLowerCase().includes(value.toLowerCase())
  }
  if (filter.op === "or") return rawConds.some(check)
  return rawConds.every(check)
}

export function useFlows(): {
  flows: readonly FlowDTO[]
  selectedId: string | null
  select: (id: string | null) => void
  selected: FlowDTO | null
  loading: boolean
  error: string | null
  filter: FlowFilter
  setFilter: (next: FlowFilter) => void
  clear: () => Promise<void>
  actionBusy: boolean
  /** [devices-source] 配置层权威设备清单，不随 flows 清空/重启而丢失。 */
  devices: DevicesSnapshot
  /** [live-refresh] 实时刷新开关: 开=订阅 SSE 自动更新, 关=冻结列表(可手动刷新) */
  live: boolean
  setLive: (on: boolean) => void
  /** 手动重拉会话列表与设备清单(实时关闭时的主要更新途径) */
  refresh: () => Promise<void>
} {
  const [flows, setFlows] = useState<readonly FlowDTO[]>([])
  const [selectedId, setSelectedId] = useState<string | null>(null)
  // [perf-defect P1-1] 列表/SSE 精简 DTO 不含 body; 详情按需拉单条完整 DTO。
  const [selectedDetail, setSelectedDetail] = useState<FlowDTO | null>(null)
  const [detailRefresh, setDetailRefresh] = useState(0)
  const selectedIdRef = useRef<string | null>(null)
  selectedIdRef.current = selectedId
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [filter, setFilterState] = useState<FlowFilter>(emptyFlowFilter)
  const [actionBusy, setActionBusy] = useState(false)
  const [devices, setDevices] = useState<DevicesSnapshot>(emptyDevicesSnapshot)
  // [live-refresh] 实时刷新开关, 默认开; 关掉后不再订阅 SSE, 列表冻结在当前快照
  const [live, setLive] = useState(true)
  const filterRef = useRef(filter)
  filterRef.current = filter
  const esRef = useRef<EventSource | null>(null)
  // [version-drift] 首屏记录引擎版本；升级后引擎重启、SSE 重连或用户切回
  // 标签页时若发现版本变化，自动重载页面，避免旧标签页继续跑旧前端
  // (按 flows 聚合设备 → 显示 0 设备) 而必须人工刷新。
  const bootVersionRef = useRef<string | null>(null)
  const reloadingRef = useRef(false)
  // [devices-source] 权威设备清单独立加载；首屏任一接口抖动都不能让它停在 0。
  const devicesLoadedRef = useRef(false)
  const lastDevicesFetchRef = useRef(0)

  const select = useCallback((id: string | null) => {
    setSelectedId(id)
  }, [])

  const setFilter = useCallback((next: FlowFilter) => {
    setFilterState(next)
  }, [])

  const checkVersion = useCallback(async () => {
    if (reloadingRef.current || document.visibilityState === "hidden") return
    try {
      const v = await fetchVersion()
      if (!v) return
      if (bootVersionRef.current === null) {
        bootVersionRef.current = v
        return
      }
      if (v !== bootVersionRef.current) {
        reloadingRef.current = true
        window.location.reload()
      }
    } catch {
      // 引擎重启瞬间 /api/health 可能短暂不可达，忽略，等下一次触发
    }
  }, [])

  // [devices-source] 设备清单单独拉取，失败重试直到成功；不参与首屏 Promise.all，
  // 避免 /api/health 或 /api/flows 一次抖动就让顶部设备数永久为 0。
  // force=true 用于首屏重试与配置变更；SSE onopen 走节流路径，避免连接抖动时反复重拉。
  const refreshDevices = useCallback(async (force = false, signal?: AbortSignal) => {
    const now = Date.now()
    if (!force && now - lastDevicesFetchRef.current < 5_000) return
    lastDevicesFetchRef.current = now
    try {
      const d = await fetchDevices(signal)
      if (signal?.aborted) return
      setDevices(d)
      if (d.source !== "unavailable") devicesLoadedRef.current = true
    } catch {
      // 保留上一份权威清单，由 boot 重试 / SSE onopen / devices.changed 继续拉
    }
  }, [])

  // 未拿到权威清单前按 3s 退避重试；成功后交给 SSE 事件与 onopen 重连触发，
  // 不再常驻轮询。覆盖「同版本引擎启停/重启」而无需依赖版本漂移重载。
  useEffect(() => {
    const ac = new AbortController()
    let timer: number | undefined
    const tick = async (): Promise<void> => {
      await refreshDevices(true, ac.signal)
      if (!devicesLoadedRef.current && !ac.signal.aborted) {
        timer = window.setTimeout(() => { void tick() }, 3_000)
      }
    }
    void tick()
    return () => {
      ac.abort()
      if (timer !== undefined) window.clearTimeout(timer)
    }
  }, [refreshDevices])

  useEffect(() => {
    const ac = new AbortController()
    setLoading(true)
    void (async () => {
      try {
        const [list, version] = await Promise.all([
          fetchFlows(ac.signal, filter),
          fetchVersion(ac.signal),
        ])
        if (ac.signal.aborted) return
        setFlows(list)
        if (version) bootVersionRef.current = version
        setError(null)
      } catch (e) {
        if (ac.signal.aborted) return
        setError(e instanceof Error ? e.message : "流量加载失败")
      } finally {
        if (!ac.signal.aborted) setLoading(false)
      }
    })()
    return () => ac.abort()
  }, [filter])

  // [perf-defect P1-1] 选中变化 / 该流量状态更新时, 按需拉单条完整 DTO。
  useEffect(() => {
    if (selectedId === null) {
      setSelectedDetail(null)
      return
    }
    const ac = new AbortController()
    void fetchFlowDetail(selectedId, ac.signal)
      .then((d) => {
        if (!ac.signal.aborted) setSelectedDetail(d)
      })
      .catch((e) => {
        if (!ac.signal.aborted && e instanceof Error && e.name !== "AbortError") {
          setError(e.message)
        }
      })
    return () => ac.abort()
  }, [selectedId, detailRefresh])

  useEffect(() => {
    // [live-refresh] 关闭实时刷新时不建立 SSE 连接: 列表冻结在当前快照,
    // 用户点"刷新"按钮手动拉一次即可。
    if (!live) return
    const es = new EventSource(eventsURL())
    esRef.current = es

    const onFlow = (type: SSEEventType) => (ev: MessageEvent<string>) => {
      try {
        const flow = JSON.parse(ev.data) as FlowDTO
        if (!flow?.id) return
        if (!flowMatchesFilter(flow, filterRef.current)) {
          setFlows((prev) => prev.filter((f) => f.id !== flow.id))
          return
        }
        setFlows((prev) =>
          type === "flow.added" || type === "flow.updated"
            ? upsertFlow(prev, flow)
            : prev,
        )
        // 当前选中项状态变化(如 pending→done, body 就绪)时刷新详情
        if (flow.id === selectedIdRef.current) {
          setDetailRefresh((n) => n + 1)
        }
      } catch {
        // ignore malformed payloads
      }
    }

    es.addEventListener("flow.added", onFlow("flow.added"))
    es.addEventListener("flow.updated", onFlow("flow.updated"))
    es.addEventListener("cleared", () => {
      // [devices-source] 只清历史流，设备清单是配置层状态，必须保留。
      setFlows([])
      setSelectedId(null)
    })
    es.addEventListener("devices.changed", () => {
      void refreshDevices(true)
    })
    // 引擎升级会断开 SSE；重连成功正是「引擎已换版本」的时刻。
    // 同版本重启时版本不变、不会 reload，故重连一律重拉权威设备清单自愈。
    es.onopen = () => {
      void checkVersion()
      void refreshDevices()
    }
    es.onerror = () => {
      if (es.readyState === EventSource.CLOSED) {
        setError("连接中断")
      }
    }

    return () => {
      es.close()
      esRef.current = null
    }
  }, [checkVersion, refreshDevices, live])

  // 用户切回标签页 + 60s 兜底：即使 SSE 不重连也能发现版本漂移
  useEffect(() => {
    const onVisible = () => { void checkVersion() }
    document.addEventListener("visibilitychange", onVisible)
    const timer = window.setInterval(() => { void checkVersion() }, 60_000)
    return () => {
      document.removeEventListener("visibilitychange", onVisible)
      window.clearInterval(timer)
    }
  }, [checkVersion])

  const clear = useCallback(async () => {
    setActionBusy(true)
    try {
      await clearFlows()
      setFlows([])
      setSelectedId(null)
      setSelectedDetail(null)
      setError(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : "清空失败")
    } finally {
      setActionBusy(false)
    }
  }, [])

  // [live-refresh] 手动刷新: 重新拉会话列表 + 设备清单。实时刷新关闭时,
  // 这是列表更新的主要途径; 开启时也可用(强制对齐服务端快照)。
  const refresh = useCallback(async () => {
    setLoading(true)
    try {
      const [list, version] = await Promise.all([
        fetchFlows(undefined, filterRef.current),
        fetchVersion(),
      ])
      setFlows(list)
      if (version) bootVersionRef.current = version
      setError(null)
      await refreshDevices(true)
    } catch (e) {
      setError(e instanceof Error ? e.message : "刷新失败")
    } finally {
      setLoading(false)
    }
  }, [refreshDevices])

  // 详情已拉到就优先用它(含完整 body), 否则退回列表精简项(元数据仍可显示)。
  const selected =
    selectedId === null
      ? null
      : (selectedDetail?.id === selectedId
          ? selectedDetail
          : (flows.find((f) => f.id === selectedId) ?? null))

  return {
    flows,
    selectedId,
    select,
    selected,
    loading,
    error,
    filter,
    setFilter,
    clear,
    actionBusy,
    devices,
    live,
    setLive,
    refresh,
  }
}
