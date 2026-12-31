import { useCallback, useEffect, useState } from "react"
import { Copy, Download, RefreshCw, Save, X } from "lucide-react"
import { Button } from "@/components/ui/button"
import { apiURL } from "@/lib/api"

// [v1.7.2.1] 订阅整包规则集合工作台。作用域是「这一条订阅」解析出的全部规则
// (域名/改写/脚本/MITM 主机/远程引用), 作为一个大 JSON/YAML 文档查看、两种格式
// 互转、复制、导出整包、编辑后保存。挂在订阅编辑抽屉与订阅卡片上, 不再藏在
// 规则库页的全局抽屉里(admin 反馈: 在订阅里面编辑根本看不到、也没法导出)。
type Bundle = { json: string; yaml: string; count: number }
type Fmt = "json" | "yaml"

export function SubscriptionBundlePanel({ subId, subName }: { subId: string; subName: string }) {
  const [bundle, setBundle] = useState<Bundle | null>(null)
  const [fmt, setFmt] = useState<Fmt>("json")
  const [text, setText] = useState("")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [msg, setMsg] = useState<string | null>(null)

  const endpoint = apiURL(`/api/subscriptions/${subId}/bundle`)

  const load = useCallback(async () => {
    try {
      const res = await fetch(endpoint, { headers: { "Cache-Control": "no-store" } })
      if (!res.ok) throw new Error(await res.text())
      const j = (await res.json()) as Bundle
      setBundle(j)
      setFmt("json")
      setText(j.json)
      setError(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : "加载规则集合失败")
    }
  }, [endpoint])
  useEffect(() => { void load() }, [load])

  async function convert(from: Fmt, content: string): Promise<Bundle> {
    const res = await fetch(endpoint, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ format: from, text: content }),
    })
    if (!res.ok) throw new Error(await res.text())
    return (await res.json()) as Bundle
  }

  async function switchTo(next: Fmt) {
    setBusy(true); setError(null); setMsg(null)
    try {
      const j = await convert(fmt, text)
      setBundle(j)
      setFmt(next)
      setText(next === "json" ? j.json : j.yaml)
      setMsg(`已按当前内容转换为 ${next.toUpperCase()}，共 ${j.count} 条规则`)
    } catch (e) {
      setError(e instanceof Error ? e.message : "格式转换失败")
    } finally { setBusy(false) }
  }

  async function copyAll() {
    try {
      await navigator.clipboard.writeText(text)
      setMsg("已复制整包规则集合到剪贴板")
    } catch (e) {
      setError(e instanceof Error ? e.message : "复制失败")
    }
  }

  function exportAll() {
    const blob = new Blob([text], { type: fmt === "json" ? "application/json;charset=utf-8" : "text/yaml;charset=utf-8" })
    const url = URL.createObjectURL(blob)
    const a = document.createElement("a")
    a.href = url
    a.download = `netloom-${(subName || subId).replace(/[^\w\u4e00-\u9fa5-]+/g, "_")}-rules.${fmt}`
    document.body.appendChild(a)
    a.click()
    a.remove()
    URL.revokeObjectURL(url)
    setMsg(`已导出 ${fmt.toUpperCase()} 整包规则集合（${bundle?.count ?? 0} 条规则）`)
  }

  async function saveAll() {
    setBusy(true); setError(null); setMsg(null)
    try {
      const res = await fetch(endpoint, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ format: fmt, text }),
      })
      if (!res.ok) throw new Error(await res.text())
      const j = (await res.json()) as Bundle
      setBundle(j)
      setText(fmt === "json" ? j.json : j.yaml)
      setMsg(`已保存整包规则集合（${j.count} 条规则）并重新适配生效`)
      await load()
    } catch (e) {
      setError(e instanceof Error ? e.message : "保存失败")
    } finally { setBusy(false) }
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col" data-testid="sub-bundle-panel">
      <div className="mb-2 flex flex-wrap items-center gap-1.5" data-testid="sub-bundle-toolbar">
        <span className="text-xs font-semibold text-foreground">规则集合（整包）</span>
        <span className="text-[10px] text-muted-foreground">{bundle?.count ?? 0} 条 · 一个大文档，不是单条规则</span>
        {(["json", "yaml"] as const).map((k) => (
          <button key={k} type="button" disabled={busy}
            className={`rounded-full border px-2.5 py-1 text-[11px] ${fmt === k ? "bg-primary text-primary-foreground" : "border-border text-muted-foreground"}`}
            onClick={() => { if (fmt !== k) void switchTo(k) }} data-testid={`sub-bundle-fmt-${k}`}>
            {k.toUpperCase()}
          </button>
        ))}
        <Button size="xs" variant="outline" disabled={busy} onClick={() => void copyAll()} data-testid="sub-bundle-copy"><Copy className="h-3 w-3" /> 复制全部</Button>
        <Button size="xs" variant="outline" disabled={busy} onClick={exportAll} data-testid="sub-bundle-export"><Download className="h-3 w-3" /> 导出整包</Button>
        <Button size="xs" variant="outline" disabled={busy} onClick={() => void load()} data-testid="sub-bundle-reload"><RefreshCw className="h-3 w-3" /> 重新载入</Button>
        <Button size="sm" disabled={busy} onClick={() => void saveAll()} data-testid="sub-bundle-save"><Save className="mr-1 h-3 w-3" /> 保存整包</Button>
      </div>

      {error ? <p className="mb-2 text-xs text-destructive" data-testid="sub-bundle-error">{error}</p> : null}
      {msg && !error ? <p className="mb-2 text-xs text-emerald-500" data-testid="sub-bundle-msg">{msg}</p> : null}

      <label className="mb-1 block text-[11px] text-muted-foreground">
        整包 {fmt.toUpperCase()} 文档（可直接编辑；点另一格式 = 把当前内容转成该格式）
      </label>
      <textarea className="min-h-[220px] w-full flex-1 resize-none rounded border border-border bg-background/50 p-2 font-mono text-[11px] text-foreground"
        value={text} onChange={(e) => setText(e.target.value)} spellCheck={false} data-testid="sub-bundle-text" />
      <p className="mt-2 text-[10px] leading-relaxed text-amber-600 dark:text-amber-400">
        这是该订阅解析出的规则快照。保存会立即重新适配生效；但点「重新解析」或订阅到期自动更新时，会按订阅源地址重新拉取并覆盖这里的编辑。要永久改规则请改订阅源。
      </p>
    </div>
  )
}

export function SubscriptionBundleDrawer({ subId, subName, onClose }: { subId: string; subName: string; onClose: () => void }) {
  return (
    <div className="fixed inset-0 z-[60] flex justify-end bg-black/40" onClick={onClose} data-testid="sub-bundle-drawer">
      <div className="flex h-full w-full max-w-[820px] flex-col border-l border-border bg-card p-4 shadow-xl" onClick={(e) => e.stopPropagation()}>
        <div className="mb-3 flex items-center gap-2">
          <span className="text-sm font-semibold text-foreground">规则集合（整包）· {subName || subId}</span>
          <Button size="icon-xs" variant="ghost" className="ml-auto" onClick={onClose} data-testid="sub-bundle-close"><X className="h-3.5 w-3.5" /></Button>
        </div>
        <SubscriptionBundlePanel subId={subId} subName={subName} />
      </div>
    </div>
  )
}
