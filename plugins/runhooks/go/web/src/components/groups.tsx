import { apiURL } from "@/lib/api"
import { useCallback, useEffect, useMemo, useState } from "react"
import { AlertTriangle, Check, Pencil, Plus, Trash2, X } from "lucide-react"

import { Button } from "@/components/ui/button"

// [IA v1.6] 「需求组」: 一个组 = 规则 + 脚本 + 设备 + 域名范围, 全是一个条件。
// 勾选多个组即共同决定抓包分析范围; 组内解析/运行报错在卡片上红字直显。

type Issue = { source: string; ref: string; message: string }
type Device = { ip: string; mac: string; name: string }
type Group = {
  id: string
  name: string
  enabled: boolean
  rule_ids: string[]
  scripts: string[]
  devices: Device[]
  domain_mode: string
  domains: string[]
  errors?: Issue[]
}
type Rule = {
  id: string
  enabled: boolean
  type: string
  match?: { host?: string; path?: string }
  body_replace?: { from: string; to: string }
}
type Effective = {
  enabled: boolean
  devices: Device[]
  rule_ids: string[]
  subscription_ids: string[]
  domain_mode: string
  domains: string[]
}

type Draft = {
  name: string
  rule_ids: string[]
  scripts: string[]
  devices: Device[]
  domain_mode: "all" | "only"
  domains: string
}

const EMPTY_DRAFT: Draft = { name: "", rule_ids: [], scripts: [], devices: [], domain_mode: "all", domains: "" }

const SOURCE_LABEL: Record<string, string> = {
  config: "配置", rule: "规则", script: "脚本", runtime: "运行", subscription: "订阅",
}
const SOURCE_FIX: Record<string, string> = {
  config: "在本组补齐条件", rule: "去「规则」页检查或重新选择",
  script: "去「规则」页检查脚本", runtime: "看脚本报错内容修正 JS 后重跑",
  subscription: "去「订阅」页重新解析 / 改订阅地址",
}

function ruleSummary(r: Rule): string {
  const parts: string[] = [r.type]
  if (r.match?.host) parts.push(r.match.host)
  if (r.match?.path) parts.push(r.match.path)
  if (r.body_replace) parts.push(`${r.body_replace.from} → ${r.body_replace.to}`)
  return parts.join(" · ")
}

function isSubRule(id: string): boolean {
  return id.startsWith("sub-")
}

function toggleIn(list: string[], v: string): string[] {
  return list.includes(v) ? list.filter((x) => x !== v) : [...list, v]
}

function deviceKey(d: Device): string {
  return `${d.ip}|${d.mac}|${d.name}`
}

