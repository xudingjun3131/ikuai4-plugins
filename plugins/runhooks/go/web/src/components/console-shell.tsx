import { useEffect, useState } from "react"
import {
  Download, Eraser, Maximize2, Minimize2, Pause, Play, Power, PowerOff,
  RefreshCw, Shield,
} from "lucide-react"

import { caPemURL, exportHarURL } from "@/lib/api"
import { DEFAULT_STATE, parentCall, type ParentState } from "@/lib/parent-bridge"

export type ViewId = "overview" | "devices" | "sessions" | "insights" | "rules" | "subs" | "groups" | "toolbox"
export type ToolId =
  | "rules" | "subs" | "rest" | "explorer" | "scripts" | "rewrite"
  | "service" | "help" | "devices" | "network" | "decrypt" | "record"
  | "apikey"
  | "rulecenter" | "conditions"

const VIEWS: { id: ViewId; label: string; hint: string }[] = [
  { id: "overview", label: "总览", hint: "全网流量脉搏与关键指标" },
  { id: "devices", label: "设备星图", hint: "按局域网设备聚合的流量画像" },
  { id: "sessions", label: "会话瀑布", hint: "按时间轴回溯的会话切片" },
  { id: "insights", label: "域名洞察", hint: "域名热度、状态构成与慢端点" },
  { id: "rules", label: "规则库", hint: "公共规则 / 订阅生成 / 自定义三类卡片：描述、详情、编辑、只读显示被哪些需求组选中" },
  { id: "subs", label: "订阅", hint: "订阅解析出的条目卡片，可被需求组选择" },
  { id: "groups", label: "需求组", hint: "规则+脚本+设备+域名一个条件，勾选多组共同分析" },
]

// [IA v1.7.0.3] 运维工具箱收敛到 3 个: API 密钥 / 设置 / 使用说明。
// 「服务与端口」升格为「设置」: 引擎状态与启动/停止/重启也在这里(只管引擎进程,
// 抓包总开关仍在观测台顶部 ribbon)。原「条件」分页与三维抓包条件已并入
// 「需求组」主视图; 旧 tool id 仅保留深链兼容。
const TOOLS: { id: ToolId; label: string }[] = [
  { id: "apikey", label: "API 密钥" },
  { id: "service", label: "设置" },
  { id: "help", label: "使用说明" },
]

function BrandMark() {
  return (
    <svg className="nl-brand-mark" viewBox="0 0 64 64" fill="none" aria-hidden="true">
      <path
        d="M12 20c10 0 10 12 20 12s10-12 20-12"
        stroke="#14b8a6"
        strokeWidth="3"
        strokeLinecap="round"
      />
      <path
        d="M12 32c10 0 10 12 20 12s10-12 20-12"
        stroke="#7fd8c7"
        strokeWidth="3"
        strokeLinecap="round"
        strokeOpacity="0.75"
      />
      <path
        d="M12 44c10 0 10-12 20-12s10 12 20 12"
        stroke="#e0a23c"
        strokeWidth="3"
        strokeLinecap="round"
      />
      <circle cx="32" cy="32" r="5.5" fill="#0e211c" stroke="#eaf3ee" strokeWidth="2.5" />
    </svg>
  )
}

type HeaderProps = {
  readonly flowCount: number
  readonly deviceCount: number
  readonly capturePaused: boolean
  readonly error: string | null
  readonly busy: boolean
  readonly onTogglePause: () => void
  readonly onClear: () => void
}

/** Receives shell state and asks for an initial snapshot once the iframe loads. */
function useParentState(): ParentState {
  const [state, setState] = useState<ParentState>(DEFAULT_STATE)
  useEffect(() => {
    const onMessage = (e: MessageEvent): void => {
      if (e.source !== window.parent) return
      const d = e.data as Record<string, unknown> | null
      if (!d || d.__netloom !== 1 || d.type !== "state") return
      setState({
        status: Number(d.status) || 0,
        capture: Number(d.capture) || 0,
        rulesOn: Number(d.rulesOn) || 0,
        caok: Number(d.caok) || 0,
        flows: Number(d.flows) || 0,
        enginePaused: Number(d.enginePaused) || 0,
        fullscreen: Boolean(d.fullscreen),
        settingsOpen: Boolean(d.settingsOpen),
      })
    }
    window.addEventListener("message", onMessage)
    parentCall("state-request")
    return () => window.removeEventListener("message", onMessage)
  }, [])
  return state
}

