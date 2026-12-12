import { apiURL } from "@/lib/api"
import { useCallback, useEffect, useState } from "react"
import { ClipboardPaste, Plus, Trash2 } from "lucide-react"

import { Button } from "@/components/ui/button"
import { cn } from "@/lib/utils"

// [unified-rules v1.4] 「规则」一页: 引擎规则(拦截/替换/改头/本地应答/高亮…)、
// 脚本、订阅、预制规则是同一个列表里的条目——每行类型徽章 + 启停 + 删除;
// 顶部「新增」下拉(意图式: 快速表单 / URL订阅 / 脚本) + 「导入」(JSON/YAML/
// 外部导出包自动识别)。不再有四个拼接面板。

type Match = { host?: string; path?: string; methods?: string[] }
type Rule = {
  id: string
  enabled: boolean
  type: string
  match: Match
  header?: { phase: string; set?: Record<string, string>; remove?: string[] }
  body_replace?: { phase: string; from: string; to: string; regex?: boolean }
  map_local?: { status: number; file: string; body?: string }
  access_control?: { cidrs?: string[]; action?: string }
  gateway?: { upstream: string }
  mirror_remote?: { url: string }
  secondary_proxy?: { proxy_url: string }
  reverse_proxy?: { listen: string; target: string }
  highlight?: { color: string; label?: string }
}
type Sub = {
  id: string
  name: string
  url: string
  format: string
  enabled: boolean
  rule_count?: number
  rewrite_count?: number
  last_error?: string
}
type URow = {
  kind: "rule" | "script" | "sub"
  key: string
  badge: string
  title: string
  summary: string
  enabled?: boolean
  deleteTarget: string
  rule?: Rule
  sub?: Sub
}

const TYPE_LABEL: Record<string, string> = {
  host_block: "拦截", host_allow: "放行", header: "改头",
  body_replace: "替换", map_local: "本地应答", ssl_bypass: "SSL直连",
  access_control: "访问控制", gateway: "网关", mirror_remote: "镜像",
  secondary_proxy: "二级代理", reverse_proxy: "反向代理", highlight: "高亮",
}

function summarizeRule(r: Rule): string {
  const parts: string[] = []
  const m = r.match ?? {}
  if (m.host) parts.push(m.host)
  if (m.path) parts.push(m.path)
  if (r.header) {
    for (const [k, v] of Object.entries(r.header.set ?? {})) parts.push(`${r.header.phase}: ${k}=${v}`)
    for (const k of r.header.remove ?? []) parts.push(`去头: ${k}`)
  }
  if (r.body_replace) parts.push(`替换 ${r.body_replace.from} → ${r.body_replace.to}${r.body_replace.regex ? " (正则)" : ""}`)
  if (r.map_local) parts.push(`应答 ${r.map_local.status} ${r.map_local.file || r.map_local.body?.slice(0, 30) || ""}`)
  if (r.access_control) parts.push(`ACL ${(r.access_control.cidrs ?? []).join(",")}`)
  if (r.gateway) parts.push(`网关 ${r.gateway.upstream}`)
  if (r.mirror_remote) parts.push(`镜像 ${r.mirror_remote.url}`)
  if (r.reverse_proxy) parts.push(`${r.reverse_proxy.listen} → ${r.reverse_proxy.target}`)
  if (r.highlight) parts.push(r.highlight.label || r.highlight.color)
  return parts.join("  ")
}

const QUICK_ACTIONS = [
  { value: "block", label: "拦截请求" },
  { value: "replace", label: "替换响应内容" },
  { value: "setheader", label: "设置响应头" },
  { value: "cors", label: "加 CORS 放行" },
  { value: "nocsp", label: "去 CSP" },
  { value: "highlight", label: "高亮标记" },
]

