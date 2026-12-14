import { useCallback, useEffect, useRef, useState } from "react"

import {
  clearFlows,
  eventsURL,
  fetchCapturePaused,
  fetchDevices,
  fetchVersion,
  fetchFlowDetail,
  fetchFlows,
  setCapturePaused as putCapturePaused,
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
  capturePaused: boolean
  filter: FlowFilter
  setFilter: (next: FlowFilter) => void
  togglePause: () => Promise<void>
  clear: () => Promise<void>
  actionBusy: boolean
  /** [devices-source] 配置层权威设备清单，不随 flows 清空/重启而丢失。 */
  devices: DevicesSnapshot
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
  const [capturePaused, setCapturePaused] = useState(false)
  const [filter, setFilterState] = useState<FlowFilter>(emptyFlowFilter)
  const [actionBusy, setActionBusy] = useState(false)
  const [devices, setDevices] = useState<DevicesSnapshot>(emptyDevicesSnapshot)
  const filterRef = useRef(filter)
  filterRef.current = filter
  const esRef = useRef<EventSource | null>(null)
  // [version-drift] 首屏记录引擎版本；升级后引擎重启、SSE 重连或用户切回
  // 标签页时若发现版本变化，自动重载页面，避免旧标签页继续跑旧前端
  // (按 flows 聚合设备 → 显示 0 设备) 而必须人工刷新。
  const bootVersionRef = useRef<string | null>(null)
  const reloadingRef = useRef(false)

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

  useEffect(() => {
    const ac = new AbortController()
    setLoading(true)
    void (async () => {
      try {
        const [list, paused, devs, version] = await Promise.all([
          fetchFlows(ac.signal, filter),
          fetchCapturePaused(ac.signal),
          fetchDevices(ac.signal),
          fetchVersion(ac.signal),
        ])
        if (ac.signal.aborted) return
        setFlows(list)
        setCapturePaused(paused)
        setDevices(devs)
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
      void fetchDevices()
        .then((d) => setDevices(d))
        .catch(() => { /* 保留上一份权威清单，避免闪回 0 */ })
    })
    es.addEventListener("capture_paused", (ev: MessageEvent<string>) => {
      try {
        const data = JSON.parse(ev.data) as { paused?: boolean }
        setCapturePaused(Boolean(data.paused))
      } catch {
        // ignore
      }
    })
    // 引擎升级会断开 SSE；重连成功正是「引擎已换版本」的时刻
    es.onopen = () => { void checkVersion() }
    es.onerror = () => {
      if (es.readyState === EventSource.CLOSED) {
        setError("连接中断")
      }
    }

    return () => {
      es.close()
      esRef.current = null
    }
  }, [checkVersion])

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

  const togglePause = useCallback(async () => {
    setActionBusy(true)
    try {
      const next = await putCapturePaused(!capturePaused)
      setCapturePaused(next)
      setError(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : "暂停失败")
    } finally {
      setActionBusy(false)
    }
  }, [capturePaused])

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
    capturePaused,
    filter,
    setFilter,
    togglePause,
    clear,
    actionBusy,
    devices,
  }
}