export function ConsoleHeader({
  flowCount,
  deviceCount,
  capturePaused,
  error,
  busy,
  onTogglePause,
  onClear,
}: HeaderProps) {
  const host = useParentState()
  return (
    <header className="nl-ribbon">
      <div className="nl-brand">
        <BrandMark />
        <div>
          <h1 className="nl-brand-name">
            巡流 NetLoom
          </h1>
          <p className="nl-brand-sub">局域网流量观测台 · 运行于网关</p>
        </div>
      </div>

      <span className="nl-ribbon-spacer" />

      {error ? <span className="nl-ribbon-error" title={error}>{error}</span> : null}

      <span className={`nl-state${capturePaused ? " nl-state--paused" : ""}`}>
        {capturePaused ? <span className="nl-dot" style={{ background: "#e0a23c" }} /> : <span className="live-dot" />}
        {capturePaused ? "只代理 · 不记录" : "记录中 · 代理观测"}
      </span>
      <span className="nl-ribbon-count">
        {flowCount.toLocaleString()} 会话 / {deviceCount} 设备
      </span>

      <div className="nl-ribbon-actions">
        <button
          type="button"
          className={`nl-btn nl-btn--icon ${host.capture === 1 ? "nl-btn--capture-on" : "nl-btn--capture-off"}`}
          title={host.capture === 1
            ? "关闭抓包: 撤销 80/443 引流规则并暂停记录"
            : "开启抓包: 自动拉起引擎并下发 80/443 引流规则"}
          aria-label={host.capture === 1 ? "关闭抓包" : "开启抓包"}
          data-testid="parent-capture"
          data-state={host.capture === 1 ? "on" : "off"}
          onClick={() => parentCall("capture", { on: host.capture !== 1 })}
        >
          {host.capture === 1 ? <Power size={14} /> : <PowerOff size={14} />}
        </button>
        <button
          type="button"
          className="nl-btn nl-btn--icon"
          title="刷新插件状态"
          aria-label="刷新状态"
          data-testid="parent-refresh"
          onClick={() => parentCall("refresh")}
        >
          <RefreshCw size={14} />
        </button>
        <button
          type="button"
          className={`nl-btn${capturePaused ? " nl-btn--primary" : ""}`}
          title={capturePaused
            ? "开启记录用于流量分析；规则与脚本改写始终保持"
            : "切到只代理：转发与规则/脚本改写继续，新增会话不落库"}
          onClick={onTogglePause}
          disabled={busy}
          data-testid="toggle-pause"
        >
          {capturePaused ? <Play size={14} /> : <Pause size={14} />}
          {capturePaused ? "开启记录" : "只代理"}
        </button>
        <button
          type="button"
          className="nl-btn"
          onClick={onClear}
          disabled={busy || flowCount === 0}
          data-testid="clear-flows"
        >
          <Eraser size={14} />
          清空
        </button>
        <a className="nl-btn" href={exportHarURL()} download="netloom.har" data-testid="export-har">
          <Download size={14} />
          导出 HAR
        </a>
        <a className="nl-btn" href={caPemURL()} download="netloom-ca.pem" data-testid="download-ca">
          <Shield size={14} />
          CA 证书
        </a>
        <button
          type="button"
          className="nl-btn nl-btn--icon"
          title={host.fullscreen ? "退出全屏" : "全屏观测台"}
          aria-label="全屏切换"
          data-testid="parent-fullscreen"
          onClick={() => parentCall(host.fullscreen ? "exit-fullscreen" : "fullscreen")}
        >
          {host.fullscreen ? <Minimize2 size={14} /> : <Maximize2 size={14} />}
        </button>
      </div>
    </header>
  )
}

type DeckProps = {
  readonly view: ViewId
  readonly onChange: (v: ViewId) => void
  readonly flowCount: number
  readonly tool: ToolId
  readonly onToolChange: (t: ToolId) => void
}

