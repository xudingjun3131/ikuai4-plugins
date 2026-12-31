import { apiURL } from "@/lib/api"
import { useCallback, useEffect, useMemo, useState } from "react"
import { AlertTriangle, Eye, Pencil, Plus, RefreshCw, Save, Trash2, X } from "lucide-react"

import { Button } from "@/components/ui/button"
import { RuleBundleDrawer } from "@/components/rule-bundle"
import { SubscriptionsPanel } from "@/components/subscriptions"

// [IA v1.7] 规则库: 规则 + 脚本统一卡片化。每张卡有人话描述、来源徽章、
// 被哪些需求组使用; 点卡片开详情抽屉, 可编辑描述/匹配条件/原始 JSON/脚本内容,
// 卡片上只读显示「被哪些需求组选中」(选规则的动作在需求组里做)。
// 订阅生成的规则只读(去订阅页改), 需求组自定义规则在组内或此处改。
// 自定义/公共的归类由需求组显式登记的归属决定, 不依赖 ID 前缀。

type Rule = {
  id: string
  enabled: boolean
  type: string
  description?: string
  match?: { host?: string; path?: string; methods?: string[] }
  header?: { phase?: string; set?: Record<string, string>; remove?: string[] }
  body_replace?: { phase?: string; from: string; to: string; regex?: boolean }
  map_local?: { file?: string; body?: string; status?: number; content_type?: string }
  highlight?: { color?: string; label?: string }
  ssl_bypass?: unknown
  [k: string]: unknown
}
type Script = {
  name: string
  content: string
  displayName?: string
  subId?: string
  snapshot?: boolean
  sourceRef?: string
}
type BundleScript = { name?: string; source?: string; ref?: string; url?: string }
type Sub = {
  id: string; name: string; url?: string; enabled: boolean
  rule_count?: number; rewrite_count?: number; script_count?: number
  host_count?: number; ip_count?: number; skipped_count?: number
  last_update?: number
}
type Group = { id: string; name: string; enabled: boolean; rule_ids: string[]; scripts: string[]; custom_rule_ids?: string[]; custom_scripts?: string[] }
type Card =
  | { kind: "rule"; key: string; rule: Rule }
  | { kind: "script"; key: string; script: Script }
  | { kind: "subscription"; key: string; sub: Sub; scriptNames: string[] }

const TYPE_LABEL: Record<string, string> = {
  body_replace: "响应/请求体替换", header: "头改写", map_local: "本地应答",
  host_block: "域名阻断", host_allow: "域名白名单", ssl_bypass: "证书直通",
  access_control: "访问控制", gateway: "上游网关", mirror_remote: "镜像流量",
  secondary_proxy: "二级代理", reverse_proxy: "反向代理", highlight: "高亮标记",
}

function short(v: unknown, n = 42): string {
  const s = v == null ? "" : String(v)
  return s.length > n ? s.slice(0, n) + "…" : s
}

// 人话描述: 没有手写 description 时按规则类型自动生成, 让卡片一眼看懂做什么。
function describeRule(r: Rule): string {
  if (r.description?.trim()) return r.description.trim()
  const where = [r.match?.host, r.match?.path].filter(Boolean).join(" · ") || "全部流量"
  switch (r.type) {
    case "body_replace":
      return `把 ${where} 的${r.body_replace?.phase === "request" ? "请求" : "响应"}体里 ${short(r.body_replace?.from)} 改成 ${short(r.body_replace?.to)}`
    case "header":
      return `对 ${where} 改${r.header?.phase === "request" ? "请求" : "响应"}头：设置 ${Object.keys(r.header?.set ?? {}).join(",") || "无"}，删除 ${r.header?.remove?.join(",") || "无"}`
    case "map_local":
      return `把 ${where} 直接返回本地内容（不请求源站）`
    case "host_block":
      return `阻断 ${where} 的访问`
    case "host_allow":
      return `只允许 ${where} 通过`
    case "ssl_bypass":
      return `${where} 不做 HTTPS 解密，原样直通`
    case "highlight":
      return `给 ${where} 的会话打高亮标记 ${r.highlight?.label || ""}`
    default:
      return `${TYPE_LABEL[r.type] ?? r.type}：作用于 ${where}`
  }
}

const BUILTIN_RULE_NAMES: Record<string, string> = {
  "builtin-no-cache": "禁用缓存",
  "builtin-accept-encoding": "请求明文响应",
  "builtin-cors": "跨域放行",
  "builtin-strip-csp": "移除 CSP 限制",
  "builtin-hl-api": "API 会话高亮",
  "builtin-hl-telemetry-clarity": "Clarity 遥测高亮",
  "builtin-hl-telemetry-ga": "Google Analytics 遥测高亮",
  "builtin-hl-telemetry-gtm": "Google Tag Manager 遥测高亮",
  "builtin-hl-telemetry-dc": "DoubleClick 遥测高亮",
  "builtin-hl-static": "静态资源高亮",
}

function ruleDisplayName(r: Rule): string {
  return r.description?.trim() || BUILTIN_RULE_NAMES[r.id] || r.id
}

function scriptComments(src: string): string[] {
  return src.split(/\r?\n/).slice(0, 6).map((l) => l.trim())
    .filter((l) => l.startsWith("//")).map((l) => l.replace(/^\/\/\s?/, "").trim())
    .filter(Boolean)
}

