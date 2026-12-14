import { useEffect, useMemo, useState } from "react"

import {
  ConsoleFooter,
  ConsoleHeader,
  ViewDeck,
  type ToolId,
  type ViewId,
} from "@/components/console-shell"
import { DevicesPanel } from "@/components/devices"
import { ExplorerPanel } from "@/components/explorer-panel"
import { InsightsPanel } from "@/components/insights"
import { OverviewPanel } from "@/components/overview"
import { RestPanel } from "@/components/rest-panel"
import { RewritePanel } from "@/components/rewrite-panel"
import { SessionsPanel } from "@/components/sessions"
import { SettingsPanel } from "@/components/settings-panel"
import { ApiKeysPanel } from "@/components/apikeys-panel"
import { RuleLibraryPanel } from "@/components/rule-library"
import { SubscriptionsPanel } from "@/components/subscriptions"
import { GroupsPanel } from "@/components/groups"
import { TrafficDetail } from "@/components/traffic-detail"
import { TrafficList } from "@/components/traffic-list"
import { useFlows } from "@/hooks/use-flows"
import { buildStats, shortAddr } from "@/lib/stats"

// [IA v1.7.0.3] 需求组 IA: 「规则库 / 订阅 / 需求组」升为主视图; 运维工具箱只保留
// API 密钥、设置(含引擎停止/启动)、使用说明。原「条件」三个分页(解密/记录/网络)与
// 设备/规则/订阅三维抓包条件全部收进「需求组」这一个条件里, 旧深链落到该页。
const TOOL_HASH: Record<string, { view?: ViewId; tool?: ToolId }> = {
  rules: { view: "rules" },
  rulecenter: { view: "rules" },
  scripts: { view: "rules" },
  subs: { view: "subs" },
  groups: { view: "groups" },
  conditions: { view: "groups" },
  decrypt: { view: "groups" },
  record: { view: "groups" },
  network: { view: "groups" },
  rewrite: { tool: "rewrite" },
  rest: { tool: "rest" },
  explorer: { tool: "explorer" },
  service: { tool: "service" },
  help: { tool: "help" },
  devices: { tool: "devices" },
  apikey: { tool: "apikey" },
}

function toolFromHash(): { tool: ToolId; view: ViewId } | null {
  if (typeof window === "undefined") return null
  const m = /tool=([a-z]+)/.exec(window.location.hash || "")
  if (!m) return null
  const mapped = TOOL_HASH[m[1]]
  if (!mapped) return null
  return { tool: mapped.tool ?? "apikey", view: mapped.view ?? "toolbox" }
}