export function GroupsPanel() {
  const [groups, setGroups] = useState<Group[]>([])
  const [effective, setEffective] = useState<Effective | null>(null)
  const [knownDevices, setKnownDevices] = useState<Device[]>([])
  const [rules, setRules] = useState<Rule[]>([])
  const [scripts, setScripts] = useState<string[]>([])
  const [editing, setEditing] = useState<string | null>(null) // null | "new" | group id
  const [draft, setDraft] = useState<Draft>(EMPTY_DRAFT)
  const [ruleSearch, setRuleSearch] = useState("")
  const [error, setError] = useState<string | null>(null)
  const [msg, setMsg] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  const load = useCallback(async () => {
    try {
      const res = await fetch(apiURL("/api/groups"))
      if (!res.ok) {
        setError(await res.text())
        return
      }
      const j = (await res.json()) as { groups?: Group[]; effective?: Effective; known_devices?: Device[] }
      setGroups(j.groups ?? [])
      setEffective(j.effective ?? null)
      setKnownDevices(j.known_devices ?? [])
      setError(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : "加载需求组失败")
    }
  }, [])

  const loadRefs = useCallback(async () => {
    try {
      const [rr, ss] = await Promise.all([
        fetch(apiURL("/api/rules")),
        fetch(apiURL("/api/scripts")),
      ])
      if (rr.ok) setRules(((await rr.json()) as { rules?: Rule[] }).rules ?? [])
      if (ss.ok) setScripts(((await ss.json()) as { scripts?: string[] }).scripts ?? [])
    } catch {
      /* 规则/脚本拉取失败不算致命, 组仍能勾选/保存已有 ID */
    }
  }, [])

  useEffect(() => {
    void load()
    void loadRefs()
  }, [load, loadRefs])

  function startNew() {
    setDraft({ ...EMPTY_DRAFT })
    setEditing("new")
    setError(null)
    setMsg(null)
  }

  function startEdit(g: Group) {
    setDraft({
      name: g.name,
      rule_ids: [...(g.rule_ids ?? [])],
      scripts: [...(g.scripts ?? [])],
      devices: (g.devices ?? []).map((d) => ({ ...d })),
      domain_mode: g.domain_mode === "only" ? "only" : "all",
      domains: (g.domains ?? []).join("\n"),
    })
    setEditing(g.id)
    setError(null)
    setMsg(null)
  }

  async function save() {
    if (!draft.name.trim()) {
      setError("请填写需求组名称")
      return
    }
    const body: Group = {
      id: editing === "new" ? "" : (editing ?? ""),
      name: draft.name.trim(),
      enabled: true,
      rule_ids: draft.rule_ids,
      scripts: draft.scripts,
      devices: draft.devices,
      domain_mode: draft.domain_mode,
      domains: draft.domains.split(/[\n,，]+/).map((s) => s.trim()).filter(Boolean),
    }
    setBusy(true)
    setError(null)
    try {
      const isNew = editing === "new"
      const res = await fetch(apiURL(isNew ? "/api/groups" : `/api/groups/${editing}`), {
        method: isNew ? "POST" : "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      })
      if (!res.ok) {
        setError(await res.text())
        return
      }
      setMsg(isNew ? "需求组已创建并默认勾选" : "需求组已保存")
      setEditing(null)
      await load()
    } catch (e) {
      setError(e instanceof Error ? e.message : "保存失败")
    } finally {
      setBusy(false)
    }
  }

  async function toggle(g: Group) {
    setBusy(true)
    try {
      const res = await fetch(apiURL(`/api/groups/${g.id}`), {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ ...g, enabled: !g.enabled }),
      })
      if (!res.ok) {
        setError(await res.text())
        return
      }
      await load()
    } catch (e) {
      setError(e instanceof Error ? e.message : "操作失败")
    } finally {
      setBusy(false)
    }
  }

  async function remove(g: Group) {
    setBusy(true)
    try {
      const res = await fetch(apiURL(`/api/groups/${g.id}`), { method: "DELETE" })
      if (!res.ok) {
        setError(await res.text())
        return
      }
      if (editing === g.id) setEditing(null)
      await load()
    } catch (e) {
      setError(e instanceof Error ? e.message : "删除失败")
    } finally {
      setBusy(false)
    }
  }

  const visibleRules = useMemo(() => {
    const q = ruleSearch.trim().toLowerCase()
    return q ? rules.filter((r) => r.id.toLowerCase().includes(q) || ruleSummary(r).toLowerCase().includes(q)) : rules
  }, [rules, ruleSearch])

  const enabledCount = groups.filter((g) => g.enabled).length
  const totalIssues = groups.reduce((n, g) => n + (g.errors?.length ?? 0), 0)

  return (
    <div className="flex h-full min-h-0 flex-col" data-testid="groups-panel">
      <div className="flex flex-wrap items-center gap-2 border-b border-border/70 px-4 py-2" data-testid="groups-toolbar">
        <span className="text-xs font-semibold text-foreground">需求组</span>
        <Button size="sm" onClick={startNew} data-testid="groups-new">
          <Plus className="mr-1 h-3 w-3" /> 新建需求组
        </Button>
        <span className="ml-auto text-[11px] text-muted-foreground">
          勾选多个组 → 条件取并集，共同决定代理分析的流量
        </span>
      </div>

      <div className="border-b border-border/70 bg-card/40 px-4 py-2" data-testid="groups-effective">
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[11px]">
          <span className="font-semibold text-foreground">当前生效条件</span>
          <span className="text-muted-foreground">已勾选 <b className="text-foreground">{enabledCount}</b> 个组</span>
          <span className="text-muted-foreground">规则 <b className="text-foreground">{effective?.rule_ids?.length ?? 0}</b></span>
          <span className="text-muted-foreground">设备 <b className="text-foreground">{effective?.devices?.length ?? 0}</b>（空=全部）</span>
          <span className="text-muted-foreground">
            域名 <b className="text-foreground">{effective?.domain_mode === "only" ? `仅 ${effective.domains?.length ?? 0} 个` : "全部"}</b>
          </span>
          {totalIssues > 0 ? (
            <span className="flex items-center gap-1 rounded bg-destructive/15 px-1.5 py-0.5 text-destructive" data-testid="groups-issue-total">
              <AlertTriangle className="h-3 w-3" /> 共 {totalIssues} 处需修正
            </span>
          ) : (
            <span className="flex items-center gap-1 text-emerald-500"><Check className="h-3 w-3" /> 无异常</span>
          )}
        </div>
      </div>

      {error ? <p className="px-4 py-1 text-xs text-destructive" data-testid="groups-error">{error}</p> : null}
      {msg && !error ? <p className="px-4 text-xs text-emerald-500" data-testid="groups-msg">{msg}</p> : null}

      <div className="min-h-0 flex-1 overflow-auto px-4 pb-4 pt-2" data-testid="groups-list">
        {groups.length === 0 && editing === null ? (
          <p className="rounded-lg border border-border bg-card/60 p-3 text-xs text-muted-foreground">
            还没有需求组。点「新建需求组」：在一个组里同时选规则、脚本、设备与域名范围，之后勾选多个组即可一起分析流量。
          </p>
        ) : null}

        {editing === "new" ? (
          <div className="mb-3 rounded-lg border border-primary/60 bg-card/60 p-3" data-testid="groups-editor-new">
            <Editor
              draft={draft}
              setDraft={setDraft}
              rules={rules}
              visibleRules={visibleRules}
              ruleSearch={ruleSearch}
              setRuleSearch={setRuleSearch}
              scripts={scripts}
              devices={knownDevices}
              busy={busy}
              onSave={() => void save()}
              onCancel={() => setEditing(null)}
            />
          </div>
        ) : null}

        {groups.map((g) => (
          <div key={g.id} className={`mb-3 rounded-lg border ${g.enabled ? "border-primary/50" : "border-border"} bg-card/60`} data-testid={`groups-card-${g.id}`}>
            <div className="flex flex-wrap items-center gap-2 px-3 py-2">
              <button
                type="button"
                className={`flex h-5 w-5 shrink-0 items-center justify-center rounded border ${g.enabled ? "border-primary bg-primary text-primary-foreground" : "border-border"}`}
                title={g.enabled ? "取消勾选" : "勾选此组参与分析"}
                onClick={() => void toggle(g)}
                data-testid={`groups-toggle-${g.id}`}
              >
                {g.enabled ? <Check className="h-3 w-3" /> : null}
              </button>
              <span className="text-xs font-semibold text-foreground">{g.name || g.id}</span>
              <span className="rounded bg-primary/10 px-1.5 py-0.5 text-[10px] text-primary">规则 {g.rule_ids?.length ?? 0}</span>
              <span className="rounded bg-primary/10 px-1.5 py-0.5 text-[10px] text-primary">脚本 {g.scripts?.length ?? 0}</span>
              <span className="rounded bg-primary/10 px-1.5 py-0.5 text-[10px] text-primary">设备 {g.devices?.length ?? 0}（空=全部）</span>
              <span className="rounded bg-primary/10 px-1.5 py-0.5 text-[10px] text-primary">
                域名 {g.domain_mode === "only" ? `仅 ${g.domains?.length ?? 0} 个` : "全部"}
              </span>
              <div className="ml-auto flex items-center gap-1">
                <Button size="xs" variant="ghost" onClick={() => startEdit(g)} data-testid={`groups-edit-${g.id}`}>
                  <Pencil className="h-3 w-3" /> 编辑
                </Button>
                <Button size="icon-xs" variant="ghost" onClick={() => void remove(g)} data-testid={`groups-del-${g.id}`}>
                  <Trash2 className="h-3 w-3" />
                </Button>
              </div>
            </div>

            {(g.errors?.length ?? 0) > 0 ? (
              <div className="mx-3 mb-2 rounded border border-destructive/60 bg-destructive/10 px-2 py-2" data-testid={`groups-errors-${g.id}`}>
                <div className="mb-1 flex items-center gap-1.5 text-[11px] font-semibold text-destructive">
                  <AlertTriangle className="h-3.5 w-3.5" />
                  本组有 {g.errors?.length} 处问题，勾选后条件可能不生效 / 改写不生效
                </div>
                <ul className="space-y-1">
                  {g.errors?.map((it, i) => (
                    <li key={`${it.source}-${it.ref}-${i}`} className="flex flex-wrap items-start gap-1.5 text-[11px] text-foreground" data-testid={`groups-issue-${g.id}-${i}`}>
                      <span className="rounded bg-destructive/20 px-1 py-0.5 text-[10px] text-destructive">{SOURCE_LABEL[it.source] ?? it.source}</span>
                      {it.ref ? <span className="break-all font-mono text-[10px] text-muted-foreground">{it.ref}</span> : null}
                      <span className="break-all">{it.message}</span>
                      <span className="text-[10px] text-muted-foreground">· {SOURCE_FIX[it.source] ?? "检查配置"}</span>
                    </li>
                  ))}
                </ul>
              </div>
            ) : (
              <div className="mx-3 mb-2 flex items-center gap-1 text-[11px] text-emerald-500" data-testid={`groups-ok-${g.id}`}>
                <Check className="h-3 w-3" /> 组内引用与运行均正常
              </div>
            )}

            {editing === g.id ? (
              <div className="border-t border-border/70 p-3" data-testid={`groups-editor-${g.id}`}>
                <Editor
                  draft={draft}
                  setDraft={setDraft}
                  rules={rules}
                  visibleRules={visibleRules}
                  ruleSearch={ruleSearch}
                  setRuleSearch={setRuleSearch}
                  scripts={scripts}
                  devices={knownDevices}
                  busy={busy}
                  onSave={() => void save()}
                  onCancel={() => setEditing(null)}
                />
              </div>
            ) : null}
          </div>
        ))}
      </div>
    </div>
  )
}

