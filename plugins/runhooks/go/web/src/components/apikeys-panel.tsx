import { apiURL } from "@/lib/api"
import { useCallback, useEffect, useState } from "react"
import { Copy, KeyRound, Plus, Trash2 } from "lucide-react"

import { Button } from "@/components/ui/button"

// [apikey v1.1.49.9] 运维工具箱「API 密钥」: 生成/列出/吊销引擎 API Key。
// 明文只在创建响应里出现一次(token), 落盘只有 sha256 哈希; key 管理
// 走固件会话(同源代理)或本机访问, 带 key 的请求会被服务端 403 拒绝。
type ApiKeyEntry = {
  id: string
  name: string
  created_at?: string
  last_used_at?: string | null
  revoked_at?: string | null
}

export function ApiKeysPanel() {
  const [keys, setKeys] = useState<ApiKeyEntry[]>([])
  const [name, setName] = useState("")
  const [token, setToken] = useState<string | null>(null)
  const [copied, setCopied] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [msg, setMsg] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  const load = useCallback(async () => {
    try {
      const res = await fetch(apiURL("/api/auth/keys"))
      if (!res.ok) {
        setError(`HTTP ${res.status}`)
        return
      }
      const data = (await res.json()) as { keys?: ApiKeyEntry[] }
      setKeys(data.keys ?? [])
      setError(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : "加载失败")
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  async function create() {
    setBusy(true)
    setMsg(null)
    setError(null)
    try {
      const res = await fetch(apiURL("/api/auth/keys"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name }),
      })
      if (!res.ok) {
        setError(await res.text())
        return
      }
      const data = (await res.json()) as { token?: string }
      setToken(data.token ?? "")
      setCopied(false)
      await load()
    } catch (e) {
      setError(e instanceof Error ? e.message : "生成失败")
    } finally {
      setBusy(false)
    }
  }

  async function revoke(id: string) {
    setBusy(true)
    setMsg(null)
    try {
      const res = await fetch(apiURL(`/api/auth/keys/${id}`), { method: "DELETE" })
      if (!res.ok && res.status !== 204) {
        setError(await res.text())
        return
      }
      setError(null)
      setMsg("已吊销")
      await load()
    } catch (e) {
      setError(e instanceof Error ? e.message : "吊销失败")
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="flex h-full min-h-0 flex-col bg-card/30" data-testid="apikeys-panel">
      <header className="flex h-9 items-center gap-2 border-b border-border/80 px-3">
        <KeyRound className="h-3.5 w-3.5 text-amber-300" />
        <span className="panel-title">API 密钥</span>
        <span className="ml-auto text-[11px] text-muted-foreground">
          供 MCP / REST 经 LAN 访问：请求头 Authorization: Bearer &lt;key&gt; 或 X-API-Key
        </span>
      </header>

      {token ? (
        <div className="mx-3 mt-3 rounded-lg border border-amber-500/40 bg-amber-500/10 p-3" data-testid="apikey-token-box">
          <p className="text-xs font-medium text-foreground">新密钥（只显示这一次，请立即复制保存）：</p>
          <div className="mt-2 flex items-center gap-2">
            <code className="min-w-0 flex-1 truncate rounded bg-black/30 px-2 py-1 font-mono text-xs text-foreground" data-testid="apikey-token">
              {token}
            </code>
            <Button
              size="sm"
              variant="outline"
              onClick={() => {
                void navigator.clipboard?.writeText(token)
                setCopied(true)
              }}
              data-testid="apikey-copy"
            >
              <Copy className="mr-1 h-3 w-3" /> {copied ? "已复制" : "复制"}
            </Button>
          </div>
        </div>
      ) : null}

      <div className="flex items-center gap-2 px-3 py-3">
        <input
          className="nl-set-input h-8 min-w-0 flex-1"
          placeholder="密钥名称（如 hermes-mcp）"
          value={name}
          onChange={(e) => setName(e.target.value)}
          data-testid="apikey-name"
        />
        <Button size="sm" disabled={busy} onClick={() => void create()} data-testid="apikey-create">
          <Plus className="mr-1 h-3 w-3" /> 生成密钥
        </Button>
        <Button size="sm" variant="outline" disabled={busy} onClick={() => void load()}>
          刷新
        </Button>
      </div>

      {error ? <p className="px-3 pb-2 text-xs text-rose-300">{error}</p> : null}
      {msg && !error ? <p className="px-3 pb-2 text-xs text-emerald-300">{msg}</p> : null}

      <ul className="min-h-0 flex-1 space-y-2 overflow-auto px-3 pb-3">
        {keys.length === 0 ? (
          <li className="rounded-lg border border-border/70 bg-card/60 p-3 text-xs text-muted-foreground">
            还没有密钥。点击「生成密钥」创建一个，然后把明文填到 MCP 客户端 / REST 请求头里。
          </li>
        ) : null}
        {keys.map((k) => (
          <li
            key={k.id}
            className="flex items-center gap-3 rounded-lg border border-border/70 bg-card/60 p-3 shadow-sm ring-1 ring-black/20"
          >
            <KeyRound className="h-4 w-4 shrink-0 text-sky-300" />
            <div className="min-w-0 flex-1">
              <p className="text-sm font-medium text-foreground">
                {k.name}{" "}
                <span className="ml-1 font-mono text-[11px] text-muted-foreground">#{k.id}</span>
                {k.revoked_at ? (
                  <span className="ml-2 rounded bg-rose-500/20 px-1.5 py-0.5 text-[10px] text-rose-300">已吊销</span>
                ) : (
                  <span className="ml-2 rounded bg-emerald-500/20 px-1.5 py-0.5 text-[10px] text-emerald-300">生效中</span>
                )}
              </p>
              <p className="mt-0.5 text-[11px] text-muted-foreground">
                创建 {k.created_at ? new Date(k.created_at).toLocaleString() : "—"}
                {" · "}最近使用 {k.last_used_at ? new Date(k.last_used_at).toLocaleString() : "从未"}
              </p>
            </div>
            {!k.revoked_at ? (
              <Button size="sm" variant="ghost" disabled={busy} onClick={() => void revoke(k.id)} data-testid={`apikey-revoke-${k.id}`}>
                <Trash2 className="h-3.5 w-3.5" /> 吊销
              </Button>
            ) : null}
          </li>
        ))}
      </ul>
    </div>
  )
}
