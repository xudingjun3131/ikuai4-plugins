import { useCallback, useEffect, useState } from "react"

import { Button } from "@/components/ui/button"
import { apiURL } from "@/lib/api"

// [egress-camo 1.7.4.3] 运维工具箱「出口伪装」: NetLoom 统一协调
// FakeHTTP(TCP 握手伪装) 与 FakeSIP(UDP SIP 伪装)，提供 5 类组合场景
// (全协议出口/仅TCP回源/仅UDP/QUIC两条腿分流/观测自检)。控制面完全复用
// NetLoom 既有 API（127.0.0.1 + /plugin_proxy/runhooks），不新增监听端口。

type CamoPreset = {
  id: string
  name: string
  desc: string
  host: string
  ipv4: string
  ipv6: string
  inbound: string
  outbound: string
  use_iptables: string
}

type CamoStatus = {
  ok: boolean
  wanIface: string
  presets: CamoPreset[]
  fakehttp: Record<string, unknown>
  fakesip: Record<string, unknown>
  fakesipConfig?: {
    enabled: boolean
    interfaces: string[]
    direction: string
    ipv4: boolean
    ipv6: boolean
    exclude_ports: number[]
  }
  quic?: Record<string, unknown>
  warnings: string[]
  exposure: string
}

type CamoCheck = {
  id: string
  name: string
  ok: boolean
  level: string
  detail: string
}

type VerifyResp = {
  ok: boolean
  checks: CamoCheck[]
  status?: CamoStatus
}

type ApplyResp = {
  ok: boolean
  mode: string
  preset: string
  steps: string[]
  warnings: string[]
  error?: string
}

const MODES: { id: string; label: string; desc: string }[] = [
  { id: "full", label: "应用全协议伪装", desc: "TCP→FakeHTTP，UDP→FakeSIP；可勾选 QUIC 分流排除 UDP/443" },
  { id: "tcp", label: "仅套用 TCP（FakeHTTP）", desc: "NetLoom 解密改写 + 回源握手伪装，停止 FakeSIP" },
  { id: "udp", label: "仅套用 UDP（FakeSIP）", desc: "只伪装 SIP，停止 FakeHTTP" },
  { id: "off", label: "关闭两者", desc: "停止 FakeHTTP 与 FakeSIP" },
]

function asRecord(v: unknown): Record<string, unknown> {
  return v && typeof v === "object" ? (v as Record<string, unknown>) : {}
}

