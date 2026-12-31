import { apiURL } from "@/lib/api"
import { useCallback, useEffect, useState } from "react"
import { AlertTriangle, ChevronDown, ChevronRight, Copy, FileJson, Pencil, Plus, RefreshCw, Trash2, X } from "lucide-react"

import { Button } from "@/components/ui/button"
import { SubscriptionBundleDrawer, SubscriptionBundlePanel } from "@/components/subscription-bundle"

// [IA v1.6] 「订阅」独立成页: 每条订阅是一张卡, 展开后把解析结果渲染成
// 一张张可被需求组选择的规则卡片; 解析/拉取/脚本抓取错误直接红字显示在卡上。

type Sub = {
  id: string
  name: string
  url: string
  format: string
  enabled: boolean
  interval_min?: number
  last_update?: number
  last_error?: string
  rule_count?: number
  rewrite_count?: number
  script_count?: number
  skipped_count?: number
}

type Item = {
  id: string
  kind: "rule" | "warning" | "error"
  title: string
  summary: string
  type?: string
  enabled?: boolean
  selectable?: boolean
}

type ItemsResp = {
  items?: Item[]
  warnings?: string[]
  skipped?: number
  last_error?: string
  rule_count?: number
  rewrite_count?: number
  script_count?: number
}

const KIND_BADGE: Record<string, string> = {
  rule: "规则", warning: "解析提示", error: "错误",
}