export function UnifiedRulesPanel({ initialFilter }: { initialFilter?: string }) {
  const [rules, setRules] = useState<Rule[]>([])
  const [scripts, setScripts] = useState<string[]>([])
  const [subs, setSubs] = useState<Sub[]>([])
  const [filter, setFilter] = useState<"all" | "rule" | "script" | "sub">(
    initialFilter === "scripts" ? "script" : initialFilter === "subs" ? "sub" : "all",
  )
  const [addKind, setAddKind] = useState<"none" | "quick" | "sub" | "script">("none")
  const [showImport, setShowImport] = useState(false)
  const [importText, setImportText] = useState("")
  const [error, setError] = useState<string | null>(null)
  const [msg, setMsg] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  /* 快速添加字段(引擎规则) */
  const [qHost, setQHost] = useState("")
  const [qAction, setQAction] = useState<"block" | "replace" | "setheader" | "cors" | "nocsp" | "highlight">("block")
  const [qFrom, setQFrom] = useState("")
  const [qTo, setQTo] = useState("")
  const [qRegex, setQRegex] = useState(true)
  const [qHeader, setQHeader] = useState("")
  const [qValue, setQValue] = useState("")
  /* 订阅/脚本添加字段 */
  const [subName, setSubName] = useState("")
  const [subUrl, setSubUrl] = useState("")
  const [scName, setScName] = useState("")
  const [scContent, setScContent] = useState("")

  const load = useCallback(async () => {
    try {
      const [rr, ss, sb] = await Promise.all([
        fetch(apiURL("/api/rules")),
        fetch(apiURL("/api/scripts")),
        fetch(apiURL("/api/subscriptions")),
      ])
      if (!rr.ok || !ss.ok || !sb.ok) {
        setError(`加载失败 (${rr.status}/${ss.status}/${sb.status})`)
        return
      }
      const rj = (await rr.json()) as { rules?: Rule[] }
      const sj = (await ss.json()) as { scripts?: string[] }
      const sbj = (await sb.json()) as { subs?: Sub[] }
      setRules(rj.rules ?? [])
      setScripts(sj.scripts ?? [])
      setSubs(sbj.subs ?? [])
      setError(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : "加载失败")
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  async function toggleRule(r: Rule) {
    setBusy(true)
    try {
      const res = await fetch(apiURL(`/api/rules/${r.id}`), {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ ...r, enabled: !r.enabled }),
      })
      if (!res.ok) {
        setError(await res.text())
        return
      }
      setError(null)
      await load()
    } catch (e) {
      setError(e instanceof Error ? e.message : "操作失败")
    } finally {
      setBusy(false)
    }
  }

  async function toggleSub(s: Sub) {
    setBusy(true)
    try {
      const res = await fetch(apiURL(`/api/subscriptions/${s.id}`), {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ ...s, enabled: !s.enabled }),
      })
      if (!res.ok) {
        setError(await res.text())
        return
      }
      setError(null)
      await load()
    } catch (e) {
      setError(e instanceof Error ? e.message : "操作失败")
    } finally {
      setBusy(false)
    }
  }

  async function deleteRow(row: URow) {
    setBusy(true)
    setError(null)
    try {
      const res = await fetch(apiURL(row.deleteTarget), { method: "DELETE" })
      if (!res.ok && res.status !== 204) {
        setError(await res.text())
        return
      }
      setMsg("已删除")
      await load()
    } catch (e) {
      setError(e instanceof Error ? e.message : "删除失败")
    } finally {
      setBusy(false)
    }
  }

  async function addQuick(): Promise<void> {
    if (!qHost.trim()) {
      setError("请填写域名")
      return
    }
    const rule: Rule = { id: "", enabled: true, type: "host_block", match: { host: qHost.trim() } }
    if (qAction === "block") {
      rule.type = "host_block"
    } else if (qAction === "replace") {
      if (!qFrom.trim()) {
        setError("请填写要查找的内容")
        return
      }
      rule.type = "body_replace"
      rule.body_replace = { phase: "response", from: qFrom, to: qTo, regex: qRegex }
    } else if (qAction === "setheader") {
      if (!qHeader.trim()) {
        setError("请填写头名")
        return
      }
      rule.type = "header"
      rule.header = { phase: "response", set: { [qHeader.trim()]: qValue } }
    } else if (qAction === "cors") {
      rule.type = "header"
      rule.header = { phase: "response", set: { "Access-Control-Allow-Origin": "*", "Access-Control-Allow-Headers": "*" } }
    } else if (qAction === "nocsp") {
      rule.type = "header"
      rule.header = { phase: "response", remove: ["Content-Security-Policy"] }
    } else {
      rule.type = "highlight"
      rule.highlight = { color: "#f59e0b", label: "标记" }
    }
    const res = await fetch(apiURL("/api/rules"), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(rule),
    })
    if (!res.ok) {
      setError(await res.text())
      return
    }
    setMsg("已添加规则")
    setQHost("")
    setQFrom("")
    setQTo("")
    setQHeader("")
    setQValue("")
    await load()
  }

  async function addSub() {
    if (!subUrl.trim()) {
      setError("请填写订阅地址")
      return
    }
    const res = await fetch(apiURL("/api/subscriptions"), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ url: subUrl.trim(), name: subName.trim(), format: "auto", interval_min: 0 }),
    })
    if (!res.ok) {
      setError(await res.text())
      return
    }
    setMsg("已添加订阅(自动拉取并生成规则/脚本)")
    setSubName("")
    setSubUrl("")
    await load()
  }

  async function addScript() {
    if (!scName.trim() || !scContent.trim()) {
      setError("请填写脚本名和内容")
      return
    }
    const res = await fetch(apiURL("/api/scripts/import"), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ name: scName, content: scContent }),
    })
    if (!res.ok) {
      setError(await res.text())
      return
    }
    setMsg("已添加脚本")
    setScName("")
    setScContent("")
    await load()
  }

  async function doImport() {
    if (!importText.trim()) {
      setError("请先粘贴内容")
      return
    }
    const res = await fetch(apiURL("/api/rules/import"), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ format: "auto", text: importText }),
    })
    if (!res.ok) {
      setError(await res.text())
      return
    }
    const data = (await res.json()) as { imported?: number }
    setMsg(`已导入 ${data.imported ?? 0} 条规则`)
    setImportText("")
    setShowImport(false)
    await load()
  }

  async function onToggle(row: URow) {
    if (row.rule) {
      await toggleRule(row.rule)
    } else if (row.sub) {
      await toggleSub(row.sub)
    }
  }

  const rows: URow[] = [
    ...rules.map((r) => ({
      kind: "rule" as const,
      key: `rule:${r.id}`,
      badge: TYPE_LABEL[r.type] ?? r.type,
      title: r.id,
      summary: summarizeRule(r),
      enabled: r.enabled,
      deleteTarget: `/api/rules/${r.id}`,
      rule: r,
    })),
    ...scripts.map((n) => ({
      kind: "script" as const,
      key: `script:${n}`,
      badge: "脚本",
      title: n,
      summary: "JS 钩子脚本(对所有流量执行, 在脚本内自行按域名判断)",
      deleteTarget: `/api/scripts/${n}`,
    })),
    ...subs.map((s) => ({
      kind: "sub" as const,
      key: `sub:${s.id}`,
      badge: "订阅",
      title: s.name,
      summary: `${s.url} · 规则${s.rule_count ?? 0}/改写${s.rewrite_count ?? 0}${s.last_error ? ` · ${s.last_error}` : ""}`,
      enabled: s.enabled,
      deleteTarget: `/api/subscriptions/${s.id}`,
      sub: s,
    })),
  ]
  const visible = rows.filter(
    (r) => filter === "all" || (filter === "rule" && r.kind === "rule") || (filter === "script" && r.kind === "script") || (filter === "sub" && r.kind === "sub"),
  )

  return (
    <div className="flex h-full min-h-0 flex-col" data-testid="unified-rules">
      <div className="flex flex-wrap items-center gap-2 border-b border-border/70 px-4 py-2" data-testid="unified-toolbar">
        <select
          className="nl-set-input h-8 w-28"
          value={addKind}
          onChange={(e) => setAddKind(e.target.value as typeof addKind)}
          data-testid="ur-add-kind"
        >
          <option value="none">新增…</option>
          <option value="quick">新增规则</option>
          <option value="sub">新增订阅(URL)</option>
          <option value="script">新增脚本</option>
        </select>
        <Button size="xs" variant="ghost" onClick={() => setShowImport((v) => !v)} data-testid="ur-import-toggle">
          <ClipboardPaste className="h-3 w-3" /> 导入 JSON/YAML
        </Button>
        <div className="ml-auto flex items-center gap-1" data-testid="ur-filters">
          {(["all", "rule", "script", "sub"] as const).map((k) => (
            <button
              key={k}
              type="button"
              className={`rounded-full border px-2.5 py-1 text-[11px] ${filter === k ? "bg-primary text-primary-foreground" : "border-border text-muted-foreground"}`}
              onClick={() => setFilter(k)}
              data-testid={`ur-filter-${k}`}
            >
              {k === "all" ? "全部" : k === "rule" ? "规则" : k === "script" ? "脚本" : "订阅"}
            </button>
          ))}
        </div>
      </div>

      {addKind === "quick" ? (
        <div className="flex flex-wrap items-center gap-2 border-b border-border/70 px-4 py-2" data-testid="ur-quick-form">
          <input className="nl-set-input h-8 w-44" placeholder="域名，支持 * 通配" value={qHost} onChange={(e) => setQHost(e.target.value)} data-testid="ur-quick-host" />
          <select className="nl-set-input h-8 w-36" value={qAction} onChange={(e) => setQAction(e.target.value as typeof qAction)} data-testid="ur-quick-action">
            {QUICK_ACTIONS.map((a) => (
              <option key={a.value} value={a.value}>{a.label}</option>
            ))}
          </select>
          {qAction === "replace" ? (
            <>
              <input className="nl-set-input h-8 w-44" placeholder="查找内容" value={qFrom} onChange={(e) => setQFrom(e.target.value)} data-testid="ur-quick-from" />
              <input className="nl-set-input h-8 w-40" placeholder="替换为" value={qTo} onChange={(e) => setQTo(e.target.value)} data-testid="ur-quick-to" />
              <label className="flex items-center gap-1 text-[11px] text-muted-foreground">
                <input type="checkbox" checked={qRegex} onChange={(e) => setQRegex(e.target.checked)} /> 正则
              </label>
            </>
          ) : null}
          {qAction === "setheader" ? (
            <>
              <input className="nl-set-input h-8 w-32" placeholder="头名" value={qHeader} onChange={(e) => setQHeader(e.target.value)} data-testid="ur-quick-hname" />
              <input className="nl-set-input h-8 w-44" placeholder="头值" value={qValue} onChange={(e) => setQValue(e.target.value)} data-testid="ur-quick-hval" />
            </>
          ) : null}
          <Button size="sm" disabled={busy} onClick={() => void addQuick()} data-testid="ur-add">
            <Plus className="mr-1 h-3 w-3" /> 添加
          </Button>
        </div>
      ) : null}
      {addKind === "sub" ? (
        <div className="flex flex-wrap items-center gap-2 border-b border-border/70 px-4 py-2" data-testid="ur-sub-form">
          <input className="nl-set-input h-8 w-36" placeholder="订阅备注名" value={subName} onChange={(e) => setSubName(e.target.value)} data-testid="ur-sub-name" />
          <input className="nl-set-input h-8 w-72" placeholder="订阅地址 http(s)://…（QuanX/Loon/Surge/规则列表自动识别）" value={subUrl} onChange={(e) => setSubUrl(e.target.value)} data-testid="ur-sub-url" />
          <Button size="sm" disabled={busy} onClick={() => void addSub()} data-testid="ur-sub-add">
            <Plus className="mr-1 h-3 w-3" /> 添加订阅
          </Button>
        </div>
      ) : null}
      {addKind === "script" ? (
        <div className="border-b border-border/70 px-4 py-2" data-testid="ur-script-form">
          <div className="flex flex-wrap items-center gap-2">
            <input className="nl-set-input h-8 w-56" placeholder="脚本名(如 my-hook.js)" value={scName} onChange={(e) => setScName(e.target.value)} data-testid="ur-script-name" />
            <Button size="sm" disabled={busy} onClick={() => void addScript()} data-testid="ur-script-add">
              <Plus className="mr-1 h-3 w-3" /> 添加脚本
            </Button>
          </div>
          <textarea
            className="mt-2 h-28 w-full resize-y rounded border border-border bg-card/60 p-2 font-mono text-[11px] text-foreground"
            placeholder="function onRequest(flow){…} / function onResponse(flow){…}"
            value={scContent}
            onChange={(e) => setScContent(e.target.value)}
            data-testid="ur-script-content"
          />
        </div>
      ) : null}

      {showImport ? (
        <div className="border-b border-border/70 bg-card/40 px-4 py-2" data-testid="ur-import-box">
          <p className="mb-2 text-[11px] text-muted-foreground">
            粘贴 JSON / YAML(单条/数组/rules 包装)或外部工具导出包, 自动识别导入; URL 订阅用上方「新增订阅」。
          </p>
          <textarea
            className="h-32 w-full resize-y rounded border border-border bg-card/60 p-2 font-mono text-[11px] text-foreground"
            value={importText}
            onChange={(e) => setImportText(e.target.value)}
            data-testid="ur-import-text"
          />
          <div className="mt-2 flex items-center gap-2">
            <Button size="xs" variant="outline" disabled={busy} onClick={() => void doImport()} data-testid="ur-import-submit">
              <ClipboardPaste className="mr-1 h-3 w-3" /> 导入规则
            </Button>
            <Button size="xs" variant="ghost" onClick={() => setShowImport(false)}>收起</Button>
          </div>
        </div>
      ) : null}

      {error ? <p className="px-4 py-1 text-xs text-destructive" data-testid="ur-error">{error}</p> : null}
      {msg && !error ? <p className="px-4 text-xs text-emerald-500" data-testid="ur-msg">{msg}</p> : null}

      <div className="min-h-0 flex-1 overflow-auto px-4 pb-4" data-testid="unified-list">
        {visible.length === 0 ? (
          <p className="rounded-lg border border-border bg-card/60 p-3 text-xs text-muted-foreground">
            还没有任何条目。点上方「新增」下拉或「导入 JSON/YAML」, 支持规则、脚本、URL 订阅。
          </p>
        ) : null}
        {visible.map((row) => (
          <div key={row.key} className="mb-1.5 flex items-start justify-between gap-2 rounded border border-border bg-card/60 px-3 py-2" data-testid={`ur-row-${row.kind}`}>
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-1.5">
                {row.enabled !== undefined ? (
                  <button
                    type="button"
                    title={row.enabled ? "停用" : "启用"}
                    className="h-4 w-7 rounded-full border border-border p-0.5"
                    onClick={() => void onToggle(row)}
                    data-testid={`ur-toggle-${row.key}`}
                  >
                    <span className={cn("block h-2.5 w-2.5 rounded-full transition-transform", row.enabled ? "translate-x-3 bg-primary" : "bg-muted-foreground")} />
                  </button>
                ) : null}
                <span className="rounded bg-primary/15 px-1 py-0.5 text-[10px] font-medium text-primary">{row.badge}</span>
                <span className="truncate text-xs font-medium text-foreground">{row.title}</span>
              </div>
              <p className="mt-1 break-all font-mono text-[10px] text-muted-foreground">{row.summary}</p>
            </div>
            <div className="flex shrink-0 items-center gap-0.5">
              <Button size="icon-xs" variant="ghost" disabled={busy} onClick={() => void deleteRow(row)} data-testid={`ur-del-${row.key}`}>
                <Trash2 className="h-3 w-3" />
              </Button>
            </div>
          </div>
        ))}
      </div>
    </div>
  )
}
