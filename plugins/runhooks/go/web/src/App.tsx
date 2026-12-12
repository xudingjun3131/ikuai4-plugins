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
import { RulesPanel } from "@/components/rules-panel"
import { ScriptsPanel } from "@/components/scripts-panel"
import { SessionsPanel } from "@/components/sessions"
import { SettingsPanel } from "@/components/settings-panel"
import { SubsPanel } from "@/components/subs-panel"
import { ApiKeysPanel } from "@/components/apikeys-panel"
import { TrafficDetail } from "@/components/traffic-detail"
import { TrafficList } from "@/components/traffic-list"
import { useFlows } from "@/hooks/use-flows"
import { buildStats, shortAddr } from "@/lib/stats"

// [v1.1.8] 插件外壳页「断点改包」按钮通过 #tool=rewrite 深链进本页;
// hashchange 监听让已打开的观测台无需重载即可切到该工具。
// [IA v1.3] 旧 tool id 映射进新页: 规则/断点/脚本/订阅 → rulecenter 对应段;
// 解密/记录/网络 → conditions 对应段。深链 #tool=xxx 保持可用。
const TOOL_HASH: Record<string, { tool: ToolId; seg?: string }> = {
  rulecenter: { tool: "rulecenter", seg: "rules" },
  conditions: { tool: "conditions", seg: "decrypt" },
  rules: { tool: "rulecenter", seg: "rules" },
  rewrite: { tool: "rulecenter", seg: "rewrite" },
  subs: { tool: "rulecenter", seg: "subs" },
  rest: { tool: "rest" },
  explorer: { tool: "explorer" },
  scripts: { tool: "rulecenter", seg: "scripts" },
  service: { tool: "service" },
  help: { tool: "help" },
  devices: { tool: "devices" },
  network: { tool: "conditions", seg: "network" },
  decrypt: { tool: "conditions", seg: "decrypt" },
  record: { tool: "conditions", seg: "record" },
  apikey: { tool: "apikey" },
}

function toolFromHash(): { tool: ToolId; seg?: string; view: ViewId } | null {
  if (typeof window === "undefined") return null
  const m = /tool=([a-z]+)/.exec(window.location.hash || "")
  if (!m) return null
  const mapped = TOOL_HASH[m[1]]
  if (!mapped) return null
  return { tool: mapped.tool, seg: mapped.seg, view: "toolbox" }
}

function App() {
  const initial = toolFromHash()
  const [view, setView] = useState<ViewId>(initial?.view ?? "overview")
  const [tool, setTool] = useState<ToolId>(initial?.tool ?? "rulecenter")
  const [seg, setSeg] = useState<string>(initial?.seg ?? "rules")
  const [condSeg, setCondSeg] = useState<string>(initial?.tool === "conditions" && initial.seg ? initial.seg : "decrypt")
  const [focusDevice, setFocusDevice] = useState<string | null>(null)
  const ctx = useFlows()

  useEffect(() => {
    const onHash = () => {
      const next = toolFromHash()
      if (next) {
        setTool(next.tool)
        if (next.seg) setSeg(next.seg)
        if (next.tool === "conditions" && next.seg) setCondSeg(next.seg)
        setView(next.view)
      }
    }
    window.addEventListener("hashchange", onHash)
    return () => window.removeEventListener("hashchange", onHash)
  }, [])

  // 全部统计在浏览器侧从 /api/flows 聚合 —— 这是网关观测台独有的视角
  const stats = useMemo(() => buildStats(ctx.flows), [ctx.flows])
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

        {view === "toolbox" ? (
          <>
            <div className="nl-tool-note">
              [IA v1.3] 「规则」= 拦截规则 + 断点改包 + 脚本 + 订阅（一页四段，支持 JSON/YAML 粘贴导入与模板）；「条件」= 解密范围 + 记录范围 + 网络范围（统一条件设置）。观测台主视角仍是「全网设备 · 时间轴 · 域名画像」。
            </div>
            <div className="nl-tool-frame">
              {tool === "rulecenter" ? (
                <div className="nl-rc-wrap" data-testid="rulecenter">
                  <div className="nl-deck-sub" data-testid="rulecenter-segments">
                    <span className="nl-deck-sub-label">规则</span>
                    {[["rules", "拦截规则"], ["rewrite", "断点改包"], ["scripts", "脚本"], ["subs", "订阅"]].map(([sid, label]) => (
                      <button
                        key={sid}
                        type="button"
                        className={`nl-deck-tool${seg === sid ? " nl-deck-tool--active" : ""}`}
                        data-testid={`rulecenter-seg-${sid}`}
                        onClick={() => setSeg(sid)}
                      >
                        {label}
                      </button>
                    ))}
                  </div>
                  <div className="nl-rc-body">
                    {seg === "rules" ? (
                      <div className="nl-tool-grid nl-tool-grid--rules">
                        <div className="nl-tool-split">
                          <TrafficList
                            flows={ctx.flows}
                            selectedId={ctx.selectedId}
                            onSelect={ctx.select}
                            loading={ctx.loading}
                          />
                          <TrafficDetail flow={ctx.selected} />
                        </div>
                        <RulesPanel />
                      </div>
                    ) : null}
                    {seg === "rewrite" ? (
                      <div className="nl-tool-grid nl-tool-grid--full">
                        <RewritePanel flows={ctx.flows} />
                      </div>
                    ) : null}
                    {seg === "scripts" ? (
                      <div className="nl-tool-grid nl-tool-grid--full">
                        <ScriptsPanel />
                      </div>
                    ) : null}
                    {seg === "subs" ? (
                      <div className="nl-tool-grid nl-tool-grid--full">
                        <SubsPanel />
                      </div>
                    ) : null}
                  </div>
                </div>
              ) : null}
              {tool === "conditions" ? (
                <div className="nl-rc-wrap" data-testid="conditions">
                  <div className="nl-deck-sub" data-testid="conditions-segments">
                    <span className="nl-deck-sub-label">条件</span>
                    {[["decrypt", "解密范围"], ["record", "记录范围"], ["network", "网络范围"]].map(([sid, label]) => (
                      <button
                        key={sid}
                        type="button"
                        className={`nl-deck-tool${condSeg === sid ? " nl-deck-tool--active" : ""}`}
                        data-testid={`conditions-seg-${sid}`}
                        onClick={() => setCondSeg(sid)}
                      >
                        {label}
                      </button>
                    ))}
                  </div>
                  <div className="nl-rc-body">
                    <div className="nl-tool-grid nl-tool-grid--full">
                      <SettingsPanel section={condSeg as "decrypt" | "record" | "network"} />
                    </div>
                  </div>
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