export function SubscriptionsPanel({ onChanged, showAddForm = true, referencedIds }: { onChanged?: () => void; showAddForm?: boolean; referencedIds?: ReadonlySet<string> }) {
  const [subs, setSubs] = useState<Sub[]>([])
  const [name, setName] = useState("")
  const [url, setUrl] = useState("")
  const [interval, setInterval] = useState("0")
  const [open, setOpen] = useState<Record<string, boolean>>({})
  const [items, setItems] = useState<Record<string, ItemsResp>>({})
  const [error, setError] = useState<string | null>(null)
  const [msg, setMsg] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  // [v1.7.2.1] 订阅编辑: 查看/编辑/删除闭环, 缺的「编辑」补上。
  const [editing, setEditing] = useState<Sub | null>(null)
  const [eName, setEName] = useState("")
  const [eUrl, setEUrl] = useState("")
  const [eFormat, setEFormat] = useState("auto")
  const [eInterval, setEInterval] = useState("0")
  // 卡片级「规则集合（整包）」独立抽屉；编辑抽屉内另以内嵌面板呈现同一工作台。
  const [bundleSub, setBundleSub] = useState<Sub | null>(null)

  const load = useCallback(async () => {
    try {
      const res = await fetch(apiURL("/api/subscriptions"))
      if (!res.ok) {
        setError(await res.text())
        return
      }
      const j = (await res.json()) as { subs?: Sub[] }
      setSubs(j.subs ?? [])
      setError(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : "加载订阅失败")
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  async function loadItems(id: string) {
    try {
      const res = await fetch(apiURL(`/api/subscriptions/${id}/items`))
      if (!res.ok) {
        setError(await res.text())
        return
      }
      const j = (await res.json()) as ItemsResp
      setItems((prev) => ({ ...prev, [id]: j }))
    } catch (e) {
      setError(e instanceof Error ? e.message : "读取解析条目失败")
    }
  }

  async function toggleExpand(s: Sub) {
    const next = !open[s.id]
    setOpen((prev) => ({ ...prev, [s.id]: next }))
    if (next) await loadItems(s.id)
  }

  async function add() {
    if (!url.trim()) {
      setError("请填写订阅地址")
      return
    }
    setBusy(true)
    try {
      const res = await fetch(apiURL("/api/subscriptions"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ url: url.trim(), name: name.trim(), format: "auto", interval_min: Number(interval) || 0 }),
      })
      if (!res.ok) {
        setError(await res.text())
        return
      }
      setMsg("已添加订阅并立即解析")
      setName("")
      setUrl("")
      await load()
      onChanged?.()
    } catch (e) {
      setError(e instanceof Error ? e.message : "添加失败")
    } finally {
      setBusy(false)
    }
  }

  function openEdit(s: Sub) {
    setEditing(s)
    setEName(s.name)
    setEUrl(s.url)
    setEFormat(s.format || "auto")
    setEInterval(String(s.interval_min ?? 0))
    setError(null)
    setMsg(null)
  }

  async function saveEdit() {
    if (!editing) return
    if (!eUrl.trim()) { setError("请填写订阅地址"); return }
    setBusy(true)
    setError(null)
    setMsg(null)
    try {
      const res = await fetch(apiURL(`/api/subscriptions/${editing.id}`), {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          name: eName.trim(), url: eUrl.trim(), format: eFormat,
          interval_min: Number(eInterval) || 0,
        }),
      })
      if (!res.ok) { setError(await res.text()); return }
      setMsg("订阅已更新" + (eUrl.trim() !== editing.url ? "，已用新地址重新解析" : ""))
      setEditing(null)
      await load()
      onChanged?.()
    } catch (e) {
      setError(e instanceof Error ? e.message : "保存失败")
    } finally { setBusy(false) }
  }

  async function act(id: string, method: string, body?: unknown) {
    setBusy(true)
    setError(null)
    try {
      const res = await fetch(apiURL(`/api/subscriptions/${id}${method === "POST" ? "/update" : ""}`), {
        method,
        headers: body ? { "Content-Type": "application/json" } : undefined,
        body: body ? JSON.stringify(body) : undefined,
      })
      if (!res.ok) {
        setError(await res.text())
        return
      }
      await load()
      if (open[id]) await loadItems(id)
      onChanged?.()
    } catch (e) {
      setError(e instanceof Error ? e.message : "操作失败")
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="flex h-full min-h-0 flex-col" data-testid="subscriptions-panel">
      {showAddForm ? (
      <div className="flex flex-wrap items-center gap-2 border-b border-border/70 px-4 py-2" data-testid="subs-toolbar">
        <span className="text-xs font-semibold text-foreground">订阅</span>
        <input className="nl-set-input h-8 w-36" placeholder="备注名" value={name} onChange={(e) => setName(e.target.value)} data-testid="subs-name" />
        <input className="nl-set-input h-8 w-72" placeholder="订阅地址 http(s)://…（QuanX/Loon/Surge/列表自动识别）" value={url} onChange={(e) => setUrl(e.target.value)} data-testid="subs-url" />
        <input className="nl-set-input h-8 w-20" placeholder="分钟,0=手动" value={interval} onChange={(e) => setInterval(e.target.value)} data-testid="subs-interval" />
        <Button size="sm" disabled={busy} onClick={() => void add()} data-testid="subs-add">
          <Plus className="mr-1 h-3 w-3" /> 添加订阅
        </Button>
        <Button size="xs" variant="ghost" onClick={() => void load()} data-testid="subs-refresh">
          <RefreshCw className="h-3 w-3" /> 刷新
        </Button>
        <span className="ml-auto text-[11px] text-muted-foreground">解析出的规则卡片可在「需求组」里按 ID 选择</span>
      </div>
      ) : null}

      {error ? <p className="px-4 py-1 text-xs text-destructive" data-testid="subs-error">{error}</p> : null}
      {msg && !error ? <p className="px-4 text-xs text-emerald-500" data-testid="subs-msg">{msg}</p> : null}

      <div className="min-h-0 flex-1 overflow-auto px-4 pb-4 pt-2" data-testid="subs-list">
        {subs.length === 0 ? (
          <p className="rounded-lg border border-border bg-card/60 p-3 text-xs text-muted-foreground">
            还没有订阅。点右上方「新增订阅」添加；订阅会自动解析成规则、脚本与范围，解析结果以卡片展开。
          </p>
        ) : null}

        {subs.map((s) => {
          const resp = items[s.id]
          const cards = resp?.items ?? []
          const problemCount = (s.last_error ? 1 : 0) + (s.skipped_count ?? 0)
          const referenced = referencedIds?.has(s.id) ?? false
          return (
            <div key={s.id} className={`mb-3 rounded-lg border bg-card/60 ${referenced ? "border-primary/40" : "border-border"}`} data-testid={`subs-card-${s.id}`}>
              <div className="flex flex-wrap items-center gap-2 px-3 py-2">
                <span className={`rounded px-1.5 py-0.5 text-[10px] ${referenced ? "bg-emerald-500/15 text-emerald-600 dark:text-emerald-400" : "bg-muted text-muted-foreground"}`} data-testid={`subs-reference-${s.id}`}>{referenced ? "被引用" : "未引用"}</span>
                <span className="text-xs font-semibold text-foreground">{s.name || s.id}</span>
                <span className="rounded bg-primary/15 px-1 py-0.5 text-[10px] text-primary">{s.format}</span>
                <span className="break-all font-mono text-[10px] text-muted-foreground">{s.url}</span>
                <span className="text-[10px] text-muted-foreground">
                  规则 {s.rule_count ?? 0} · 改写 {s.rewrite_count ?? 0} · 脚本 {s.script_count ?? 0}
                </span>
                <div className="ml-auto flex items-center gap-1">
                  <Button size="xs" variant="ghost" onClick={() => void toggleExpand(s)} data-testid={`subs-expand-${s.id}`}>
                    {open[s.id] ? <ChevronDown className="h-3 w-3" /> : <ChevronRight className="h-3 w-3" />}
                    解析条目
                  </Button>
                  <Button size="xs" variant="ghost" onClick={() => void act(s.id, "POST")} data-testid={`subs-update-${s.id}`}>
                    <RefreshCw className="h-3 w-3" /> 重新解析
                  </Button>
                  <Button size="xs" variant="ghost" onClick={() => setBundleSub(s)} data-testid={`subs-bundle-${s.id}`}>
                    <FileJson className="h-3 w-3" /> 规则集合（整包）
                  </Button>
                  <Button size="xs" variant="ghost" onClick={() => openEdit(s)} data-testid={`subs-edit-${s.id}`}>
                    <Pencil className="h-3 w-3" /> 编辑
                  </Button>
                  <Button size="icon-xs" variant="ghost" onClick={() => void act(s.id, "DELETE")} data-testid={`subs-del-${s.id}`}>
                    <Trash2 className="h-3 w-3" />
                  </Button>
                </div>
              </div>

              {problemCount > 0 || (s.last_error ?? "") !== "" ? (
                <div className="mx-3 mb-2 flex items-start gap-2 rounded border border-amber-500/60 bg-amber-500/10 px-2 py-1.5 text-[11px] text-amber-700 dark:text-amber-300" data-testid={`subs-alert-${s.id}`}>
                  <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                  <div>
                    <span className="font-semibold">解析有 {problemCount} 处需要注意：</span>
                    {s.last_error ? <span className="ml-1 break-all">{s.last_error}</span> : null}
                    {(s.skipped_count ?? 0) > 0 ? <span className="ml-1">有 {s.skipped_count} 行未识别被跳过，展开看具体提示。</span> : null}
                  </div>
                </div>
              ) : null}

              {open[s.id] ? (
                <div className="border-t border-border/70 px-3 py-2" data-testid={`subs-items-${s.id}`}>
                  {cards.length === 0 ? (
                    <p className="text-[11px] text-muted-foreground">{resp ? "这条订阅没有生成任何规则卡片，也没有解析提示。" : "正在读取解析条目…"}</p>
                  ) : (
                    <div className="grid grid-cols-1 gap-1.5 md:grid-cols-2 xl:grid-cols-3">
                      {cards.map((it) => (
                        <div
                          key={it.id}
                          className={`rounded border px-2 py-1.5 ${it.kind === "error" ? "border-destructive/60 bg-destructive/10" : it.kind === "warning" ? "border-amber-500/50 bg-amber-500/5" : "border-border bg-background/40"}`}
                          data-testid={`subs-item-${it.id}`}
                        >
                          <div className="flex items-center gap-1.5">
                            <span className={`rounded px-1 py-0.5 text-[10px] ${it.kind === "error" ? "bg-destructive/20 text-destructive" : it.kind === "warning" ? "bg-amber-500/20 text-amber-700 dark:text-amber-300" : "bg-primary/15 text-primary"}`}>
                              {KIND_BADGE[it.kind]}
                            </span>
                            {it.type ? <span className="text-[10px] text-muted-foreground">{it.type}</span> : null}
                            <span className="truncate text-[11px] font-medium text-foreground">{it.title}</span>
                            {it.enabled === false ? <span className="text-[10px] text-muted-foreground">停用</span> : null}
                          </div>
                          <p className="mt-1 break-all font-mono text-[10px] text-muted-foreground">{it.summary}</p>
                          {it.selectable ? (
                            <div className="mt-1 flex items-center gap-1">
                              <span className="text-[10px] text-muted-foreground">需求组可选 ID: {it.id}</span>
                              <button
                                type="button"
                                className="rounded border border-border px-1 text-[10px] text-muted-foreground hover:text-foreground"
                                onClick={() => void navigator.clipboard?.writeText(it.id)}
                                data-testid={`subs-copy-${it.id}`}
                              >
                                <Copy className="inline h-2.5 w-2.5" /> 复制
                              </button>
                            </div>
                          ) : null}
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              ) : null}
            </div>
          )
        })}
      </div>
      {editing ? (
        <div className="fixed inset-0 z-50 flex justify-end bg-black/40" onClick={() => setEditing(null)} data-testid="subs-edit-drawer">
          <div className="flex h-full w-full max-w-[960px] flex-col overflow-auto border-l border-border bg-card p-4 shadow-xl" onClick={(e) => e.stopPropagation()}>
            <div className="mb-3 flex items-center gap-2">
              <span className="text-sm font-semibold text-foreground">编辑订阅 · {editing.name || editing.id}</span>
              <Button size="icon-xs" variant="ghost" className="ml-auto" onClick={() => setEditing(null)} data-testid="subs-edit-close"><X className="h-3.5 w-3.5" /></Button>
            </div>
            <p className="mb-3 break-all font-mono text-[10px] text-muted-foreground">{editing.id}</p>
            <div className="grid grid-cols-1 gap-5 lg:grid-cols-[minmax(0,360px)_minmax(0,1fr)]">
              <div data-testid="subs-edit-config">
                <label className="mb-1 block text-[11px] text-muted-foreground">备注名</label>
                <input className="nl-set-input mb-3 h-8 w-full" value={eName} onChange={(e) => setEName(e.target.value)} data-testid="subs-edit-name" />
                <label className="mb-1 block text-[11px] text-muted-foreground">订阅地址 http(s)://…（改地址后立即重新解析）</label>
                <input className="nl-set-input mb-3 h-8 w-full" value={eUrl} onChange={(e) => setEUrl(e.target.value)} data-testid="subs-edit-url" />
                <label className="mb-1 block text-[11px] text-muted-foreground">解析格式</label>
                <select className="nl-set-input mb-3 h-8 w-full" value={eFormat} onChange={(e) => setEFormat(e.target.value)} data-testid="subs-edit-format">
                  {(["auto", "quanx", "surge", "loon", "list"] as const).map((f) => <option key={f} value={f}>{f}</option>)}
                </select>
                <label className="mb-1 block text-[11px] text-muted-foreground">自动更新间隔（分钟，0=仅手动，最小 5）</label>
                <input className="nl-set-input mb-3 h-8 w-full" value={eInterval} onChange={(e) => setEInterval(e.target.value)} data-testid="subs-edit-interval" />
                {error ? <p className="mb-2 text-xs text-destructive">{error}</p> : null}
                <div className="mt-2 flex items-center gap-2">
                  <Button size="sm" disabled={busy} onClick={() => void saveEdit()} data-testid="subs-edit-save"><Pencil className="mr-1 h-3 w-3" /> 保存订阅配置</Button>
                  <Button size="xs" variant="ghost" onClick={() => setEditing(null)}>取消</Button>
                </div>
                <p className="mt-3 text-[10px] text-muted-foreground">删除订阅请回到卡片上的垃圾桶按钮；展开「解析条目」可查看该订阅解析出的内容。</p>
              </div>
              <div className="min-h-[420px] rounded border border-border/70 bg-background/30 p-3" data-testid="subs-edit-bundle">
                <SubscriptionBundlePanel subId={editing.id} subName={editing.name || editing.id} />
              </div>
            </div>
          </div>
        </div>
      ) : null}
      {bundleSub ? (
        <SubscriptionBundleDrawer subId={bundleSub.id} subName={bundleSub.name || bundleSub.id} onClose={() => setBundleSub(null)} />
      ) : null}
    </div>
  )
}