export function ViewDeck({ view, onChange, flowCount, tool, onToolChange }: DeckProps) {
  return (
    <>
      <div className="nl-deck">
        <div className="nl-deck-tabs">
          {VIEWS.map((v) => (
            <button
              key={v.id}
              type="button"
              title={v.hint}
              data-testid={`view-${v.id}`}
              className={`nl-deck-tab${view === v.id ? " nl-deck-tab--active" : ""}`}
              onClick={() => onChange(v.id)}
            >
              {v.label}
              {v.id === "sessions" ? <span className="nl-deck-num">{flowCount}</span> : null}
            </button>
          ))}
        </div>
        <span className="nl-deck-divider" />
        <button
          type="button"
          title="单请求调试工具(次级)"
          data-testid="view-toolbox"
          className={`nl-deck-tab${view === "toolbox" ? " nl-deck-tab--active" : ""}`}
          onClick={() => onChange("toolbox")}
        >
          运维工具箱
        </button>
        <span className="nl-ribbon-spacer" />
        <span className="nl-deck-tag">GATEWAY CONSOLE</span>
      </div>

      {view === "toolbox" ? (
        <div className="nl-deck-sub">
          <span className="nl-deck-sub-label">次级工具</span>
          {TOOLS.map((t) => (
            <button
              key={t.id}
              type="button"
              className={`nl-deck-tool${tool === t.id ? " nl-deck-tool--active" : ""}`}
              data-testid={`tool-${t.id}`}
              onClick={() => onToolChange(t.id)}
            >
              {t.label}
            </button>
          ))}
        </div>
      ) : null}
    </>
  )
}

type FooterProps = {
  readonly flowCount: number
  readonly deviceCount: number
  readonly capturePaused: boolean
}

export function ConsoleFooter({ flowCount, deviceCount, capturePaused }: FooterProps) {
  return (
    <footer className="nl-foot">
      <span>
        巡流 NetLoom · <strong>运行于网关</strong>：抓包、解密与统计全部在路由器本地完成，数据不出局域网
      </span>
      <span className="nl-foot-spacer" />
      <span>
        观测会话 <strong>{flowCount}</strong> · 观测设备 <strong>{deviceCount}</strong> · 记录状态{" "}
        <strong>{capturePaused ? "已暂停" : "实时"}</strong>
      </span>
    </footer>
  )
}

/** [v1.7.1.1] 原插件页顶部常驻状态条的内容迁入运维工具箱：一行紧凑状态卡。
 *  数据源仍是外壳 postMessage 推来的插件层状态，不新增 API，也不在主视图占高。 */
export function ToolboxStatus({
  flowCount,
  deviceCount,
}: {
  readonly flowCount: number
  readonly deviceCount: number
}) {
  const host = useParentState()
  return (
    <div className="nl-tool-status" data-testid="toolbox-status">
      <span className="nl-tool-status-title" data-testid="toolbox-status-title">控制台状态</span>
      <span className={`nl-tool-status-chip${host.status === 1 ? " is-on" : " is-off"}`} data-testid="toolbox-status-engine">
        引擎{host.status === 1 ? "运行中" : "已停止"}
      </span>
      <span className={`nl-tool-status-chip${host.rulesOn === 1 ? " is-on" : " is-off"}`} data-testid="toolbox-status-rules">
        规则{host.rulesOn === 1 ? "生效" : "未生效"}
      </span>
      <span className={`nl-tool-status-chip${host.caok === 1 ? " is-on" : " is-off"}`} data-testid="toolbox-status-ca">
        CA{host.caok === 1 ? "已生成" : "未生成"}
      </span>
      <span className="nl-tool-status-chip" data-testid="toolbox-status-capture">
        {host.capture === 1 ? (host.enginePaused === 1 ? "抓包已暂停" : "抓包中") : "抓包已关"}
      </span>
      <span className="nl-tool-status-count" data-testid="toolbox-status-count">
        {flowCount.toLocaleString()} 会话 / {deviceCount} 设备
      </span>
      <button type="button" className="nl-tool-status-refresh" data-testid="toolbox-status-refresh"
        onClick={() => parentCall("refresh")}>
        刷新状态
      </button>
    </div>
  )
}