export function CamoPanel() {
  const [status, setStatus] = useState<CamoStatus | null>(null)
  const [verify, setVerify] = useState<VerifyResp | null>(null)
  const [preset, setPreset] = useState("cn_common")
  const [quicSplit, setQuicSplit] = useState(true)
  const [autostart, setAutostart] = useState(true)
  const [excludeText, setExcludeText] = useState("443")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [msg, setMsg] = useState<string | null>(null)

  const load = useCallback(async () => {
    try {
      const res = await fetch(apiURL("/api/egress-camo"), { cache: "no-store" })
      if (!res.ok) throw new Error(`HTTP ${res.status}`)
      const d = (await res.json()) as CamoStatus
      setStatus(d)
      setError(null)
      if (d.presets?.length && !d.presets.some((p) => p.id === preset)) {
        setPreset(d.presets[0].id)
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : "加载失败")
    }
  }, [preset])

  useEffect(() => {
    void load()
  }, [load])

  function parsePorts(): number[] | null {
    const s = excludeText.trim()
    if (!s) return []
    const out: number[] = []
    for (const part of s.split(/[,，\s]+/)) {
      if (!/^\d+$/.test(part)) {
        setError(`排除端口必须是数字: ${part}`)
        return null
      }
      const n = Number(part)
      if (n < 1 || n > 65535) {
        setError(`排除端口必须在 1..65535: ${part}`)
        return null
      }
      out.push(n)
    }
    return out
  }

  async function apply(mode: string) {
    setError(null)
    setMsg(null)
    const ports = parsePorts()
    if (ports === null) return
    setBusy(true)
    try {
      const res = await fetch(apiURL("/api/egress-camo/apply"), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          mode,
          preset,
          exclude_ports: ports,
          quic_split: quicSplit,
          autostart,
        }),
      })
      const data = (await res.json()) as ApplyResp
      if (!res.ok || !data.ok) {
        setError(data.error || `HTTP ${res.status}`)
      } else {
        const steps = (data.steps || []).join("；")
        const warn = (data.warnings || []).join("；")
        setMsg(`已执行 ${data.mode}（预设 ${data.preset}）${steps ? "：" + steps : ""}${warn ? " ⚠ " + warn : ""}`)
        setVerify(null)
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : "应用失败")
    } finally {
      setBusy(false)
      void load()
    }
  }

  async function runVerify() {
    setError(null)
    setBusy(true)
    try {
      const res = await fetch(apiURL("/api/egress-camo/verify"), { method: "POST" })
      if (!res.ok) throw new Error(`HTTP ${res.status}`)
      const d = (await res.json()) as VerifyResp
      setVerify(d)
      if (d.status) setStatus(d.status)
    } catch (e) {
      setError(e instanceof Error ? e.message : "自检失败")
    } finally {
      setBusy(false)
    }
  }

  const fh = asRecord(status?.fakehttp)
  const fs = asRecord(status?.fakesip)
  const fsDetail = asRecord(fs.detail)

  return (
    <div className="nl-camo flex h-full min-h-0 flex-col rounded-xl border border-border/70 bg-card/60 shadow-sm" data-testid="camo-panel">
      <header className="flex flex-wrap items-center gap-2 border-b border-border/60 px-3 py-2">
        <strong className="text-sm text-foreground">出口伪装联动</strong>
        <span className="text-[11px] text-muted-foreground">
          NetLoom 统一协调 FakeHTTP(TCP) + FakeSIP(UDP) + QUIC 分流；零新增监听端口，不影响 WAN 口与 NAT
        </span>
        <span className="ml-auto flex items-center gap-2">
          <Button size="sm" variant="outline" disabled={busy} onClick={() => void load()} data-testid="camo-refresh">
            刷新状态
          </Button>
          <Button size="sm" disabled={busy} onClick={() => void runVerify()} data-testid="camo-verify">
            观测自检
          </Button>
        </span>
      </header>

      <div className="flex flex-wrap items-center gap-2 border-b border-border/40 px-3 py-2 text-xs">
        <span className="text-muted-foreground">WAN 接口</span>
        <code className="rounded bg-black/30 px-1.5 py-0.5 font-mono" data-testid="camo-wan">
          {status?.wanIface || "（未解析到）"}
        </code>
        <span className="ml-3 text-muted-foreground">预设</span>
        <select
          className="nl-set-input h-8 min-w-[200px]"
          value={preset}
          onChange={(e) => setPreset(e.target.value)}
          data-testid="camo-preset"
        >
          {(status?.presets || []).map((p) => (
            <option key={p.id} value={p.id}>
              {p.name} · {p.host}
            </option>
          ))}
        </select>
        <label className="flex items-center gap-1">
          <input type="checkbox" checked={quicSplit} onChange={(e) => setQuicSplit(e.target.checked)} />
          QUIC 分流（UDP/443 给 NetLoom 降级，FakeSIP 排除）
        </label>
        <label className="flex items-center gap-1">
          <input type="checkbox" checked={autostart} onChange={(e) => setAutostart(e.target.checked)} />
          同步开机自启
        </label>
        <span className="text-muted-foreground">额外排除端口</span>
        <input
          className="nl-set-input h-8 w-24"
          value={excludeText}
          onChange={(e) => setExcludeText(e.target.value)}
          placeholder="443"
          data-testid="camo-exclude"
        />
      </div>

      <div className="flex flex-wrap gap-2 px-3 py-2">
        {MODES.map((m) => (
          <Button
            key={m.id}
            size="sm"
            variant={m.id === "off" ? "outline" : "default"}
            disabled={busy}
            title={m.desc}
            onClick={() => void apply(m.id)}
            data-testid={`camo-apply-${m.id}`}
          >
            {m.label}
          </Button>
        ))}
      </div>

      {error ? <p className="px-3 pb-2 text-xs text-rose-300" data-testid="camo-error">{error}</p> : null}
      {msg && !error ? <p className="px-3 pb-2 text-xs text-emerald-300" data-testid="camo-msg">{msg}</p> : null}
      {(status?.warnings || []).length > 0 ? (
        <ul className="px-3 pb-2 text-[11px] text-amber-300" data-testid="camo-warnings">
          {(status?.warnings || []).map((w, i) => (
            <li key={i}>⚠ {w}</li>
          ))}
        </ul>
      ) : null}

      <div className="min-h-0 flex-1 overflow-auto px-3 pb-3">
        <div className="grid gap-2 md:grid-cols-2">
          <div className="rounded-lg border border-border/70 bg-card/50 p-3 text-xs">
            <p className="mb-1 font-medium text-foreground">
              FakeHTTP（TCP）
              <span className={`ml-2 rounded px-1.5 py-0.5 text-[10px] ${Number(fh.status) === 1 ? "bg-emerald-500/20 text-emerald-300" : "bg-rose-500/20 text-rose-300"}`}>
                {Number(fh.status) === 1 ? "运行中" : "未运行"}
              </span>
            </p>
            <p className="text-muted-foreground">
              host={String(fh.host ?? "-")} · iface={String(fh.iface ?? "（跟随默认路由）")} · pid={String(fh.pid ?? "-")}
            </p>
            <p className="text-muted-foreground">
              IPv4={String(fh.ipv4 ?? "-")} · IPv6={String(fh.ipv6 ?? "-")} · 入站={String(fh.inbound ?? "-")} · 出站={String(fh.outbound ?? "-")}
            </p>
            <pre className="mt-1 max-h-28 overflow-auto whitespace-pre-wrap break-all rounded bg-black/30 p-2 font-mono text-[11px] text-muted-foreground">
              {String(fh.rules ?? "（无 nft 规则）").slice(0, 600)}
            </pre>
          </div>
          <div className="rounded-lg border border-border/70 bg-card/50 p-3 text-xs">
            <p className="mb-1 font-medium text-foreground">
              FakeSIP（UDP）
              <span className={`ml-2 rounded px-1.5 py-0.5 text-[10px] ${Number(fs.status) === 1 ? "bg-emerald-500/20 text-emerald-300" : "bg-rose-500/20 text-rose-300"}`}>
                {Number(fs.status) === 1 ? "运行中" : "未运行"}
              </span>
            </p>
            <p className="text-muted-foreground">
              version={String(fs.version ?? "-")} · pid={String(fs.pid ?? "-")} · enabled={String(fsDetail.enabled ?? "-")}
            </p>
            <p className="text-muted-foreground">
              injected={String(fsDetail.injected ?? 0)} · udp_packets={String(fsDetail.udp_packets ?? 0)} · flows={String(fsDetail.flows ?? 0)}
            </p>
            {status?.fakesipConfig ? (
              <p className="mt-1 text-muted-foreground">
                config: ifaces={JSON.stringify(status.fakesipConfig.interfaces)} · dir={status.fakesipConfig.direction} · exclude_ports={JSON.stringify(status.fakesipConfig.exclude_ports || [])}
              </p>
            ) : null}
          </div>
        </div>

        {verify ? (
          <div className="mt-3 rounded-lg border border-border/70 bg-card/50 p-3" data-testid="camo-verify-result">
            <p className="mb-2 text-xs font-medium text-foreground">
              观测自检：
              <span className={verify.ok ? "text-emerald-300" : "text-rose-300"}>
                {verify.ok ? "全部必检项通过" : "存在未通过项"}
              </span>
            </p>
            <table className="w-full text-left text-[11px]">
              <thead className="text-muted-foreground">
                <tr>
                  <th className="py-1 pr-2">检查项</th>
                  <th className="py-1 pr-2">级别</th>
                  <th className="py-1 pr-2">结果</th>
                  <th className="py-1">详情</th>
                </tr>
              </thead>
              <tbody>
                {verify.checks.map((c) => (
                  <tr key={c.id} className="border-t border-border/40 align-top">
                    <td className="py-1 pr-2 font-mono">{c.id}<br /><span className="text-muted-foreground">{c.name}</span></td>
                    <td className="py-1 pr-2 text-muted-foreground">{c.level}</td>
                    <td className={`py-1 pr-2 ${c.ok ? "text-emerald-300" : "text-rose-300"}`}>{c.ok ? "PASS" : "FAIL"}</td>
                    <td className="py-1 break-all text-muted-foreground">{c.detail}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : null}

        <p className="mt-3 text-[11px] text-muted-foreground" data-testid="camo-exposure">
          {status?.exposure || "本联动不新增监听端口：控制面复用 NetLoom 既有 API，插件控制走本机函数与回环接口。"}
        </p>
      </div>
    </div>
  )
}