function scriptDisplayName(s: Script): string {
  if (s.displayName?.trim()) return s.displayName.trim()
  const first = scriptComments(s.content)[0]?.replace(/^描述\s*[:：]\s*/, "").trim()
  return first || s.name
}

function scriptDescription(src: string): string {
  const comments = scriptComments(src)
  return comments.length ? comments.slice(1).join(" / ") : "JS 钩子脚本（对所有命中会话执行，在脚本内自行判断域名）"
}

// 来源按需求组显式登记的归属判定, 不按 ID/文件名前缀 —— 自定义规则改名仍归类正确。
function originOf(id: string, owned: Set<string>): { label: string; cls: string; readonly: boolean } {
  if (id.startsWith("sub-")) {
    return { label: "订阅生成", cls: "bg-amber-500/20 text-amber-700 dark:text-amber-300", readonly: true }
  }
  if (owned.has(id)) {
    return { label: "需求组自定义", cls: "bg-sky-500/20 text-sky-700 dark:text-sky-300", readonly: false }
  }
  return { label: "公共规则", cls: "bg-primary/15 text-primary", readonly: false }
}

const NEW_RULE: Rule = {
  id: "", enabled: false, type: "body_replace", description: "", match: {},
  body_replace: { phase: "response", from: "", to: "", regex: true },
}

