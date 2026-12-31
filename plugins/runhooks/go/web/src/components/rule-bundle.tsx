import { useCallback, useEffect, useState } from "react"
import { Copy, Download, RefreshCw, Save, X } from "lucide-react"
import { Button } from "@/components/ui/button"
import { apiURL } from "@/lib/api"

// [v1.7.2.0] 规则集合整包视图: 把整个规则库作为一个 JSON/YAML 大文档,
// 支持两格式互转、复制全文、导出整包文件、编辑后导入。不是单条规则编辑。
type Bundle = { json: string; yaml: string; count: number }
type Fmt = "json" | "yaml"

export function RuleBundleDrawer({ onClose }: { onClose: () => void }) {
  const [bundle, setBundle] = useState<Bundle | null>(null)
  const [fmt, setFmt] = useState<Fmt>("json")
  const [text, setText] = useState("")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [msg, setMsg] = useState<string | null>(null)

  const load = useCallback(async () => {
    try {
      const res = await fetch(apiURL("/api/rules/bundle"))
      if (!res.ok) throw new Error(await res.text())
      const j = (await res.json()) as Bundle
      setBundle(j)
      setFmt("json")
      setText(j.json)
      setError(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : "加载规则集合失败")
    }
  }, [])
  useEffect(() => { void load() }, [load])

  async function convert(from: Fmt, content: string): Promise<Bundle> {
    const res = await fetch(apiURL("/api/rules/bundle"), {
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
    a.download = `netloom-rules.${fmt}`
    document.body.appendChild(a)
    a.click()
    a.remove()
    URL.revokeObjectURL(url)
    setMsg(`已导出 ${fmt.toUpperCase()} 整包规则集合（${bundle?.count ?? 0} 条规则）`)
  }

  async function saveAll() {
    setBusy(true); setError(null); setMsg(null)
    try {
      const res = await fetch(apiURL("/api/rules/import"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ format: fmt, text }),
      })
      if (!res.ok) throw new Error(await res.text())
      const j = (await res.json()) as { imported?: number }
      setMsg(`已导入 ${j.imported ?? 0} 条规则（按 ID 新增/替换，不会删除未列出的规则）`)
      await load()
    } catch (e) {
      setError(e instanceof Error ? e.message : "导入失败")
    } finally { setBusy(false) }
  }

  return (
    <div className="fixed inset-0 z-50 flex justify-end bg-black/40" onClick={onClose} data-testid="rule-bundle-drawer">
      <div className="flex h-full w-full max-w-[760px] flex-col border-l border-border bg-card p-4 shadow-xl" onClick={(e) => e.stopPropagation()}>
        <div className="mb-3 flex items-center gap-2">
          <span className="text-sm font-semibold text-foreground">规则集合（整包）</span>
          <span className="text-[11px] text-muted-foreground">{bundle?.count ?? 0} 条规则 · 一个大文档，不是单条规则</span>
          <Button size="icon-xs" variant="ghost" className="ml-auto" onClick={onClose} data-testid="rule-bundle-close"><X className="h-3.5 w-3.5" /></Button>
        </div>

        <div className="mb-2 flex flex-wrap items-center gap-1.5" data-testid="rule-bundle-toolbar">
          {(["json", "yaml"] as const).map((k) => (
            <button key={k} type="button" disabled={busy}
              className={`rounded-full border px-2.5 py-1 text-[11px] ${fmt === k ? "bg-primary text-primary-foreground" : "border-border text-muted-foreground"}`}
              onClick={() => { if (fmt !== k) void switchTo(k) }} data-testid={`rule-bundle-fmt-${k}`}>
              {k.toUpperCase()}
            </button>
          ))}
          <span className="text-[10px] text-muted-foreground">点另一格式 = 把当前内容转成该格式</span>
          <Button size="xs" variant="outline" disabled={busy} onClick={() => void copyAll()} data-testid="rule-bundle-copy"><Copy className="h-3 w-3" /> 复制全部</Button>
          <Button size="xs" variant="outline" disabled={busy} onClick={exportAll} data-testid="rule-bundle-export"><Download className="h-3 w-3" /> 导出整包</Button>
          <Button size="xs" variant="outline" disabled={busy} onClick={() => void load()} data-testid="rule-bundle-reload"><RefreshCw className="h-3 w-3" /> 重新载入</Button>
          <Button size="sm" disabled={busy} onClick={() => void saveAll()} data-testid="rule-bundle-save"><Save className="mr-1 h-3 w-3" /> 保存/导入</Button>
        </div>

        {error ? <p className="mb-2 text-xs text-destructive" data-testid="rule-bundle-error">{error}</p> : null}
        {msg && !error ? <p className="mb-2 text-xs text-emerald-500" data-testid="rule-bundle-msg">{msg}</p> : null}

        <label className="mb-1 block text-[11px] text-muted-foreground">
          整包 {fmt.toUpperCase()} 文档（可直接编辑；保存时按 ID 新增/替换，不会删除未列出的规则）
        </label>
        <textarea className="min-h-0 flex-1 w-full resize-none rounded border border-border bg-background/50 p-2 font-mono text-[11px] text-foreground"
          value={text} onChange={(e) => setText(e.target.value)} spellCheck={false} data-testid="rule-bundle-text" />
        <p className="mt-2 text-[10px] text-muted-foreground">
          订阅生成的规则请去「订阅」页改源；此处整包导入会拒绝 sub- 前缀的 ID。
        </p>
      </div>
    </div>
  )
}
