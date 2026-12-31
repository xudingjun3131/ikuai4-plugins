import { useMemo } from "react"

import { FilterBar } from "@/components/filter-bar"
import { TrafficDetail } from "@/components/traffic-detail"
import { flowHost, flowPath, flowRawHost } from "@/lib/api"
import { bytesOf, durationMs, formatMs, formatSize, shortAddr } from "@/lib/stats"
import { methodClass, statusClass } from "@/lib/tones"
import type { FlowDTO, FlowFilter } from "@/lib/types"

type Props = {
  readonly flows: readonly FlowDTO[]
  readonly selectedId: string | null
  readonly onSelect: (id: string | null) => void
  readonly selected: FlowDTO | null
  readonly loading: boolean
  readonly filter: FlowFilter
  readonly onFilter: (f: FlowFilter) => void
  readonly focusDevice: string | null
  readonly onClearFocus: () => void
  /** [live-refresh] 实时刷新开关(开=自动更新, 关=冻结列表) */
  readonly live: boolean
  readonly onToggleLive: () => void
  /** 手动立即拉取最新会话 */
  readonly onRefresh: () => void
  readonly refreshing: boolean
}

function timeOf(f: FlowDTO): string {
  const t = Date.parse(f.startedAt)
  if (Number.isNaN(t)) return "—"
  const d = new Date(t)
  const p = (n: number) => String(n).padStart(2, "0")
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
}

export function SessionsPanel({
  flows,
  selectedId,
  onSelect,
  selected,
  loading,
  filter,
  onFilter,
  focusDevice,
  onClearFocus,
  live,
  onToggleLive,
  onRefresh,
  refreshing,
}: Props) {
  const maxDur = Math.max(1, ...flows.map((f) => durationMs(f)))

  const groups = useMemo(() => {
    const m = new Map<string, FlowDTO[]>()
    for (const f of flows) {
      const key = shortAddr(f.clientAddr ?? "")
      const arr = m.get(key) ?? []
      arr.push(f)
      m.set(key, arr)
    }
    // [newest-first] 会话瀑布按时间倒序: 组内最新的会话排在最上面;
    // 组之间也按各组最新会话的时间倒序(最近有活动的设备排最前)。
    // 时间无法解析的(占位)排在最后。同毫秒的会话保持原有相对顺序(sort 稳定)。
    const ts = (f: FlowDTO): number => {
      const t = Date.parse(f.startedAt)
      return Number.isNaN(t) ? -1 : t
    }
    const entries = [...m.entries()]
    for (const [, arr] of entries) arr.sort((a, b) => ts(b) - ts(a))
    entries.sort((a, b) => ts(b[1][0]) - ts(a[1][0]))
    return entries
  }, [flows])

  return (
    <div className="nl-sessions">
      {focusDevice ? (
        <div className="nl-focus">
          已聚焦设备 <b>{focusDevice}</b> 的会话时间轴
          <button type="button" onClick={onClearFocus}>查看全网</button>
        </div>
      ) : null}

      <div className="nl-toolbar">
        <button
          type="button"
          className={`nl-live-btn${live ? " is-on" : ""}`}
          onClick={onToggleLive}
          data-testid="sessions-live-toggle"
          title={
            live
              ? "实时刷新已开启: 新会话自动出现在最上面"
              : "实时刷新已关闭: 列表已冻结, 点右侧刷新按钮手动拉取"
          }
        >
          <span className="nl-live-dot" />
          实时刷新 {live ? "开" : "关"}
        </button>
        <button
          type="button"
          className="nl-live-refresh"
          onClick={onRefresh}
          disabled={refreshing}
          data-testid="sessions-refresh"
          title="立即拉取最新会话"
        >
          {refreshing ? "刷新中…" : "刷新"}
        </button>
        <span className="nl-toolbar-hint">
          {live ? "新会话自动追加到最上面" : "列表已冻结, 可手动刷新"}
        </span>
      </div>

      <div className="nl-filter">
        <FilterBar filter={filter} onChange={onFilter} />
      </div>

      {loading && flows.length === 0 ? (
        <div className="nl-empty">
          <h3>正在载入会话…</h3>
          <p>从网关引擎拉取已记录的流量切片。</p>
        </div>
      ) : flows.length === 0 ? (
        <div className="nl-empty">
          <h3>时间轴还是空的</h3>
          <p>
            巡流把每条会话按发生时刻排成瀑布，并按设备分组，方便回看「某台设备在某段时间做了什么」。
            在插件页启动引擎、勾选抓包设备、点「开启记录」，并在客户端安装 CA 证书后即可看到数据。
          </p>
        </div>
      ) : (
        groups.map(([device, list]) => {
          const total = list.reduce((n, f) => n + bytesOf(f), 0)
          return (
            <section className="nl-group" key={device}>
              <div className="nl-group-head">
                <span className="nl-dot" style={{ background: "#0f766e" }} />
                <b>{device}</b>
                <span className="nl-group-meta">
                  {list.length} 会话 · {formatSize(total)}
                </span>
              </div>
              <div className="nl-waterfall">
                {list.map((f) => {
                  const method = (f.request.method ?? "—").toUpperCase()
                  const status = f.response.status ?? 0
                  const dur = durationMs(f)
                  return (
                    <button
                      type="button"
                      key={f.id}
                      className={`nl-row${selectedId === f.id ? " nl-row--selected" : ""}`}
                      onClick={() => onSelect(f.id)}
                      title="展开这一条会话的原始报文"
                    >
                      <span className="nl-row-time">{timeOf(f)}</span>
                      <span className={`nl-badge ${methodClass(method)}`}>{method}</span>
                      <span className="nl-row-main">
                        <span className="nl-row-host" title={`${flowRawHost(f)}${f.domain ? ` · ${f.domain}` : ""}`}>
                          {flowHost(f) || "—"}
                          {f.domain && flowRawHost(f) && flowRawHost(f) !== f.domain ? (
                            <small data-testid="session-host-ip" style={{ fontSize: 11, opacity: 0.6, marginLeft: 6 }}>
                              {flowRawHost(f)}
                            </small>
                          ) : null}
                        </span>
                        <span className="nl-row-path">{flowPath(f)}</span>
                      </span>
                      <span className="nl-row-bar" title={`耗时 ${formatMs(dur)}`}>
                        <i style={{ width: `${Math.max(4, (dur / maxDur) * 100)}%` }} />
                      </span>
                      <span className={`nl-badge ${statusClass(status)}`}>
                        {status > 0 ? status : "—"}
                      </span>
                      <span className="nl-row-meta">{formatSize(bytesOf(f))}</span>
                    </button>
                  )
                })}
              </div>
            </section>
          )
        })
      )}

      {selected ? (
        <>
          <div className="nl-drawer-backdrop" onClick={() => onSelect(null)} />
          <aside className="nl-drawer" data-testid="session-drawer">
            <div className="nl-drawer-head">
              <h3>会话切片</h3>
              <span>点开时间轴上的任一行，查看原始请求 / 响应</span>
              <button
                type="button"
                className="nl-drawer-close"
                aria-label="关闭"
                onClick={() => onSelect(null)}
              >
                ✕
              </button>
            </div>
            <div className="nl-drawer-body">
              <TrafficDetail flow={selected} />
            </div>
          </aside>
        </>
      ) : null}
    </div>
  )
}