export function RuleLibraryPanel() {
  const [rules, setRules] = useState<Rule[]>([])
  const [scripts, setScripts] = useState<Script[]>([])
  const [subs, setSubs] = useState<Sub[]>([])
  const [groups, setGroups] = useState<Group[]>([])
  const [search, setSearch] = useState("")
  const [filter, setFilter] = useState<"all" | "rule" | "sub" | "script">(() =>
    typeof window !== "undefined" && window.location.hash.includes("tool=subs") ? "sub" : "all",
  )
  const [detail, setDetail] = useState<Card | null>(null)
  const [raw, setRaw] = useState("")
  const [descr, setDescr] = useState("")
  const [error, setError] = useState<string | null>(null)
  const [msg, setMsg] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [bundleOpen, setBundleOpen] = useState(false)
  const [addSubOpen, setAddSubOpen] = useState(false)
  const [addSubError, setAddSubError] = useState<string | null>(null)
  const [newSubName, setNewSubName] = useState("")
  const [newSubURL, setNewSubURL] = useState("")
  const [newSubFormat, setNewSubFormat] = useState("auto")
  const [newSubInterval, setNewSubInterval] = useState("0")
  const [subManagerRevision, setSubManagerRevision] = useState(0)

  const load = useCallback(async () => {
    try {
      const [rr, ss, gg, sb] = await Promise.all([
        fetch(apiURL("/api/rules")), fetch(apiURL("/api/scripts")),
        fetch(apiURL("/api/groups")), fetch(apiURL("/api/subscriptions")),
      ])
      if (!rr.ok || !ss.ok) {
        setError(`加载失败 (${rr.status}/${ss.status})`)
        return
      }
      const rj = (await rr.json()) as { rules?: Rule[] }
      const sj = (await ss.json()) as { scripts?: string[] }
      const gj = gg.ok ? ((await gg.json()) as { groups?: Group[] }) : { groups: [] }
      const bj = sb.ok ? ((await sb.json()) as { subs?: Sub[] }) : { subs: [] }
      const loadedGroups = gj.groups ?? []
      const loadedSubs = bj.subs ?? []
      const scriptNames = sj.scripts ?? []
      const owned = new Set<string>()
      for (const g of loadedGroups) {
        for (const n of g.custom_scripts ?? []) owned.add(n)
        for (const n of g.scripts ?? []) if (n.startsWith("grp-")) owned.add(n)
      }

      // 运行时只保留被需求组激活的订阅脚本；目录必须另读订阅快照，
      // 否则未激活订阅的脚本会从「全部/脚本」里消失。
      const bundles = await Promise.all(loadedSubs.map(async (sub) => {
        if ((sub.script_count ?? 0) === 0) return { sub, scripts: [] as BundleScript[] }
        try {
          const res = await fetch(apiURL(`/api/subscriptions/${encodeURIComponent(sub.id)}/bundle`))
          if (!res.ok) return { sub, scripts: [] as BundleScript[] }
          const body = (await res.json()) as { json?: string }
          const parsed = JSON.parse(body.json || "{}") as { scripts?: BundleScript[] }
          return { sub, scripts: parsed.scripts ?? [] }
        } catch {
          return { sub, scripts: [] as BundleScript[] }
        }
      }))
      const catalog: Script[] = []
      for (const { sub, scripts: bundleScripts } of bundles) {
        bundleScripts.forEach((sp, index) => {
          const name = `sub-${sub.id}-${index + 1}.js`
          catalog.push({
            name,
            content: sp.source ?? "",
            displayName: `${sub.name || sub.id} · ${sp.name || `脚本 ${index + 1}`}`,
            subId: sub.id,
            snapshot: !scriptNames.includes(name),
            sourceRef: sp.ref || sp.url,
          })
        })
      }
      // 兼容运行时存在、但快照暂缺名称的订阅脚本，以及普通公共脚本。
      for (const name of scriptNames) {
        if (owned.has(name) || catalog.some((s) => s.name === name)) continue
        const owner = loadedSubs.find((s) => name.includes(s.id))
        catalog.push({
          name, content: "", subId: owner?.id, snapshot: false,
          displayName: owner ? `${owner.name || owner.id} · 订阅脚本` : undefined,
        })
      }
      const activeContents = await Promise.all(catalog.filter((s) => !s.snapshot).map(async (s) => {
        try {
          const res = await fetch(apiURL(`/api/scripts/${encodeURIComponent(s.name)}`))
          if (!res.ok) return [s.name, s.content] as const
          const j = (await res.json()) as { content?: string }
          return [s.name, j.content ?? ""] as const
        } catch {
          return [s.name, s.content] as const
        }
      }))
      const contentByName = new Map(activeContents)
      setRules(rj.rules ?? [])
      setScripts(catalog.map((s) => ({ ...s, content: s.snapshot ? s.content : (contentByName.get(s.name) ?? s.content) })))
      setSubs(loadedSubs)
      setGroups(loadedGroups)
      setError(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : "加载规则库失败")
    }
  }, [])

  useEffect(() => { void load() }, [load])

  function openAddSubscription() {
    setNewSubName("")
    setNewSubURL("")
    setNewSubFormat("auto")
    setNewSubInterval("0")
    setError(null)
    setMsg(null)
    setAddSubError(null)
    setAddSubOpen(true)
  }

  function closeAddSubscription() {
    setAddSubOpen(false)
    setAddSubError(null)
  }

  async function addSubscription() {
    if (!newSubURL.trim()) {
      setAddSubError("请填写订阅地址")
      return
    }
    setBusy(true)
    setAddSubError(null)
    try {
      const res = await fetch(apiURL("/api/subscriptions"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          name: newSubName.trim(), url: newSubURL.trim(), format: newSubFormat,
          interval_min: Number(newSubInterval) || 0,
        }),
      })
      if (!res.ok) {
        setAddSubError(await res.text())
        return
      }
      await load()
      setSubManagerRevision((v) => v + 1)
      closeAddSubscription()
      setMsg("订阅已添加并解析")
    } catch (e) {
      setAddSubError(e instanceof Error ? e.message : "添加订阅失败")
    } finally {
      setBusy(false)
    }
  }

  async function openDetail(c: Card) {
    setDetail(c)
    setError(null)
    setMsg(null)
    if (c.kind === "subscription") {
      setRaw("")
      setDescr("")
      return
    }
    if (c.kind === "rule") {
      setRaw(JSON.stringify(c.rule, null, 2))
      setDescr(c.rule.description ?? "")
    } else {
      setRaw(c.script.content)
      if (!c.script.snapshot) {
        try {
          const res = await fetch(apiURL(`/api/scripts/${encodeURIComponent(c.script.name)}`))
          if (res.ok) {
            const j = (await res.json()) as { content?: string }
            setDetail({ ...c, script: { ...c.script, content: j.content ?? "" } })
            setRaw(j.content ?? "")
          }
        } catch { /* 详情仍可编辑, 只是暂无原文 */ }
      }
      setDescr("")
    }
  }

  async function saveRule() {
    if (!detail || detail.kind !== "rule") return
    let obj: Rule
    try {
      obj = JSON.parse(raw) as Rule
    } catch (e) {
      setError(`JSON 解析失败: ${e instanceof Error ? e.message : "格式错误"}`)
      return
    }
    obj.description = descr.trim()
    const isNew = !obj.id
    if (!isNew) obj.id = detail.rule.id
    if (!obj.type) {
      setError("规则必须带 type 字段")
      return
    }
    setBusy(true)
    try {
      const res = await fetch(apiURL(isNew ? "/api/rules" : `/api/rules/${encodeURIComponent(obj.id)}`), {
        method: isNew ? "POST" : "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(obj),
      })
      if (!res.ok) {
        setError(await res.text())
        return
      }
      setMsg(isNew ? "规则已创建" : "规则已保存")
      setDetail(null)
      await load()
    } catch (e) {
      setError(e instanceof Error ? e.message : "保存失败")
    } finally {
      setBusy(false)
    }
  }

  async function saveScript() {
    if (!detail || detail.kind !== "script") return
    if (detail.script.snapshot) {
      setError("这是未被需求组引用的源脚本，请在下方「订阅」中修改并重新解析")
      return
    }
    const name = detail.script.name.trim()
    if (!name) {
      setError("请填脚本文件名（.js）")
      return
    }
    setBusy(true)
    try {
      const res = await fetch(apiURL("/api/scripts/import"), {
        method: "POST", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name, content: raw }),
      })
      if (!res.ok) {
        setError(await res.text())
        return
      }
      setMsg("脚本已保存并热重载")
      setDetail(null)
      await load()
    } catch (e) {
      setError(e instanceof Error ? e.message : "保存失败")
    } finally {
      setBusy(false)
    }
  }

  async function del() {
    if (!detail || detail.kind === "subscription" || (detail.kind === "script" && detail.script.snapshot)) return
    setBusy(true)
    try {
      const target = detail.kind === "rule" ? `/api/rules/${encodeURIComponent(detail.rule.id)}` : `/api/scripts/${encodeURIComponent(detail.script.name)}`
      const res = await fetch(apiURL(target), { method: "DELETE" })
      if (!res.ok && res.status !== 204) {
        setError(await res.text())
        return
      }
      setDetail(null)
      await load()
    } catch (e) {
      setError(e instanceof Error ? e.message : "删除失败")
    } finally {
      setBusy(false)
    }
  }

  // 归属集合(显式登记 + 旧版 grp- 前缀兜底), 供来源徽章与「需求组自定义」筛选使用。
  const ownedRuleIds = useMemo(() => {
    const s = new Set<string>()
    for (const g of groups) {
      for (const id of g.custom_rule_ids ?? []) s.add(id)
      for (const id of g.rule_ids ?? []) if (id.startsWith("grp-")) s.add(id)
    }
    return s
  }, [groups])
  const ownedScriptNames = useMemo(() => {
    const s = new Set<string>()
    for (const g of groups) {
      for (const n of g.custom_scripts ?? []) s.add(n)
      for (const n of g.scripts ?? []) if (n.startsWith("grp-")) s.add(n)
    }
    return s
  }, [groups])

  const referencedSubIds = useMemo(() => {
    const refs = new Set<string>()
    for (const g of groups) {
      if (!g.enabled) continue
      for (const id of [...(g.rule_ids ?? []), ...(g.scripts ?? [])]) {
        for (const sub of subs) if (id.includes(sub.id)) refs.add(sub.id)
      }
    }
    return refs
  }, [groups, subs])

  // 归属需求组私有库的规则/脚本不在「规则库」出现，只在对应需求组内编辑（admin 2026-12-14）
  const cards: Card[] = useMemo(() => [
    ...rules.filter((r) => !ownedRuleIds.has(r.id)).map((r) => ({ kind: "rule" as const, key: `r:${r.id}`, rule: r })),
    ...scripts.filter((s) => !ownedScriptNames.has(s.name)).map((s) => ({ kind: "script" as const, key: `s:${s.name}`, script: s })),
  ], [rules, scripts, ownedRuleIds, ownedScriptNames])

  // [v1.7.1.3] 「订阅生成」按订阅为单位聚合：5 条订阅 = 5 张卡，
  // 每张卡列出该订阅产出的规则/改写/脚本/域名计数与生成的脚本文件，
  // 解决 admin 反馈「订阅 5 条、订阅生成只看到 3 个，数据对不上」。
  // 3 个 sub-*.js 仍是规则库「全部」里的实体卡, 可点订阅卡详情里的「编辑」打开。
  const subscriptionCards: Card[] = useMemo(() => subs.map((s) => ({
    kind: "subscription" as const,
    key: `sub:${s.id}`,
    sub: s,
    scriptNames: scripts.filter((x) => x.subId === s.id).map((x) => x.name),
  })), [subs, scripts])

  const visible = useMemo(() => {
    const q = search.trim().toLowerCase()
    const base = filter === "all"
      ? [...cards, ...subscriptionCards]
      : filter === "sub"
        ? subscriptionCards
        : cards.filter((c) => c.kind === filter)
    return base.filter((c) => {
      if (!q) return true
      const text = c.kind === "rule"
        ? `${c.rule.id} ${c.rule.type} ${ruleDisplayName(c.rule)} ${describeRule(c.rule)}`
        : c.kind === "script"
          ? `${c.script.name} ${scriptDisplayName(c.script)} ${scriptDescription(c.script.content)} ${subs.filter((s) => c.script.subId === s.id).map((s) => s.name).join(" ")}`
          : `${c.sub.name} ${c.sub.id} ${c.sub.url ?? ""}`
      return text.toLowerCase().includes(q)
    })
  }, [cards, subscriptionCards, filter, search, subs])

  const usedBy = (id: string) => groups.filter((g) => (g.rule_ids ?? []).includes(id)).map((g) => g.name)

  return (
    <div className="flex h-full min-h-0 flex-col" data-testid="rule-library">
      <div className="flex flex-wrap items-center gap-2 border-b border-border/70 px-4 py-2" data-testid="rl-toolbar">
        <span className="text-xs font-semibold text-foreground">规则库</span>
        <input className="nl-set-input h-8 w-52" placeholder="搜索 ID / 类型 / 描述" value={search} onChange={(e) => setSearch(e.target.value)} data-testid="rl-search" />
        {([ "all", "rule", "sub", "script"] as const).map((k) => (
          <button key={k} type="button"
            className={`rounded-full border px-2.5 py-1 text-[11px] ${filter === k ? "bg-primary text-primary-foreground" : "border-border text-muted-foreground"}`}
            onClick={() => setFilter(k)} data-testid={`rl-filter-${k}`}>
            {k === "all" ? "全部" : k === "rule" ? "规则" : k === "sub" ? "订阅" : "脚本"}
          </button>
        ))}
        <Button size="sm" onClick={() => { const c: Card = { kind: "rule", key: "new", rule: { ...NEW_RULE } }; void openDetail(c) }} data-testid="rl-new-rule">
          <Plus className="mr-1 h-3 w-3" /> 新增规则
        </Button>
        <Button size="sm" variant="outline" onClick={() => { const c: Card = { kind: "script", key: "new", script: { name: "", content: "" } }; void openDetail(c); setRaw("// 描述：这个脚本做什么\n") }} data-testid="rl-new-script">
          <Plus className="mr-1 h-3 w-3" /> 新增脚本
        </Button>
        <Button size="sm" variant="outline" onClick={openAddSubscription} data-testid="rl-new-subscription">
          <Plus className="mr-1 h-3 w-3" /> 新增订阅
        </Button>
        <Button size="xs" variant="ghost" onClick={() => void load()} data-testid="rl-refresh"><RefreshCw className="h-3 w-3" /> 刷新</Button>
        <Button size="xs" variant="outline" onClick={() => setBundleOpen(true)} data-testid="rl-bundle"><span className="font-mono text-[10px]">[ ]</span> 规则集合</Button>
        <span className="ml-auto text-[11px] text-muted-foreground">
          {filter === "all"
            ? `${visible.length} 张卡片 · 规则 ${cards.filter((c) => c.kind === "rule").length} · 订阅 ${subs.length} · 脚本 ${cards.filter((c) => c.kind === "script").length}`
            : filter === "sub"
              ? `${subs.length} 条订阅 · 下方可新增、编辑、重新解析`
              : `${visible.length} 张${filter === "rule" ? "规则" : "脚本"}卡片`}
        </span>
      </div>

      {error ? <p className="px-4 py-1 text-xs text-destructive" data-testid="rl-error">{error}</p> : null}
      {msg && !error ? <p className="px-4 text-xs text-emerald-500" data-testid="rl-msg">{msg}</p> : null}

      {filter === "sub" ? (
        <div className="min-h-0 flex-1 overflow-hidden" data-testid="rl-subscription-manager">
          <SubscriptionsPanel key={subManagerRevision} onChanged={load} showAddForm={false} referencedIds={referencedSubIds} />
        </div>
      ) : (
      <div className="min-h-0 flex-1 overflow-auto px-4 pb-4 pt-2" data-testid="rl-cards">
        {visible.length === 0 ? (
          <p className="rounded-lg border border-border bg-card/60 p-3 text-xs text-muted-foreground">没有匹配的卡片。可点「新增规则 / 新增脚本 / 新增订阅」；订阅脚本按被引用/未引用展示，需求组私有条目在对应需求组内编辑。</p>
        ) : (
          <div className="grid grid-cols-1 gap-2 md:grid-cols-2 xl:grid-cols-3 2xl:grid-cols-4">
            {visible.map((c) => {
              if (c.kind === "rule") {
                const r = c.rule
                const o = originOf(r.id, ownedRuleIds)
                const used = usedBy(r.id)
                const title = ruleDisplayName(r)
                const description = describeRule(r)
                const ownerSub = subs.find((s) => r.id.includes(s.id))
                return (
                  <div key={c.key} className={`rounded-lg border bg-card/60 p-2.5 ${r.enabled ? "border-primary/40" : "border-border opacity-70"}`} data-testid={`rl-card-${r.id}`}>
                    <div className="flex items-center gap-1.5">
                      <span className="rounded bg-primary/15 px-1.5 py-0.5 text-[10px] text-primary">{TYPE_LABEL[r.type] ?? r.type}</span>
                      <span className={`rounded px-1.5 py-0.5 text-[10px] ${o.cls}`}>{o.label}</span>
                      <span className={`rounded px-1.5 py-0.5 text-[10px] ${r.enabled ? "bg-emerald-500/15 text-emerald-600 dark:text-emerald-400" : "bg-muted text-muted-foreground"}`}>{r.enabled ? "被引用" : "未引用"}</span>
                      <button type="button" className="ml-auto rounded border border-border px-1.5 py-0.5 text-[10px] text-muted-foreground hover:text-foreground"
                        onClick={() => void openDetail(c)} data-testid={`rl-open-${r.id}`}>
                        <Eye className="inline h-2.5 w-2.5" /> 详情/编辑
                      </button>
                    </div>
                    <p className="mt-1.5 break-all text-[11px] font-semibold text-foreground" data-testid={`rl-name-${r.id}`}>{title}</p>
                    <p className="mt-0.5 break-all font-mono text-[10px] text-muted-foreground">{r.id}</p>
                    {ownerSub ? <p className="mt-1 text-[10px] text-amber-600 dark:text-amber-300">所属订阅：{ownerSub.name}</p> : null}
                    {description && description !== title ? <p className="mt-1 text-[11px] leading-snug text-foreground">{description}</p> : null}
                    <div className="mt-1.5 flex flex-wrap items-center gap-1" data-testid={`rl-usedby-${r.id}`}>
                      {used.length ? (
                        <span className="rounded bg-emerald-500/15 px-1 py-0.5 text-[10px] text-emerald-600 dark:text-emerald-400">被 {used.length} 个需求组选中：{used.join("、")}</span>
                      ) : (
                        <span className="text-[10px] text-muted-foreground">未被任何需求组选中</span>
                      )}
                    </div>
                  </div>
                )
              }
              if (c.kind === "subscription") {
                const sb = c.sub
                const cnt = (v?: number) => v ?? 0
                const noEntity = cnt(sb.script_count) === 0 && cnt(sb.rule_count) === 0
                const referenced = referencedSubIds.has(sb.id)
                return (
                  <div key={c.key} className={`rounded-lg border bg-card/60 p-2.5 ${referenced ? "border-primary/40" : "border-border"}`} data-testid={`rl-card-${sb.id}`}>
                    <div className="flex items-center gap-1.5">
                      <span className="rounded bg-amber-500/20 px-1.5 py-0.5 text-[10px] text-amber-700 dark:text-amber-300">订阅生成</span>
                      <span className={`rounded px-1.5 py-0.5 text-[10px] ${referenced ? "bg-emerald-500/15 text-emerald-600 dark:text-emerald-400" : "bg-muted text-muted-foreground"}`}>{referenced ? "被引用" : "未引用"}</span>
                      <button type="button" className="ml-auto rounded border border-border px-1.5 py-0.5 text-[10px] text-muted-foreground hover:text-foreground"
                        onClick={() => void openDetail(c)} data-testid={`rl-open-${sb.id}`}>
                        <Eye className="inline h-2.5 w-2.5" /> 产出明细
                      </button>
                    </div>
                    <p className="mt-1.5 break-all text-[11px] font-semibold text-foreground" data-testid={`rl-name-${sb.id}`}>{sb.name || sb.id}</p>
                    <p className="mt-0.5 break-all font-mono text-[10px] text-muted-foreground">{sb.id}</p>
                    <div className="mt-1.5 flex flex-wrap items-center gap-1" data-testid={`rl-sub-counts-${sb.id}`}>
                      <span className="rounded bg-primary/10 px-1 py-0.5 text-[10px] text-primary">脚本 {cnt(sb.script_count)}</span>
                      <span className="rounded bg-primary/10 px-1 py-0.5 text-[10px] text-primary">改写 {cnt(sb.rewrite_count)}</span>
                      <span className="rounded bg-primary/10 px-1 py-0.5 text-[10px] text-primary">规则 {cnt(sb.rule_count)}</span>
                      <span className="rounded bg-primary/10 px-1 py-0.5 text-[10px] text-primary">解密主机 {cnt(sb.host_count)}</span>
                      {noEntity ? (
                        <span className="rounded bg-sky-500/15 px-1 py-0.5 text-[10px] text-sky-700 dark:text-sky-300">仅域名/解密范围，无引擎实体卡</span>
                      ) : null}
                    </div>
                    {c.scriptNames.length ? (
                      <p className="mt-1 break-all text-[10px] text-muted-foreground">生成脚本：{c.scriptNames.join("、")}</p>
                    ) : null}
                  </div>
                )
              }
              const s = c.script
              const title = scriptDisplayName(s)
              const description = scriptDescription(s.content)
              const ownerSub = subs.find((sb) => s.subId === sb.id || s.name.includes(sb.id))
              return (
                <div key={c.key} className="rounded-lg border border-border bg-card/60 p-2.5" data-testid={`rl-card-${s.name}`}>
                  <div className="flex items-center gap-1.5">
                    <span className="rounded bg-sky-500/15 px-1.5 py-0.5 text-[10px] text-sky-600 dark:text-sky-400">脚本</span>
                    {s.subId ? <span className="rounded bg-amber-500/20 px-1.5 py-0.5 text-[10px] text-amber-700 dark:text-amber-300">订阅生成</span> : null}
                    {s.snapshot ? <span className="rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">未引用</span> : <span className="rounded bg-emerald-500/15 px-1.5 py-0.5 text-[10px] text-emerald-600 dark:text-emerald-400">被引用</span>}
                    {ownedScriptNames.has(s.name) ? <span className="rounded bg-sky-500/20 px-1.5 py-0.5 text-[10px] text-sky-700 dark:text-sky-300">需求组自定义</span> : null}
                    <button type="button" className="ml-auto rounded border border-border px-1.5 py-0.5 text-[10px] text-muted-foreground hover:text-foreground" onClick={() => void openDetail(c)} data-testid={`rl-open-${s.name}`}>
                      <Eye className="inline h-2.5 w-2.5" /> {s.snapshot ? "查看源脚本" : "详情/编辑"}
                    </button>
                  </div>
                  <p className="mt-1.5 break-all text-[11px] font-semibold text-foreground" data-testid={`rl-name-${s.name}`}>{title}</p>
                  <p className="mt-0.5 break-all font-mono text-[10px] text-muted-foreground">{s.name}</p>
                  {ownerSub ? <p className="mt-1 text-[10px] text-amber-600 dark:text-amber-300">所属订阅：{ownerSub.name}</p> : null}
                  {s.sourceRef ? <p className="mt-0.5 break-all text-[10px] text-muted-foreground">源脚本：{s.sourceRef}</p> : null}
                  {description ? <p className="mt-1 text-[11px] leading-snug text-foreground">{description}</p> : null}
                </div>
              )
            })}
          </div>
        )}
      </div>
      )}

      {addSubOpen ? (
        <div className="fixed inset-0 z-50 flex justify-end bg-black/40" onClick={closeAddSubscription} data-testid="rl-add-subscription-drawer">
          <div className="flex h-full w-full max-w-[520px] flex-col overflow-auto border-l border-border bg-card p-4 shadow-xl" role="dialog" aria-modal="true" aria-label="新增订阅" onClick={(e) => e.stopPropagation()}>
            <div className="mb-4 flex items-center gap-2">
              <span className="text-sm font-semibold text-foreground">新增订阅</span>
              <Button size="icon-xs" variant="ghost" className="ml-auto" onClick={closeAddSubscription} data-testid="rl-add-sub-close"><X className="h-3.5 w-3.5" /></Button>
            </div>
            <label className="mb-1 block text-[11px] text-muted-foreground">备注名</label>
            <input className="nl-set-input mb-3 h-9 w-full" autoFocus placeholder="例如：百度云加速" value={newSubName} onChange={(e) => setNewSubName(e.target.value)} data-testid="rl-sub-name" />
            <label className="mb-1 block text-[11px] text-muted-foreground">订阅地址</label>
            <input className="nl-set-input mb-3 h-9 w-full" placeholder="https://…（QuanX / Loon / Surge / 列表自动识别）" value={newSubURL} onChange={(e) => setNewSubURL(e.target.value)} data-testid="rl-sub-url" />
            <label className="mb-1 block text-[11px] text-muted-foreground">解析格式</label>
            <select className="nl-set-input mb-3 h-9 w-full" value={newSubFormat} onChange={(e) => setNewSubFormat(e.target.value)} data-testid="rl-sub-format">
              {(["auto", "quanx", "surge", "loon", "list"] as const).map((f) => <option key={f} value={f}>{f}</option>)}
            </select>
            <label className="mb-1 block text-[11px] text-muted-foreground">自动更新间隔（分钟，0=仅手动，最小 5）</label>
            <input className="nl-set-input mb-4 h-9 w-full" type="number" min="0" value={newSubInterval} onChange={(e) => setNewSubInterval(e.target.value)} data-testid="rl-sub-interval" />
            {addSubError ? <p className="mb-3 text-xs text-destructive" data-testid="rl-add-sub-error">{addSubError}</p> : null}
            <div className="flex items-center gap-2">
              <Button size="sm" disabled={busy} onClick={() => void addSubscription()} data-testid="rl-sub-save"><Plus className="mr-1 h-3 w-3" /> {busy ? "添加并解析中…" : "添加订阅"}</Button>
              <Button size="xs" variant="ghost" onClick={closeAddSubscription}>取消</Button>
            </div>
            <p className="mt-4 rounded border border-border bg-background/40 p-3 text-[11px] leading-relaxed text-muted-foreground">
              添加后立即解析。订阅和脚本是否进入流量路径，只由启用的需求组是否引用决定。
            </p>
          </div>
        </div>
      ) : null}

      {detail ? (
        <div className="fixed inset-0 z-40 flex justify-end bg-black/40" onClick={() => setDetail(null)} data-testid="rl-drawer">
          <div className="flex h-full w-full max-w-[520px] flex-col overflow-auto border-l border-border bg-card p-4 shadow-xl" onClick={(e) => e.stopPropagation()}>
            <div className="mb-3 flex items-center gap-2">
              <span className="text-sm font-semibold text-foreground">
                {detail.kind === "subscription" ? `订阅产出明细 · ${detail.sub.name}` : detail.kind === "rule" ? (detail.rule.id ? "编辑规则" : "新增规则") : detail.script.snapshot ? `订阅脚本快照 · ${detail.script.displayName || detail.script.name}` : (detail.script.name ? "编辑脚本" : "新增脚本")}
              </span>
              <Button size="icon-xs" variant="ghost" className="ml-auto" onClick={() => setDetail(null)} data-testid="rl-drawer-close"><X className="h-3.5 w-3.5" /></Button>
            </div>

            {detail.kind === "rule" ? (
              <>
                {detail.rule.id.startsWith("sub-") ? (
                  <p className="mb-2 flex items-start gap-1.5 rounded border border-amber-500/60 bg-amber-500/10 px-2 py-1.5 text-[11px] text-amber-700 dark:text-amber-300" data-testid="rl-readonly-note">
                    <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" /> 这条规则由订阅生成，请去「订阅」页修改订阅源或重新解析；此处只读。
                  </p>
                ) : null}
                {ownedRuleIds.has(detail.rule.id) ? (
                  <p className="mb-2 rounded border border-sky-500/50 bg-sky-500/10 px-2 py-1.5 text-[11px] text-sky-700 dark:text-sky-300">这条规则由需求组自定义，可在此处或对应需求组内修改、删除。</p>
                ) : null}
                <p className="mb-2 break-all font-mono text-[11px] text-muted-foreground">{detail.rule.id || "（保存后自动生成 ID）"}</p>
                <label className="mb-1 block text-[11px] text-muted-foreground">规则名称 / 描述（作为卡片标题，留空则使用内置名称或规则 ID）</label>
                <input className="nl-set-input mb-3 h-8 w-full" placeholder="例如：把学信网学籍里的学校名改成上海大学" value={descr} onChange={(e) => setDescr(e.target.value)} data-testid="rl-description" />
                <label className="mb-1 block text-[11px] text-muted-foreground">完整规则 JSON（可改 type、match、body_replace、header 等任意字段）</label>
                <textarea className="h-72 w-full resize-y rounded border border-border bg-background/50 p-2 font-mono text-[11px] text-foreground" value={raw} onChange={(e) => setRaw(e.target.value)} data-testid="rl-raw" />
                <div className="mt-3 flex items-center gap-2">
                  <Button size="sm" disabled={busy || detail.rule.id.startsWith("sub-")} onClick={() => void saveRule()} data-testid="rl-save"><Save className="mr-1 h-3 w-3" /> 保存</Button>
                  {detail.rule.id && !detail.rule.id.startsWith("sub-") ? (
                    <Button size="xs" variant="ghost" onClick={() => void del()} data-testid="rl-del"><Trash2 className="h-3 w-3" /> 删除</Button>
                  ) : null}
                </div>
              </>
            ) : detail.kind === "subscription" ? (
              <>
                <p className="mb-2 break-all font-mono text-[11px] text-muted-foreground">{detail.sub.id}</p>
                {detail.sub.url ? <p className="mb-2 break-all text-[11px] text-muted-foreground">订阅地址：{detail.sub.url}</p> : null}
                <div className="mb-3 grid grid-cols-2 gap-1.5 text-[11px] text-foreground">
                  <span>生成脚本：{detail.sub.script_count ?? 0}</span>
                  <span>解析改写：{detail.sub.rewrite_count ?? 0}</span>
                  <span>引擎规则：{detail.sub.rule_count ?? 0}</span>
                  <span>解密主机：{detail.sub.host_count ?? 0}</span>
                  <span>IP/CIDR：{detail.sub.ip_count ?? 0}</span>
                  <span>跳过行：{detail.sub.skipped_count ?? 0}</span>
                </div>
                {(detail.sub.script_count ?? 0) === 0 && (detail.sub.rule_count ?? 0) === 0 ? (
                  <p className="mb-3 rounded border border-sky-500/50 bg-sky-500/10 px-2 py-1.5 text-[11px] text-sky-700 dark:text-sky-300" data-testid="rl-sub-no-entity">
                    这条订阅只产出域名 / 解密主机，已并入「解密范围」，不会在规则库生成规则或脚本实体卡——所以「订阅生成」里看到的是订阅本身，而不是脚本文件。
                  </p>
                ) : null}
                {detail.scriptNames.length ? (
                  <div className="mb-3 rounded border border-border bg-background/40 p-2">
                    <p className="mb-1.5 text-[11px] font-semibold text-foreground">生成的脚本文件（可在规则库直接编辑）</p>
                    {detail.scriptNames.map((n) => (
                      <div key={n} className="flex items-center gap-1.5 py-0.5">
                        <span className="break-all font-mono text-[10px] text-foreground">{n}</span>
                        <Button size="xs" variant="outline" className="ml-auto"
                          onClick={() => void openDetail({ kind: "script", key: `s:${n}`, script: scripts.find((x) => x.name === n) ?? { name: n, content: "" } })}
                          data-testid={`rl-sub-edit-${n}`}>
                          <Pencil className="h-2.5 w-2.5" /> 编辑
                        </Button>
                      </div>
                    ))}
                  </div>
                ) : null}
                <p className="rounded border border-amber-500/50 bg-amber-500/10 px-2 py-1.5 text-[11px] text-amber-700 dark:text-amber-300">
                  订阅源、解析与重新解析都在「订阅」页操作；这里只展示这条订阅产出了什么。
                </p>
              </>
            ) : (
              <>
                <label className="mb-1 block text-[11px] text-muted-foreground">脚本文件名（.js）</label>
                <input className="nl-set-input mb-3 h-8 w-full" placeholder="例如 grp-xxx-myrule.js" value={detail.script.name} readOnly={detail.script.snapshot}
                  onChange={(e) => setDetail({ ...detail, script: { ...detail.script, name: e.target.value } })} data-testid="rl-script-name" />
                <label className="mb-1 block text-[11px] text-muted-foreground">首行写 // 描述：脚本名称… 会作为卡片名称，后续注释作为描述</label>
                {detail.script.snapshot ? (
                  <p className="mb-2 rounded border border-amber-500/50 bg-amber-500/10 px-2 py-1.5 text-[11px] text-amber-700 dark:text-amber-300" data-testid="rl-snapshot-note">
                    这是订阅中的源脚本，当前未被需求组引用。这里只读；请到「订阅」中修改、重新解析或调整需求组引用。
                  </p>
                ) : detail.script.name.startsWith("sub-") ? (
                  <p className="mb-2 rounded border border-sky-500/50 bg-sky-500/10 px-2 py-1.5 text-[11px] text-sky-700 dark:text-sky-300" data-testid="rl-subscript-note">
                    订阅生成的脚本可直接编辑并热重载；之后「重新解析」订阅会保留你的本地修改（如要恢复源站版本，删掉本条订阅再重新添加）。
                  </p>
                ) : null}
                <textarea className="h-72 w-full resize-y rounded border border-border bg-background/50 p-2 font-mono text-[11px] text-foreground" value={raw} readOnly={detail.script.snapshot} onChange={(e) => setRaw(e.target.value)} data-testid="rl-script-content" />
                <div className="mt-3 flex items-center gap-2">
                  <Button size="sm" disabled={busy || detail.script.snapshot} onClick={() => void saveScript()} data-testid="rl-save"><Save className="mr-1 h-3 w-3" /> 保存并热重载</Button>
                  {detail.script.name && !detail.script.snapshot ? (
                    <Button size="xs" variant="ghost" onClick={() => void del()} data-testid="rl-del"><Trash2 className="h-3 w-3" /> 删除</Button>
                  ) : null}
                </div>
              </>
            )}
            {error ? <p className="mt-2 text-xs text-destructive">{error}</p> : null}
            <p className="mt-3 flex items-center gap-1 text-[10px] text-muted-foreground"><Pencil className="h-3 w-3" /> {detail.kind === "subscription" ? "订阅按条聚合；产出明细只读，改订阅源去「订阅」页" : detail.kind === "rule" ? "公共规则在规则库改；被需求组选中的公共规则不能在组内改" : "脚本属于规则库，需求组只做选择；自定义脚本可在组内新增/编辑"}</p>
          </div>
        </div>
      ) : null}
      {bundleOpen ? <RuleBundleDrawer onClose={() => setBundleOpen(false)} /> : null}
    </div>
  )
}