function App() {
  const initial = toolFromHash()
  const [view, setView] = useState<ViewId>(initial?.view ?? "overview")
  const [tool, setTool] = useState<ToolId>(initial?.tool ?? "apikey")
  const [focusDevice, setFocusDevice] = useState<string | null>(null)
  const ctx = useFlows()

  useEffect(() => {
    const onHash = () => {
      const next = toolFromHash()
      if (next) {
        setTool(next.tool)
        setView(next.view)
      }
    }
    window.addEventListener("hashchange", onHash)
    return () => window.removeEventListener("hashchange", onHash)
  }, [])

  // 会话/流量在浏览器侧从 /api/flows 聚合；设备则由 /api/devices 的配置层
  // 权威清单驱动，不随 flows 清空/重启而消失。
  const stats = useMemo(
    () => buildStats(ctx.flows, ctx.devices),
    [ctx.flows, ctx.devices],
  )
  const focusFlows = useMemo(
    () =>
      focusDevice === null
        ? ctx.flows
        : ctx.flows.filter((f) => shortAddr(f.clientAddr ?? "") === focusDevice),
    [ctx.flows, focusDevice],
  )

  const openDevice = (short: string): void => {
    setFocusDevice(short)
    setView("sessions")
  }

  const changeTool = (next: ToolId): void => {
    setTool(next)
    const hash = `#tool=${next}`
    if (window.location.hash !== hash) window.location.hash = hash
  }

  return (
    <div className="nl-app">
      <ConsoleHeader
        flowCount={ctx.flows.length}
        deviceCount={stats.devices.length}
        capturePaused={ctx.capturePaused}
        error={ctx.error}
        busy={ctx.actionBusy}
        onTogglePause={() => void ctx.togglePause()}
        onClear={() => void ctx.clear()}
      />
      <ViewDeck
        view={view}
        onChange={setView}
        flowCount={ctx.flows.length}
        tool={tool}
        onToolChange={changeTool}
      />

      <main className={`nl-main${view === "toolbox" ? " nl-main--toolbox" : ""}`}>
        {view === "overview" ? (
          <OverviewPanel stats={stats} onOpenDevices={() => setView("devices")} />
        ) : null}

        {view === "devices" ? (
          <DevicesPanel stats={stats} onFocus={openDevice} />
        ) : null}

        {view === "sessions" ? (
          <SessionsPanel
            flows={focusFlows}
            selectedId={ctx.selectedId}
            onSelect={ctx.select}
            selected={ctx.selected}
            loading={ctx.loading}
            filter={ctx.filter}
            onFilter={ctx.setFilter}
            focusDevice={focusDevice}
            onClearFocus={() => setFocusDevice(null)}
          />
        ) : null}

        {view === "insights" ? <InsightsPanel stats={stats} /> : null}

        {view === "rules" ? (
          <div className="nl-rc-wrap" data-testid="view-rules">
            <div className="nl-deck-sub">
              <span className="nl-deck-sub-label">规则库</span>
              <span className="nl-deck-sub-hint">规则与脚本都是卡片：写描述、点开看详情、可编辑；卡片只读显示被哪些需求组选中，选规则去「需求组」</span>
            </div>
            <div className="nl-rc-body">
              <RuleLibraryPanel />
            </div>
          </div>
        ) : null}

        {view === "subs" ? <SubscriptionsPanel /> : null}

        {view === "groups" ? <GroupsPanel /> : null}

        {view === "toolbox" ? (
          <>
            <div className="nl-tool-note">
              [IA v1.7.0.3] 运维工具箱只保留 API 密钥、设置、使用说明；「服务与端口」已升格为「设置」，含引擎停止/启动。抓包条件已合并进「需求组」，抓包总开关在顶部 ribbon。
            </div>
            <div className="nl-tool-frame">
              {tool === "rewrite" ? (
                <div className="nl-tool-grid nl-tool-grid--full">
                  <RewritePanel flows={ctx.flows} />
                </div>
              ) : null}
              {tool === "rest" ? (
                <div className="nl-tool-grid nl-tool-grid--full">
                  <RestPanel flowId={ctx.selectedId} />
                </div>
              ) : null}
              {tool === "apikey" ? (
                <div className="nl-tool-grid nl-tool-grid--full">
                  <ApiKeysPanel />
                </div>
              ) : null}
              {(tool === "service" || tool === "help" || tool === "devices") ? (
                <div className="nl-tool-grid nl-tool-grid--full">
                  <SettingsPanel section={tool} />
                </div>
              ) : null}
              {tool === "explorer" ? (
                <div className="nl-tool-grid nl-tool-grid--explorer">
                  <ExplorerPanel
                    flows={ctx.flows}
                    onHostFilter={(host: string) =>
                      ctx.setFilter({ ...ctx.filter, host })
                    }
                  />
                  <div className="nl-tool-split">
                    <TrafficList
                      flows={ctx.flows}
                      selectedId={ctx.selectedId}
                      onSelect={ctx.select}
                      loading={ctx.loading}
                    />
                    <TrafficDetail flow={ctx.selected} />
                  </div>
                </div>
              ) : null}
            </div>
          </>
        ) : null}
      </main>

      <ConsoleFooter
        flowCount={ctx.flows.length}
        deviceCount={stats.devices.length}
        capturePaused={ctx.capturePaused}
      />
    </div>
  )
}

export default App