type EditorProps = {
  draft: Draft
  setDraft: (d: Draft) => void
  rules: Rule[]
  visibleRules: Rule[]
  ruleSearch: string
  setRuleSearch: (s: string) => void
  scripts: string[]
  devices: Device[]
  busy: boolean
  onSave: () => void
  onCancel: () => void
}

function Editor(p: EditorProps) {
  const { draft, setDraft } = p
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-2">
        <label className="w-20 text-[11px] text-muted-foreground">组名</label>
        <input
          className="nl-set-input h-8 w-64"
          placeholder="例如：学信网学籍改写"
          value={draft.name}
          onChange={(e) => setDraft({ ...draft, name: e.target.value })}
          data-testid="groups-editor-name"
        />
      </div>

      <div>
        <div className="mb-1 flex items-center gap-2">
          <span className="w-20 text-[11px] text-muted-foreground">规则</span>
          <span className="text-[10px] text-muted-foreground">已选 {draft.rule_ids.length} 条；带「订阅」标签的是订阅解析出的卡片</span>
          <input
            className="nl-set-input ml-auto h-7 w-44"
            placeholder="搜索规则 ID / 内容"
            value={p.ruleSearch}
            onChange={(e) => p.setRuleSearch(e.target.value)}
            data-testid="groups-editor-rule-search"
          />
        </div>
        <div className="max-h-36 overflow-auto rounded border border-border bg-background/40 p-1.5" data-testid="groups-editor-rules">
          {p.visibleRules.length === 0 ? (
            <p className="p-1 text-[11px] text-muted-foreground">没有可选规则，去「规则」页或「订阅」页添加。</p>
          ) : (
            p.visibleRules.map((r) => (
              <label key={r.id} className="flex cursor-pointer items-start gap-1.5 rounded px-1 py-0.5 hover:bg-primary/5">
                <input
                  type="checkbox"
                  className="mt-0.5"
                  checked={draft.rule_ids.includes(r.id)}
                  onChange={() => setDraft({ ...draft, rule_ids: toggleIn(draft.rule_ids, r.id) })}
                  data-testid={`groups-rule-${r.id}`}
                />
                <span className="break-all font-mono text-[10px] text-foreground">{r.id}</span>
                {isSubRule(r.id) ? <span className="rounded bg-amber-500/20 px-1 text-[10px] text-amber-700 dark:text-amber-300">订阅</span> : null}
                <span className="truncate text-[10px] text-muted-foreground">{ruleSummary(r)}</span>
              </label>
            ))
          )}
        </div>
        {p.rules.length > p.visibleRules.length ? (
          <span className="text-[10px] text-muted-foreground">共 {p.rules.length} 条，搜索结果 {p.visibleRules.length} 条；已选中的规则即使不在结果里也会保留。</span>
        ) : null}
      </div>

      <div>
        <div className="mb-1 flex items-center gap-2">
          <span className="w-20 text-[11px] text-muted-foreground">脚本</span>
          <span className="text-[10px] text-muted-foreground">已选 {draft.scripts.length} 个</span>
        </div>
        <div className="max-h-28 overflow-auto rounded border border-border bg-background/40 p-1.5" data-testid="groups-editor-scripts">
          {p.scripts.length === 0 ? (
            <p className="p-1 text-[11px] text-muted-foreground">没有脚本，去「规则」页添加。</p>
          ) : (
            p.scripts.map((n) => (
              <label key={n} className="flex cursor-pointer items-center gap-1.5 rounded px-1 py-0.5 hover:bg-primary/5">
                <input
                  type="checkbox"
                  checked={draft.scripts.includes(n)}
                  onChange={() => setDraft({ ...draft, scripts: toggleIn(draft.scripts, n) })}
                  data-testid={`groups-script-${n}`}
                />
                <span className="font-mono text-[10px] text-foreground">{n}</span>
                {n.startsWith("sub-") ? <span className="rounded bg-amber-500/20 px-1 text-[10px] text-amber-700 dark:text-amber-300">订阅生成</span> : null}
              </label>
            ))
          )}
        </div>
      </div>

      <div>
        <div className="mb-1 flex items-center gap-2">
          <span className="w-20 text-[11px] text-muted-foreground">抓取设备</span>
          <span className="text-[10px] text-muted-foreground">不选 = 全部设备</span>
          <Button size="xs" variant="ghost" onClick={() => setDraft({ ...draft, devices: [] })} data-testid="groups-devices-all">
            清空（全部设备）
          </Button>
        </div>
        <div className="max-h-28 overflow-auto rounded border border-border bg-background/40 p-1.5" data-testid="groups-editor-devices">
          {p.devices.length === 0 ? (
            <p className="p-1 text-[11px] text-muted-foreground">设备表为空，可先在插件外壳页勾选设备；不选则分析全部设备。</p>
          ) : (
            p.devices.map((d) => {
              const k = deviceKey(d)
              const on = draft.devices.some((x) => deviceKey(x) === k)
              return (
                <label key={k} className="flex cursor-pointer items-center gap-1.5 rounded px-1 py-0.5 hover:bg-primary/5">
                  <input
                    type="checkbox"
                    checked={on}
                    onChange={() => setDraft({ ...draft, devices: on ? draft.devices.filter((x) => deviceKey(x) !== k) : [...draft.devices, { ...d }] })}
                    data-testid={`groups-device-${d.ip}`}
                  />
                  <span className="font-mono text-[10px] text-foreground">{d.ip || d.mac || d.name}</span>
                  <span className="text-[10px] text-muted-foreground">{d.name || d.mac}</span>
                </label>
              )
            })
          )}
        </div>
      </div>

      <div>
        <div className="mb-1 flex items-center gap-3">
          <span className="w-20 text-[11px] text-muted-foreground">域名范围</span>
          <label className="flex items-center gap-1 text-[11px] text-foreground">
            <input type="radio" checked={draft.domain_mode === "all"} onChange={() => setDraft({ ...draft, domain_mode: "all" })} data-testid="groups-domain-all" />
            全部域名
          </label>
          <label className="flex items-center gap-1 text-[11px] text-foreground">
            <input type="radio" checked={draft.domain_mode === "only"} onChange={() => setDraft({ ...draft, domain_mode: "only" })} data-testid="groups-domain-only" />
            仅这些域名
          </label>
        </div>
        {draft.domain_mode === "only" ? (
          <textarea
            className="h-20 w-full resize-y rounded border border-border bg-background/40 p-2 font-mono text-[11px] text-foreground"
            placeholder={"每行一个域名，支持 *.example.com / .example.com\n例如：\nmy.chsi.com.cn\n*.alipay.com"}
            value={draft.domains}
            onChange={(e) => setDraft({ ...draft, domains: e.target.value })}
            data-testid="groups-editor-domains"
          />
        ) : (
          <p className="text-[10px] text-muted-foreground">全部域名：不按域名过滤；组内规则与脚本仍只对命中的会话生效。</p>
        )}
      </div>

      <div className="flex items-center gap-2 border-t border-border/70 pt-2">
        <Button size="sm" disabled={p.busy} onClick={p.onSave} data-testid="groups-editor-save">
          <Check className="mr-1 h-3 w-3" /> 保存并勾选
        </Button>
        <Button size="xs" variant="ghost" onClick={p.onCancel} data-testid="groups-editor-cancel">
          <X className="h-3 w-3" /> 取消
        </Button>
      </div>
    </div>
  )
}
