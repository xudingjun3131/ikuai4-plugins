import { apiURL } from "@/lib/api"
import { useCallback, useEffect, useMemo, useState, type Dispatch, type SetStateAction } from "react"
import { AlertTriangle, Check, Eye, Pencil, Plus, RefreshCw, Save, Trash2, X } from "lucide-react"

import { Button } from "@/components/ui/button"
import { requestSettings, settingsAction, type SettingsSnapshot } from "@/lib/parent-bridge"

// [IA v1.7] 需求组: 一个组 = 从规则库选的公共规则(只读, 去规则库改) +
// 本组自定义规则/脚本(可在组内新增与修改) + 设备(IP 可勾选也可手填) + 域名范围。
// 勾选多个组即共同决定抓包分析范围; 组内解析/运行报错在卡片上红字直显。

type Issue = { source: string; ref: string; message: string }
type Device = { ip: string; mac: string; name: string }
type Group = {
  id: string
  name: string
  enabled: boolean
  rule_ids: string[]
  scripts: string[]
  custom_rule_ids?: string[]   // 本组自己新增的规则(显式归属, 不靠 ID 前缀)
  custom_scripts?: string[]    // 本组自己新增的脚本(显式归属)
  devices: Device[]
  domain_mode: string
  domains: string[]
  capture_mode?: "proxy_record" | "proxy_only" | "off"
  errors?: Issue[]
}
type Rule = {
  id: string
  enabled: boolean
  type: string
  description?: string
  match?: { host?: string; path?: string }
  body_replace?: { phase?: string; from: string; to: string }
}
type Effective = {
  enabled: boolean
  devices: Device[]
  rule_ids: string[]
  subscription_ids: string[]
  domain_mode: string
  domains: string[]
}
type Sub = { id: string; name: string }

// subNameOf 从 sub- 前缀的规则 ID / 脚本名反推订阅 ID 并映射订阅名称。
// 形如 sub-47976438-1.js / sub-47976438-0 → 订阅 ID sub-47976438。
function subIDOf(id: string): string | null {
  const m = id.match(/^sub-(sub-\d+)/)
  return m ? m[1] : null
}
type Draft = {
  name: string
  rule_ids: string[]
  scripts: string[]
  custom_rule_ids: string[]
  custom_scripts: string[]
  devices: Device[]
  domain_mode: "all" | "only"
  domains: string
  capture_mode: "proxy_record" | "proxy_only" | "off"
}
type CustomEdit =
  | { kind: "rule"; id?: string; json: string; descr: string }
  // [v1.7.2.30] origName: 编辑已有脚本时的原文件名(新增时为空) ——
  // 用来判断是「新增」还是「改名」, 以及改名时继承原条目的勾选状态。
  | { kind: "script"; name: string; content: string; origName?: string }
  | null

const EMPTY_DRAFT: Draft = { name: "", rule_ids: [], scripts: [], custom_rule_ids: [], custom_scripts: [], devices: [], domain_mode: "only", domains: "", capture_mode: "proxy_record" }

// [v1.7.2.32] 需求组 Git 仓库同步: 一个需求组一个顶层文件夹, 文件夹名=需求组名,
// group.json 为组配置, 文件夹内 *.js 为该组绑定脚本。密钥只写不读(服务端不回传)。
type GitSyncResult = {
  commit?: string
  branch?: string
  synced_at: number
  groups_added: string[]
  groups_updated: string[]
  groups_removed: string[]
  scripts_written: string[]
  scripts_removed: string[]
  rules_upserted?: string[]
  rules_removed?: string[]
  warnings: string[]
}
type GitSyncConfig = {
  url: string
  branch: string
  auth_type: string
  username: string
  has_password: boolean
  has_private_key: boolean
  has_passphrase: boolean
  last_sync_at: number
  last_status: string
  last_error?: string
  last_result?: GitSyncResult
}
type GitSyncForm = {
  url: string
  branch: string
  auth_type: string
  username: string
  password: string
  private_key: string
  passphrase: string
}
const EMPTY_SYNC_FORM: GitSyncForm = { url: "", branch: "main", auth_type: "none", username: "", password: "", private_key: "", passphrase: "" }

function SyncResultSummary({ r }: { r: GitSyncResult }) {
  const row = (label: string, list: string[]) => list?.length ? (
    <div className="mt-1 flex flex-wrap items-start gap-1">
      <span className="text-muted-foreground">{label} {list.length}:</span>
      {list.map((x) => <span key={x} className="rounded bg-primary/10 px-1 font-mono text-[10px] text-foreground">{x}</span>)}
    </div>
  ) : null
  const total = r.groups_added.length + r.groups_updated.length + r.groups_removed.length + r.scripts_written.length + r.scripts_removed.length + (r.rules_upserted?.length ?? 0) + (r.rules_removed?.length ?? 0)
  return (
    <div className="mt-1 text-[10px] text-muted-foreground" data-testid="groups-git-sync-result">
      {total === 0 ? <div>仓库内容与本地一致，无变更</div> : null}
      {row("新增需求组", r.groups_added)}
      {row("更新需求组", r.groups_updated)}
      {row("删除需求组", r.groups_removed)}
      {row("写入脚本", r.scripts_written)}
      {row("移除脚本", r.scripts_removed)}
      {row("导入规则", r.rules_upserted ?? [])}
      {row("移除规则", r.rules_removed ?? [])}
      {r.warnings?.length ? (
        <div className="mt-1">
          <span className="text-amber-600 dark:text-amber-400">提示 {r.warnings.length}:</span>
          <ul className="mt-0.5 list-disc space-y-0.5 pl-4 text-[10px] text-amber-700 dark:text-amber-300">
            {r.warnings.map((w, i) => <li key={i} className="break-all">{w}</li>)}
          </ul>
        </div>
      ) : null}
    </div>
  )
}

const SOURCE_LABEL: Record<string, string> = {
  config: "配置", rule: "规则", script: "脚本", runtime: "运行", subscription: "订阅",
}
const SOURCE_FIX: Record<string, string> = {
  config: "在本组补齐条件", rule: "去「规则库」检查或重新选择",
  script: "去「规则库」检查脚本", runtime: "看脚本报错内容修正 JS 后重跑",
  subscription: "去「订阅」页重新解析 / 改订阅地址",
}

function ruleSummary(r: Rule): string {
  if (r.description?.trim()) return r.description.trim()
  const where = [r.match?.host, r.match?.path].filter(Boolean).join(" · ") || "全部流量"
  if (r.type === "body_replace") return `${where}：${r.body_replace?.from ?? ""} → ${r.body_replace?.to ?? ""}`
  return `${r.type} · ${where}`
}

function deviceKey(d: Device): string { return `${d.ip}|${d.mac}|${d.name}` }
function toggleIn(list: string[], v: string): string[] {
  return list.includes(v) ? list.filter((x) => x !== v) : [...list, v]
}
function customPrefix(groupId: string): string {
  return `grp-${groupId.replace(/^grp-/, "")}-`
}

// [v1.7.2.30] 本组自定义条目的「归属口径」: 显式登记(custom_rule_ids/custom_scripts)
// ∪ 旧版仅靠 grp- 前缀登记在 rule_ids/scripts 里的条目(兼容老数据)。
// 归属与「勾选生效」是两件事: 取消勾选只是把条目移出本组 rule_ids/scripts,
// 归属仍在 —— 条目不会从③列表里消失, 之后还能再勾回来。
function ownCustomEntries(g: {
  id: string
  rule_ids?: string[]
  scripts?: string[]
  custom_rule_ids?: string[]
  custom_scripts?: string[]
}): { rules: string[]; scripts: string[] } {
  const prefix = customPrefix(g.id)
  const rules = new Set<string>(g.custom_rule_ids ?? [])
  for (const id of g.rule_ids ?? []) if (id.startsWith(prefix)) rules.add(id)
  const scripts = new Set<string>(g.custom_scripts ?? [])
  for (const n of g.scripts ?? []) if (n.startsWith(prefix)) scripts.add(n)
  return { rules: [...rules], scripts: [...scripts] }
}

// [v1.7.1] 需求组的设备候选不能只看「已选抓包设备」(capture.KnownDevices 只有
// 已勾选的那几台)。完整的在线设备(DHCP 租约 + ARP 表)在插件外壳页, 经
// settings postMessage 快照推过来 —— 与「观测设备」设置页用的是同一份数据。
function useLanDevices(): Device[] {
  const [list, setList] = useState<Device[]>([])
  useEffect(() => {
    const onMessage = (e: MessageEvent): void => {
      if (e.source !== window.parent) return
      const d = e.data as Record<string, unknown> | null
      if (!d || d.__netloom !== 1 || d.type !== "settings") return
      const snap = d.settings as SettingsSnapshot | undefined
      if (!snap || !Array.isArray(snap.lanDevices)) return
      const seen = new Set<string>()
      const out: Device[] = []
      for (const x of snap.lanDevices) {
        const ip = x.ip_addr ?? x.ip ?? ""
        const mac = x.mac ?? x.mac_addr ?? ""
        const name = x.hostname ?? x.termname ?? x.name ?? ""
        const key = `${ip}|${mac}`
        if ((!ip && !mac) || seen.has(key)) continue
        seen.add(key)
        out.push({ ip, mac, name })
      }
      setList(out)
    }
    window.addEventListener("message", onMessage)
    requestSettings()
    return () => window.removeEventListener("message", onMessage)
  }, [])
  return list
}

function mergeDevices(a: Device[], b: Device[]): Device[] {
  const seen = new Set<string>()
  const out: Device[] = []
  for (const d of [...a, ...b]) {
    const k = deviceKey(d)
    if (seen.has(k)) continue
    seen.add(k)
    out.push(d)
  }
  return out
}

export function GroupsPanel() {
  const [groups, setGroups] = useState<Group[]>([])
  const [effective, setEffective] = useState<Effective | null>(null)
  const [knownDevices, setKnownDevices] = useState<Device[]>([])
  const [rules, setRules] = useState<Rule[]>([])
  const [scripts, setScripts] = useState<string[]>([])
  const [subs, setSubs] = useState<Sub[]>([])
  // groupSubNames 返回某需求组引用的全部订阅的名称(去重), 供卡片与编辑表单显示。
  const groupSubNames = (g: Group): string[] => {
    const ids = new Set<string>()
    for (const r of g.rule_ids ?? []) { const sid = subIDOf(r); if (sid) ids.add(sid) }
    for (const s of g.scripts ?? []) { const sid = subIDOf(s); if (sid) ids.add(sid) }
    return [...ids].map((sid) => subs.find((s) => s.id === sid)?.name ?? sid)
  }
  const [editing, setEditing] = useState<string | null>(null)
  const [draft, setDraft] = useState<Draft>(EMPTY_DRAFT)
  const [ruleSearch, setRuleSearch] = useState("")
  const [deviceInput, setDeviceInput] = useState("")
  const [customEdit, setCustomEdit] = useState<CustomEdit>(null)
  const [error, setError] = useState<string | null>(null)
  const [msg, setMsg] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const lanDevices = useLanDevices()

  const load = useCallback(async () => {
    try {
      const res = await fetch(apiURL("/api/groups"))
      if (!res.ok) { setError(await res.text()); return }
      const j = (await res.json()) as { groups?: Group[]; effective?: Effective; known_devices?: Device[] }
      setGroups(j.groups ?? [])
      setEffective(j.effective ?? null)
      setKnownDevices(j.known_devices ?? [])
      setError(null)
    } catch (e) { setError(e instanceof Error ? e.message : "加载需求组失败") }
  }, [])

  const loadRefs = useCallback(async () => {
    try {
      const [rr, ss, sb] = await Promise.all([fetch(apiURL("/api/rules")), fetch(apiURL("/api/scripts")), fetch(apiURL("/api/subscriptions"))])
      if (rr.ok) setRules(((await rr.json()) as { rules?: Rule[] }).rules ?? [])
      if (ss.ok) setScripts(((await ss.json()) as { scripts?: string[] }).scripts ?? [])
      if (sb.ok) setSubs(((await sb.json()) as { subs?: Sub[] }).subs ?? [])
    } catch { /* 非致命 */ }
  }, [])

  // [v1.7.2.36] 规则库分离: /api/rules 默认只返回公共规则; 编辑某需求组时另取
  // 该组自定义规则(?group=<gid>), 组外自定义规则一律不可见。
  const [groupRules, setGroupRules] = useState<Rule[]>([])
  const refreshGroupRules = useCallback(async (gid: string | null) => {
    if (!gid) { setGroupRules([]); return }
    try {
      const res = await fetch(apiURL(`/api/rules?group=${encodeURIComponent(gid)}`))
      if (!res.ok) { setGroupRules([]); return }
      setGroupRules(((await res.json()) as { rules?: Rule[] }).rules ?? [])
    } catch { setGroupRules([]) }
  }, [])

  useEffect(() => { void load(); void loadRefs() }, [load, loadRefs])

  // ---- Git 仓库同步 ----
  const [syncOpen, setSyncOpen] = useState(false)
  const [syncCfg, setSyncCfg] = useState<GitSyncConfig | null>(null)
  const [syncForm, setSyncForm] = useState<GitSyncForm>(EMPTY_SYNC_FORM)
  const [syncBusy, setSyncBusy] = useState(false)
  const [syncError, setSyncError] = useState<string | null>(null)
  const [syncMsg, setSyncMsg] = useState<string | null>(null)

  const applySyncCfg = useCallback((cfg: GitSyncConfig) => {
    setSyncCfg(cfg)
    // 密钥字段服务端不回传: 这里始终清空, 留空保存 = 保持已存密钥不变
    setSyncForm({
      url: cfg.url ?? "",
      branch: cfg.branch || "main",
      auth_type: cfg.auth_type || "none",
      username: cfg.username ?? "",
      password: "",
      private_key: "",
      passphrase: "",
    })
  }, [])

  const loadSyncCfg = useCallback(async () => {
    try {
      const res = await fetch(apiURL("/api/groups/git-sync"))
      if (!res.ok) return
      const j = (await res.json()) as { config?: GitSyncConfig }
      if (j.config) applySyncCfg(j.config)
    } catch { /* 非致命 */ }
  }, [applySyncCfg])

  function openSync() {
    setSyncOpen(true); setSyncError(null); setSyncMsg(null)
    void loadSyncCfg()
  }

  async function putSyncForm(): Promise<GitSyncConfig | null> {
    const res = await fetch(apiURL("/api/groups/git-sync"), {
      method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify(syncForm),
    })
    if (!res.ok) { setSyncError(await res.text()); return null }
    const j = (await res.json()) as { config?: GitSyncConfig }
    if (j.config) applySyncCfg(j.config)
    return j.config ?? null
  }

  async function saveSync() {
    setSyncBusy(true); setSyncError(null); setSyncMsg(null)
    try {
      const cfg = await putSyncForm()
      if (cfg) setSyncMsg("Git 同步配置已保存")
    } catch (e) { setSyncError(e instanceof Error ? e.message : "保存失败") }
    finally { setSyncBusy(false) }
  }

  async function runSync() {
    setSyncBusy(true); setSyncError(null); setSyncMsg(null)
    try {
      const cfg = await putSyncForm()
      if (!cfg) return
      const res = await fetch(apiURL("/api/groups/git-sync/run"), { method: "POST" })
      if (!res.ok) { setSyncError(await res.text()); await loadSyncCfg(); return }
      const j = (await res.json()) as { result?: GitSyncResult; config?: GitSyncConfig }
      if (j.config) applySyncCfg(j.config)
      const r = j.result
      setSyncMsg(r
        ? `同步完成: 新增 ${r.groups_added.length} 组 / 更新 ${r.groups_updated.length} 组 / 删除 ${r.groups_removed.length} 组，写入脚本 ${r.scripts_written.length} 个 / 移除 ${r.scripts_removed.length} 个，导入规则 ${r.rules_upserted?.length ?? 0} 条 / 移除规则 ${r.rules_removed?.length ?? 0} 条`
        : "同步完成")
      await load(); await loadRefs()
    } catch (e) { setSyncError(e instanceof Error ? e.message : "同步失败") }
    finally { setSyncBusy(false) }
  }

  // 新建即落一条未勾选的空组, 这样组内自定义规则/脚本立刻有归属 ID 可用。
  async function startNew() {
    setBusy(true)
    try {
      const res = await fetch(apiURL("/api/groups"), {
        method: "POST", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name: "新需求组", enabled: false, rule_ids: [], scripts: [], devices: [], domain_mode: "only", domains: [] }),
      })
      if (!res.ok) { setError(await res.text()); return }
      const g = (await res.json()) as Group
      setDraft({ ...EMPTY_DRAFT, name: "新需求组" })
      setEditing(g.id)
      setGroupRules([])
      setError(null); setMsg(null)
      await load()
    } catch (e) { setError(e instanceof Error ? e.message : "创建失败") }
    finally { setBusy(false) }
  }

  function startEdit(g: Group) {
    setDraft({
      name: g.name,
      rule_ids: [...(g.rule_ids ?? [])],
      scripts: [...(g.scripts ?? [])],
      custom_rule_ids: [...(g.custom_rule_ids ?? [])],
      custom_scripts: [...(g.custom_scripts ?? [])],
      devices: (g.devices ?? []).map((d) => ({ ...d })),
      domain_mode: g.domain_mode === "only" ? "only" : "all",
      domains: (g.domains ?? []).join("\n"),
      capture_mode: g.capture_mode === "proxy_only" || g.capture_mode === "off" ? g.capture_mode : "proxy_record",
    })
    setEditing(g.id)
    setError(null); setMsg(null)
    void refreshGroupRules(g.id)
  }

  async function cancelEdit() {
    if (editing) {
      const g = groups.find((x) => x.id === editing)
      // 未改动的空组直接回收, 不留下垃圾
      if (g && g.name === "新需求组" && !(g.rule_ids?.length) && !(g.scripts?.length)) {
        await fetch(apiURL(`/api/groups/${editing}`), { method: "DELETE" })
        await load()
      }
    }
    setEditing(null)
    setCustomEdit(null)
  }

  async function save() {
    if (!editing || !draft.name.trim()) { setError("请填写需求组名称"); return }
    const body: Group = {
      id: editing, name: draft.name.trim(), enabled: true,
      rule_ids: draft.rule_ids, scripts: draft.scripts,
      custom_rule_ids: draft.custom_rule_ids, custom_scripts: draft.custom_scripts,
      devices: draft.devices,
      domain_mode: draft.domain_mode,
      domains: draft.domains.split(/[\n,，]+/).map((s) => s.trim()).filter(Boolean),
      capture_mode: draft.capture_mode,
    }
    setBusy(true); setError(null)
    try {
      const res = await fetch(apiURL(`/api/groups/${editing}`), {
        method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body),
      })
      if (!res.ok) { setError(await res.text()); return }
      setMsg("需求组已保存并勾选")
      setEditing(null); setCustomEdit(null)
      await load()
    } catch (e) { setError(e instanceof Error ? e.message : "保存失败") }
    finally { setBusy(false) }
  }

  async function toggle(g: Group) {
    setBusy(true)
    try {
      const res = await fetch(apiURL(`/api/groups/${g.id}`), {
        method: "PUT", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ ...g, enabled: !g.enabled }),
      })
      if (!res.ok) { setError(await res.text()); return }
      await load()
    } catch (e) { setError(e instanceof Error ? e.message : "操作失败") }
    finally { setBusy(false) }
  }

  async function remove(g: Group) {
    setBusy(true)
    try {
      const res = await fetch(apiURL(`/api/groups/${g.id}`), { method: "DELETE" })
      if (!res.ok) { setError(await res.text()); return }
      if (editing === g.id) setEditing(null)
      await load()
    } catch (e) { setError(e instanceof Error ? e.message : "删除失败") }
    finally { setBusy(false) }
  }

  // ---- 组内自定义规则 / 脚本 ----
  function openCustomRule(r?: Rule) {
    const id = editing ? `${customPrefix(editing)}r${Date.now().toString(36)}` : ""
    setCustomEdit({
      kind: "rule", id: r?.id,
      descr: r?.description ?? "",
      json: r ? JSON.stringify(r, null, 2) : JSON.stringify({
        id, enabled: false, type: "body_replace", description: "",
        match: {}, body_replace: { phase: "response", from: "", to: "", regex: true },
      }, null, 2),
    })
  }

  function openCustomScript(name?: string) {
    const defaultName = editing ? `${customPrefix(editing)}s${Date.now().toString(36)}.js` : ""
    if (!name) {
      setCustomEdit({ kind: "script", name: defaultName, content: "// 描述：本需求组专用脚本\n" })
      return
    }
    // [v1.7.2.30] 记下原文件名: 保存时才知道是「编辑」还是「改名」。
    setCustomEdit({ kind: "script", name, content: "", origName: name })
    void fetch(apiURL(`/api/scripts/${encodeURIComponent(name)}?group=${encodeURIComponent(editing ?? "")}`))
      .then((r) => (r.ok ? r.json() : null))
      .then((j: { content?: string } | null) => {
        if (j && typeof j.content === "string") {
          setCustomEdit((cur) => cur && cur.kind === "script" ? { ...cur, content: j.content ?? "" } : cur)
        }
      })
      .catch(() => {})
  }

  async function saveCustom() {
    if (!customEdit || !editing) return
    setBusy(true); setError(null)
    try {
      let nextRuleIds = draft.rule_ids
      let nextScripts = draft.scripts
      let nextCustomRuleIds = draft.custom_rule_ids
      let nextCustomScripts = draft.custom_scripts
      if (customEdit.kind === "rule") {
        let obj: Record<string, unknown>
        try { obj = JSON.parse(customEdit.json) as Record<string, unknown> }
        catch (e) { setError(`JSON 解析失败: ${e instanceof Error ? e.message : "格式错误"}`); return }
        const isNew = !customEdit.id
        // 编辑时锁定归属身份: 不允许改 JSON 里的 id 复制出第二条规则
        if (!isNew) obj.id = customEdit.id
        const id = String(obj.id || customEdit.id || "")
        if (!id || !obj.type) { setError("自定义规则必须带 id 与 type"); return }
        obj.description = customEdit.descr.trim()
        const res = await fetch(apiURL(isNew ? "/api/rules" : `/api/rules/${encodeURIComponent(id)}`), {
          method: isNew ? "POST" : "PUT", headers: { "Content-Type": "application/json" },
          body: JSON.stringify(obj),
        })
        if (!res.ok) { setError(await res.text()); return }
        // [v1.7.2.30] 新增的条目默认勾选(加入本组即生效); 已存在的条目保持用户当前的
        // 勾选状态 —— 编辑一条已取消勾选的规则不应把它偷偷勾回来。
        nextRuleIds = isNew ? [...new Set([...draft.rule_ids, id])] : draft.rule_ids
        nextCustomRuleIds = [...new Set([...draft.custom_rule_ids, id])]
        setMsg("自定义规则已保存并加入本组")
      } else {
        const name = customEdit.name.trim()
        if (!name) { setError("请填脚本文件名"); return }
        // [v1.7.2.34] 需求组自定义脚本写入该组私有目录(不进入公共脚本库)
        const res = await fetch(apiURL("/api/scripts/import"), {
          method: "POST", headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ name, content: customEdit.content, group: editing }),
        })
        if (!res.ok) { setError(await res.text()); return }
        // [v1.7.2.30] 新增脚本默认勾选(加入本组即生效); 编辑已有脚本保持当前勾选状态;
        // 改名时旧名移出、新名继承旧名的勾选状态。
        const orig = customEdit.origName
        if (!orig) {
          nextScripts = [...new Set([...draft.scripts, name])]
          nextCustomScripts = [...new Set([...draft.custom_scripts, name])]
        } else if (orig === name) {
          nextScripts = draft.scripts
          nextCustomScripts = [...new Set([...draft.custom_scripts, name])]
        } else {
          const wasOn = draft.scripts.includes(orig)
          const rest = draft.scripts.filter((x) => x !== orig)
          nextScripts = wasOn ? [...new Set([...rest, name])] : rest
          nextCustomScripts = [...new Set([...draft.custom_scripts.filter((x) => x !== orig), name])]
        }
        setMsg("自定义脚本已保存并加入本组")
      }
      setDraft((d) => ({ ...d, rule_ids: nextRuleIds, scripts: nextScripts, custom_rule_ids: nextCustomRuleIds, custom_scripts: nextCustomScripts }))
      // 立即把新引用回写到组, 避免取消编辑后留下无归属的自定义规则/脚本。
      const g = groups.find((x) => x.id === editing)
      if (g) {
        await fetch(apiURL(`/api/groups/${editing}`), {
          method: "PUT", headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ ...g, rule_ids: nextRuleIds, scripts: nextScripts, custom_rule_ids: nextCustomRuleIds, custom_scripts: nextCustomScripts }),
        })
      }
      setCustomEdit(null)
      await loadRefs(); await load()
      if (editing) await refreshGroupRules(editing)
    } catch (e) { setError(e instanceof Error ? e.message : "保存失败") }
    finally { setBusy(false) }
  }

  async function deleteCustom(kind: "rule" | "script", id: string) {
    setBusy(true)
    try {
      const scriptURL = `/api/scripts/${encodeURIComponent(id)}?group=${encodeURIComponent(editing ?? "")}`
      const res = await fetch(apiURL(kind === "rule" ? `/api/rules/${encodeURIComponent(id)}` : scriptURL), { method: "DELETE" })
      if (!res.ok && res.status !== 204) { setError(await res.text()); return }
      const next = {
        rule_ids: draft.rule_ids.filter((x) => x !== id),
        scripts: draft.scripts.filter((x) => x !== id),
        custom_rule_ids: draft.custom_rule_ids.filter((x) => x !== id),
        custom_scripts: draft.custom_scripts.filter((x) => x !== id),
      }
      setDraft((d) => ({ ...d, ...next }))
      // 同步回写组, 避免重开编辑器后归属与引用还在
      const g = groups.find((x) => x.id === editing)
      if (g) {
        await fetch(apiURL(`/api/groups/${editing}`), {
          method: "PUT", headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ ...g, ...next }),
        })
      }
      await loadRefs(); await load()
      if (editing) await refreshGroupRules(editing)
    } catch (e) { setError(e instanceof Error ? e.message : "删除失败") }
    finally { setBusy(false) }
  }

  const visibleRules = useMemo(() => {
    const q = ruleSearch.trim().toLowerCase()
    return q ? rules.filter((r) => r.id.toLowerCase().includes(q) || ruleSummary(r).toLowerCase().includes(q)) : rules
  }, [rules, ruleSearch])

  const enabledCount = groups.filter((g) => g.enabled).length
  const totalIssues = groups.reduce((n, g) => n + (g.errors?.length ?? 0), 0)
  const deviceOptions = useMemo(() => mergeDevices(knownDevices, lanDevices), [knownDevices, lanDevices])
  // [v1.7.2.36] 编辑器可见规则 = 公共规则 + 当前编辑组的自定义规则(groupRules)
  const editingAllRules = useMemo(() => {
    const ids = new Set(rules.map((r) => r.id))
    return [...rules, ...groupRules.filter((r) => !ids.has(r.id))]
  }, [rules, groupRules])
  // 归属集合: 由各需求组显式登记的 custom_rule_ids/custom_scripts 汇总而成,
  // 并兼容旧版仅靠 grp- 前缀命名的自定义条目(迁移用)。名字不再决定来源。
  const ownedRuleIds = useMemo(() => {
    const s = new Set<string>()
    for (const g of groups) {
      for (const id of g.custom_rule_ids ?? []) s.add(id)
      for (const id of g.rule_ids ?? []) if (id.startsWith("grp-")) s.add(id)
    }
    for (const id of draft.custom_rule_ids) s.add(id)
    return s
  }, [groups, draft.custom_rule_ids])
  const ownedScriptNames = useMemo(() => {
    const s = new Set<string>()
    for (const g of groups) {
      for (const n of g.custom_scripts ?? []) s.add(n)
      for (const n of g.scripts ?? []) if (n.startsWith("grp-")) s.add(n)
    }
    for (const n of draft.custom_scripts) s.add(n)
    return s
  }, [groups, draft.custom_scripts])

  return (
    <div className="flex h-full min-h-0 flex-col" data-testid="groups-panel">
      <div className="flex flex-wrap items-center gap-2 border-b border-border/70 px-4 py-2" data-testid="groups-toolbar">
        <span className="text-xs font-semibold text-foreground">需求组</span>
        <Button size="sm" onClick={() => void startNew()} data-testid="groups-new"><Plus className="mr-1 h-3 w-3" /> 新建需求组</Button>
        <Button size="sm" variant="outline" onClick={openSync} data-testid="groups-git-sync-open"><RefreshCw className="mr-1 h-3 w-3" /> Git 仓库同步</Button>
        <span className="ml-auto text-[11px] text-muted-foreground">勾选多个组 → 条件取并集，共同决定代理分析的流量</span>
      </div>

      <div className="border-b border-border/70 bg-card/40 px-4 py-2" data-testid="groups-effective">
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[11px]">
          <span className="font-semibold text-foreground">当前生效条件</span>
          <span className="text-muted-foreground">已勾选 <b className="text-foreground">{enabledCount}</b> 个组</span>
          <span className="text-muted-foreground">规则 <b className="text-foreground">{effective?.rule_ids?.length ?? 0}</b></span>
          <span className="text-muted-foreground">设备 <b className="text-foreground">{effective?.devices?.length ?? 0}</b>（空=全部）</span>
          <span className="text-muted-foreground">域名 <b className="text-foreground">{effective?.domain_mode === "only" ? `仅 ${effective.domains?.length ?? 0} 个` : "全部"}</b></span>
          {totalIssues > 0 ? (
            <span className="flex items-center gap-1 rounded bg-destructive/15 px-1.5 py-0.5 text-destructive" data-testid="groups-issue-total"><AlertTriangle className="h-3 w-3" /> 共 {totalIssues} 处需修正</span>
          ) : <span className="flex items-center gap-1 text-emerald-500"><Check className="h-3 w-3" /> 无异常</span>}
        </div>
      </div>

      {error ? <p className="px-4 py-1 text-xs text-destructive" data-testid="groups-error">{error}</p> : null}
      {msg && !error ? <p className="px-4 text-xs text-emerald-500" data-testid="groups-msg">{msg}</p> : null}

      <div className="min-h-0 flex-1 overflow-auto px-4 pb-4 pt-2" data-testid="groups-list">
        {groups.length === 0 && editing === null ? (
          <p className="rounded-lg border border-border bg-card/60 p-3 text-xs text-muted-foreground">还没有需求组。点「新建需求组」：在一个组里选公共规则、加自定义规则与脚本、指定设备与域名范围，之后勾选多个组一起分析流量。</p>
        ) : null}

        {groups.map((g) => (
          <div key={g.id} className={`mb-3 rounded-lg border ${g.enabled ? "border-primary/50" : "border-border"} bg-card/60`} data-testid={`groups-card-${g.id}`}>
            <div className="flex flex-wrap items-center gap-2 px-3 py-2">
              <button type="button"
                className={`flex h-5 w-5 shrink-0 items-center justify-center rounded border ${g.enabled ? "border-primary bg-primary text-primary-foreground" : "border-border"}`}
                title={g.enabled ? "取消勾选" : "勾选此组参与分析"} onClick={() => void toggle(g)} data-testid={`groups-toggle-${g.id}`}>
                {g.enabled ? <Check className="h-3 w-3" /> : null}
              </button>
              <span className="text-xs font-semibold text-foreground">{g.name || g.id}</span>
              <span className="rounded bg-primary/10 px-1.5 py-0.5 text-[10px] text-primary">公共规则 {g.rule_ids?.filter((x) => !ownedRuleIds.has(x) && !x.startsWith("sub-")).length ?? 0}</span>
              <span className="rounded bg-primary/10 px-1.5 py-0.5 text-[10px] text-primary" data-testid={`groups-scripts-count-${g.id}`} title="本组已勾选脚本总数，与仓库需求组文件夹里的 *.js 一一对应">已选脚本 {g.scripts?.length ?? 0}</span>
              <span className="rounded bg-amber-500/10 px-1.5 py-0.5 text-[10px] text-amber-700 dark:text-amber-300" data-testid={`groups-subs-${g.id}`} title={groupSubNames(g).join("、")}>订阅 {groupSubNames(g).length}{groupSubNames(g).length ? `：${groupSubNames(g).join("、")}` : ""}</span>
              {/* [v1.7.2.33] 自定义规则与自定义脚本分开计数：旧版把两者相加显示成一个「自定义 N」，
                  小伴龙这类「6 条私有规则 + 2 个绑定脚本」的组会被误读成 6 个自定义脚本，与仓库 js 数对不上。 */}
              <span className="rounded bg-sky-500/10 px-1.5 py-0.5 text-[10px] text-sky-600 dark:text-sky-400"
                data-testid={`groups-custom-rules-count-${g.id}`} title="本组私有规则（规则库里归属本组的 rule_ids）">
                自定义规则 {ownCustomEntries(g).rules.length}
              </span>
              <span className="rounded bg-sky-500/10 px-1.5 py-0.5 text-[10px] text-sky-600 dark:text-sky-400"
                data-testid={`groups-custom-scripts-count-${g.id}`} title="本组私有脚本（脚本库里归属本组的 custom_scripts，与仓库里的 *.js 对应）">
                自定义脚本 {ownCustomEntries(g).scripts.length}
              </span>
              <span className="rounded bg-primary/10 px-1.5 py-0.5 text-[10px] text-primary" data-testid={`groups-devices-${g.id}`}>
                设备 {g.devices?.length ?? 0}{(g.devices?.length ?? 0) > 0 ? `：${(g.devices ?? []).map((d) => d.ip || d.mac || d.name).join("、")}` : "（空=全部）"}
              </span>
              <span className="rounded bg-primary/10 px-1.5 py-0.5 text-[10px] text-primary">域名 {g.domain_mode === "only" ? `仅 ${g.domains?.length ?? 0} 个` : "全部"}</span>
              <span className={`rounded px-1.5 py-0.5 text-[10px] ${g.capture_mode === "off" ? "bg-muted text-muted-foreground" : g.capture_mode === "proxy_only" ? "bg-amber-500/10 text-amber-700 dark:text-amber-300" : "bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"}`} data-testid={`groups-capturemode-${g.id}`}>
                {g.capture_mode === "off" ? "不代理不记录" : g.capture_mode === "proxy_only" ? "只代理不记录" : "又代理又记录"}
              </span>
              <div className="ml-auto flex items-center gap-1">
                <Button size="xs" variant="ghost" onClick={() => startEdit(g)} data-testid={`groups-edit-${g.id}`}><Pencil className="h-3 w-3" /> 编辑</Button>
                <Button size="icon-xs" variant="ghost" onClick={() => void remove(g)} data-testid={`groups-del-${g.id}`}><Trash2 className="h-3 w-3" /></Button>
              </div>
            </div>

            {(g.errors?.length ?? 0) > 0 ? (
              <div className="mx-3 mb-2 rounded border border-destructive/60 bg-destructive/10 px-2 py-2" data-testid={`groups-errors-${g.id}`}>
                <div className="mb-1 flex items-center gap-1.5 text-[11px] font-semibold text-destructive"><AlertTriangle className="h-3.5 w-3.5" /> 本组有 {g.errors?.length} 处问题，勾选后条件可能不生效 / 改写不生效</div>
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
            ) : <div className="mx-3 mb-2 flex items-center gap-1 text-[11px] text-emerald-500" data-testid={`groups-ok-${g.id}`}><Check className="h-3 w-3" /> 组内引用与运行均正常</div>}

            {editing === g.id ? (
              <div className="border-t border-border/70 p-3" data-testid={`groups-editor-${g.id}`}>
                <Editor
                  groupId={g.id} draft={draft} setDraft={setDraft}
                  rules={visibleRules} allRules={editingAllRules} scripts={scripts}
                  devices={deviceOptions} deviceInput={deviceInput} setDeviceInput={setDeviceInput}
                  ruleSearch={ruleSearch} setRuleSearch={setRuleSearch}
                  ownedRuleIds={ownedRuleIds} ownedScriptNames={ownedScriptNames}
                  subs={subs}
                  busy={busy} onSave={() => void save()} onCancel={() => void cancelEdit()}
                  onNewRule={() => openCustomRule()} onEditRule={(r) => openCustomRule(r)}
                  onDelRule={(id) => void deleteCustom("rule", id)}
                  onNewScript={() => openCustomScript()} onEditScript={(n) => openCustomScript(n)}
                  onDelScript={(n) => void deleteCustom("script", n)}
                />
              </div>
            ) : null}
          </div>
        ))}
      </div>

      {customEdit ? (
        <div className="fixed inset-0 z-40 flex justify-end bg-black/40" onClick={() => setCustomEdit(null)} data-testid="groups-custom-drawer">
          <div className="flex h-full w-full max-w-[520px] flex-col overflow-auto border-l border-border bg-card p-4 shadow-xl" onClick={(e) => e.stopPropagation()}>
            <div className="mb-3 flex items-center gap-2">
              <span className="text-sm font-semibold text-foreground">{customEdit.kind === "rule" ? (customEdit.id ? "编辑自定义规则" : "新增自定义规则") : (customEdit.name ? "编辑自定义脚本" : "新增自定义脚本")}</span>
              <Button size="icon-xs" variant="ghost" className="ml-auto" onClick={() => setCustomEdit(null)}><X className="h-3.5 w-3.5" /></Button>
            </div>
            {customEdit.kind === "rule" ? (
              <>
                <p className="mb-2 text-[11px] text-muted-foreground">这条规则归本需求组所有，可在组内或「规则库」修改；描述会显示在规则库卡片上。</p>
                <label className="mb-1 block text-[11px] text-muted-foreground">规则描述（说明这条规则做什么）</label>
                <input className="nl-set-input mb-3 h-8 w-full" placeholder="例如：把学信网学籍里的学校名改成上海大学"
                  value={customEdit.descr}
                  onChange={(e) => setCustomEdit({ ...customEdit, descr: e.target.value })} data-testid="groups-custom-rule-descr" />
                <label className="mb-1 block text-[11px] text-muted-foreground">完整规则 JSON（可改任意字段，保存时会把上面的描述写回 description）</label>
                <textarea className="h-64 w-full resize-y rounded border border-border bg-background/50 p-2 font-mono text-[11px] text-foreground" value={customEdit.json}
                  onChange={(e) => setCustomEdit({ ...customEdit, json: e.target.value })} data-testid="groups-custom-rule-json" />
              </>
            ) : (
              <>
                <label className="mb-1 block text-[11px] text-muted-foreground">文件名（.js）</label>
                <input className="nl-set-input mb-3 h-8 w-full" value={customEdit.name}
                  onChange={(e) => setCustomEdit({ ...customEdit, name: e.target.value })} data-testid="groups-custom-script-name" />
                <label className="mb-1 block text-[11px] text-muted-foreground">开头 // 描述：… 会显示在规则库卡片</label>
                <textarea className="h-72 w-full resize-y rounded border border-border bg-background/50 p-2 font-mono text-[11px] text-foreground" value={customEdit.content}
                  onChange={(e) => setCustomEdit({ ...customEdit, content: e.target.value })} data-testid="groups-custom-script-content" />
              </>
            )}
            {error ? <p className="mt-2 text-xs text-destructive">{error}</p> : null}
            <div className="mt-3 flex items-center gap-2">
              <Button size="sm" disabled={busy} onClick={() => void saveCustom()} data-testid="groups-custom-save"><Save className="mr-1 h-3 w-3" /> 保存并加入本组</Button>
              <Button size="xs" variant="ghost" onClick={() => setCustomEdit(null)}>取消</Button>
            </div>
          </div>
        </div>
      ) : null}

      {syncOpen ? (
        <div className="fixed inset-0 z-40 flex justify-end bg-black/40" onClick={() => setSyncOpen(false)} data-testid="groups-git-sync-drawer">
          <div className="flex h-full w-full max-w-[560px] flex-col overflow-auto border-l border-border bg-card p-4 shadow-xl" onClick={(e) => e.stopPropagation()}>
            <div className="mb-2 flex items-center gap-2">
              <span className="text-sm font-semibold text-foreground">需求组 Git 仓库同步</span>
              <Button size="icon-xs" variant="ghost" className="ml-auto" onClick={() => setSyncOpen(false)} data-testid="groups-git-sync-close"><X className="h-3.5 w-3.5" /></Button>
            </div>
            <p className="mb-3 text-[11px] text-muted-foreground">
              仓库根目录「一个需求组一个文件夹」：文件夹名 = 需求组名称，文件夹内 group.json 为组配置，*.js 为该组绑定脚本（逐个数一一对应）。仓库中删除的组 / 脚本，同步时会随之清理。
            </p>
            <label className="mb-1 block text-[11px] text-muted-foreground">仓库地址</label>
            <input className="nl-set-input mb-3 h-8 w-full" placeholder="https://host/org/repo.git 或 ssh://git@host:2222/org/repo.git 或 git@host:org/repo.git"
              value={syncForm.url} onChange={(e) => setSyncForm({ ...syncForm, url: e.target.value })} data-testid="groups-git-sync-url" />
            <label className="mb-1 block text-[11px] text-muted-foreground">分支</label>
            <input className="nl-set-input mb-3 h-8 w-40" placeholder="main"
              value={syncForm.branch} onChange={(e) => setSyncForm({ ...syncForm, branch: e.target.value })} data-testid="groups-git-sync-branch" />
            <div className="mb-2">
              <span className="mb-1 block text-[11px] text-muted-foreground">认证方式</span>
              <div className="flex flex-wrap items-center gap-3 text-[11px] text-foreground">
                <label className="flex items-center gap-1"><input type="radio" checked={syncForm.auth_type === "none"} onChange={() => setSyncForm({ ...syncForm, auth_type: "none" })} data-testid="groups-git-sync-auth-none" /> 无认证（公开仓库）</label>
                <label className="flex items-center gap-1"><input type="radio" checked={syncForm.auth_type === "basic"} onChange={() => setSyncForm({ ...syncForm, auth_type: "basic" })} data-testid="groups-git-sync-auth-basic" /> 用户名密码</label>
                <label className="flex items-center gap-1"><input type="radio" checked={syncForm.auth_type === "ssh"} onChange={() => setSyncForm({ ...syncForm, auth_type: "ssh" })} data-testid="groups-git-sync-auth-ssh" /> SSH 私钥</label>
              </div>
            </div>
            {syncForm.auth_type === "basic" ? (
              <div className="mb-3 space-y-2">
                <div>
                  <label className="mb-1 block text-[11px] text-muted-foreground">用户名</label>
                  <input className="nl-set-input h-8 w-full" value={syncForm.username}
                    onChange={(e) => setSyncForm({ ...syncForm, username: e.target.value })} data-testid="groups-git-sync-username" />
                </div>
                <div>
                  <label className="mb-1 block text-[11px] text-muted-foreground">密码 / 访问令牌</label>
                  <input type="password" className="nl-set-input h-8 w-full" autoComplete="new-password" placeholder={syncCfg?.has_password ? "已保存，留空不修改" : ""}
                    value={syncForm.password} onChange={(e) => setSyncForm({ ...syncForm, password: e.target.value })} data-testid="groups-git-sync-password" />
                </div>
              </div>
            ) : null}
            {syncForm.auth_type === "ssh" ? (
              <div className="mb-3 space-y-2">
                <div>
                  <label className="mb-1 block text-[11px] text-muted-foreground">SSH 用户名（可选，默认 git；地址里已带用户名时以地址为准）</label>
                  <input className="nl-set-input h-8 w-full" placeholder="git" value={syncForm.username}
                    onChange={(e) => setSyncForm({ ...syncForm, username: e.target.value })} data-testid="groups-git-sync-ssh-username" />
                </div>
                <div>
                  <label className="mb-1 block text-[11px] text-muted-foreground">私钥（PEM / OpenSSH 格式）</label>
                  <textarea className="h-28 w-full resize-y rounded border border-border bg-background/50 p-2 font-mono text-[11px] text-foreground"
                    placeholder={syncCfg?.has_private_key ? "已保存，留空不修改" : "-----BEGIN OPENSSH PRIVATE KEY-----"}
                    value={syncForm.private_key} onChange={(e) => setSyncForm({ ...syncForm, private_key: e.target.value })} data-testid="groups-git-sync-private-key" />
                </div>
                <div>
                  <label className="mb-1 block text-[11px] text-muted-foreground">私钥口令（可选）</label>
                  <input type="password" className="nl-set-input h-8 w-full" autoComplete="new-password" placeholder={syncCfg?.has_passphrase ? "已保存，留空不修改" : ""}
                    value={syncForm.passphrase} onChange={(e) => setSyncForm({ ...syncForm, passphrase: e.target.value })} data-testid="groups-git-sync-passphrase" />
                </div>
              </div>
            ) : null}
            {syncError ? <p className="mt-2 break-all text-xs text-destructive" data-testid="groups-git-sync-error">{syncError}</p> : null}
            {syncMsg && !syncError ? <p className="mt-2 text-xs text-emerald-500" data-testid="groups-git-sync-msg">{syncMsg}</p> : null}
            <div className="mt-3 flex flex-wrap items-center gap-2">
              <Button size="sm" disabled={syncBusy} onClick={() => void runSync()} data-testid="groups-git-sync-run"><RefreshCw className="mr-1 h-3 w-3" /> {syncBusy ? "同步中…" : "立即同步"}</Button>
              <Button size="sm" variant="outline" disabled={syncBusy} onClick={() => void saveSync()} data-testid="groups-git-sync-save"><Save className="mr-1 h-3 w-3" /> 仅保存配置</Button>
              <span className="ml-auto text-[10px] text-muted-foreground">立即同步会先保存上面的配置</span>
            </div>
            {syncCfg?.last_status ? (
              <div className="mt-4 rounded border border-border bg-background/40 p-2 text-[11px]" data-testid="groups-git-sync-last">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-semibold text-foreground">最近一次同步</span>
                  <span className={syncCfg.last_status === "success" ? "text-emerald-500" : "text-destructive"}>{syncCfg.last_status === "success" ? "成功" : "失败"}</span>
                  <span className="text-muted-foreground">{syncCfg.last_sync_at ? new Date(syncCfg.last_sync_at * 1000).toLocaleString() : ""}</span>
                  {syncCfg.last_result?.commit ? <span className="font-mono text-[10px] text-muted-foreground">{syncCfg.last_result.commit.slice(0, 8)}</span> : null}
                </div>
                {syncCfg.last_error ? <p className="mt-1 break-all text-destructive">{syncCfg.last_error}</p> : null}
                {syncCfg.last_result ? <SyncResultSummary r={syncCfg.last_result} /> : null}
              </div>
            ) : null}
          </div>
        </div>
      ) : null}
    </div>
  )
}

type EditorProps = {
  groupId: string
  draft: Draft
  setDraft: Dispatch<SetStateAction<Draft>>
  rules: Rule[]
  allRules: Rule[]
  scripts: string[]
  devices: Device[]
  deviceInput: string
  setDeviceInput: (s: string) => void
  ruleSearch: string
  setRuleSearch: (s: string) => void
  ownedRuleIds: Set<string>
  ownedScriptNames: Set<string>
  subs: Sub[]
  busy: boolean
  onSave: () => void
  onCancel: () => void
  onNewRule: () => void
  onEditRule: (r: Rule) => void
  onDelRule: (id: string) => void
  onNewScript: () => void
  onEditScript: (n: string) => void
  onDelScript: (n: string) => void
}

function Editor(p: EditorProps) {
  const { draft, setDraft } = p
  const [deviceFilter, setDeviceFilter] = useState("")
  const prefix = customPrefix(p.groupId)
  // 来源按显式归属判定, 不按 ID/文件名前缀 —— 用户给自定义规则起任意可读名字也照样归类。
  // 前缀仅作旧数据兜底(grp- 且归属未登记时仍认作自定义)。
  const isCustomRule = (id: string) => p.ownedRuleIds.has(id) || id.startsWith(prefix)
  const isCustomScript = (n: string) => p.ownedScriptNames.has(n) || n.startsWith(prefix)
  // [v1.7.2.30] ③ 自定义条目按「归属」列出, 不按「是否已选中」列出 ——
  // 否则取消勾选后条目会从列表里凭空消失, 再也勾不回来。
  // 归属口径 = 本组 custom_rule_ids/custom_scripts ∪ 旧版 grp- 前缀兜底
  // ∪ 本组当前已选中的自定义条目(老数据)。勾选状态另行判断(rule_ids/scripts 里在不在)。
  const ownCustom = ownCustomEntries({
    id: p.groupId,
    rule_ids: draft.rule_ids,
    scripts: draft.scripts,
    custom_rule_ids: draft.custom_rule_ids,
    custom_scripts: draft.custom_scripts,
  })
  const customRuleIds = [...new Set([...ownCustom.rules, ...draft.rule_ids.filter(isCustomRule)])]
  const customScriptNames = [...new Set([...ownCustom.scripts, ...draft.scripts.filter(isCustomScript)])]
  // 规则来源只分三类：公共规则 / 订阅 / 自定义。订阅产物按 sub- 前缀识别, 不再落到「脚本」段。
  const publicSelected = draft.rule_ids.filter((id) => !isCustomRule(id) && !id.startsWith("sub-"))
  const publicScriptSelected = draft.scripts.filter((n) => !isCustomScript(n) && !n.startsWith("sub-"))
  const subRuleSelected = draft.rule_ids.filter((id) => id.startsWith("sub-"))
  const subScriptSelected = draft.scripts.filter((n) => n.startsWith("sub-"))
  const publicScripts = p.scripts.filter((n) => !isCustomScript(n) && !n.startsWith("sub-"))
  const subRules = p.rules.filter((r) => r.id.startsWith("sub-") && !isCustomRule(r.id))
  const subScripts = p.scripts.filter((n) => n.startsWith("sub-") && !isCustomScript(n))
  const shownDevices = useMemo(() => {
    const q = deviceFilter.trim().toLowerCase()
    const list = q ? p.devices.filter((d) => `${d.ip} ${d.mac} ${d.name}`.toLowerCase().includes(q)) : p.devices
    return list.slice(0, 200)
  }, [p.devices, deviceFilter])

  // [v1.7.2.30] ③ 自定义条目的勾选开关。
  // 勾选 = 该条目在本组 rule_ids/scripts 里 = 引擎会把它算进本组的生效规则并下发激活;
  // 取消勾选 = 只把它移出 rule_ids/scripts, 归属(custom_rule_ids/custom_scripts)保留 ——
  // 这样条目不会从③列表里消失, 之后还能再勾回来。归属登记也保证自定义条目
  // 不会因为一次取消勾选就掉进「公共规则」列表。
  const toggleCustomRule = (id: string) => {
    const on = draft.rule_ids.includes(id)
    const rule_ids = on ? draft.rule_ids.filter((x) => x !== id) : [...new Set([...draft.rule_ids, id])]
    const custom_rule_ids = draft.custom_rule_ids.includes(id) ? draft.custom_rule_ids : [...draft.custom_rule_ids, id]
    setDraft({ ...draft, rule_ids, custom_rule_ids })
  }
  const toggleCustomScript = (name: string) => {
    const on = draft.scripts.includes(name)
    const scripts = on ? draft.scripts.filter((x) => x !== name) : [...new Set([...draft.scripts, name])]
    const custom_scripts = draft.custom_scripts.includes(name) ? draft.custom_scripts : [...draft.custom_scripts, name]
    setDraft({ ...draft, scripts, custom_scripts })
  }

  function addDeviceByIP() {
    const ip = p.deviceInput.trim()
    if (!ip) return
    if (!draft.devices.some((d) => d.ip === ip)) {
      setDraft({ ...draft, devices: [...draft.devices, { ip, mac: "", name: "" }] })
    }
    p.setDeviceInput("")
  }

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-2">
        <label className="w-20 text-[11px] text-muted-foreground">组名</label>
        <input className="nl-set-input h-8 w-64" placeholder="例如：学信网学籍改写" value={draft.name}
          onChange={(e) => setDraft({ ...draft, name: e.target.value })} data-testid="groups-editor-name" />
      </div>

      {/* ① 公共规则：规则库里的公共规则与公共脚本, 只读, 去规则库改 */}
      <div>
        <div className="mb-1 flex items-center gap-2">
          <span className="w-20 text-[11px] text-muted-foreground">① 公共规则</span>
          <span className="text-[10px] text-muted-foreground">从规则库选择，已选规则 {publicSelected.length} 条 / 脚本 {publicScriptSelected.length} 个；只能在「规则库」修改</span>
          <input className="nl-set-input ml-auto h-7 w-44" placeholder="搜索规则 ID / 描述" value={p.ruleSearch}
            onChange={(e) => p.setRuleSearch(e.target.value)} data-testid="groups-editor-rule-search" />
        </div>
        <div className="grid max-h-40 grid-cols-1 gap-1.5 overflow-auto md:grid-cols-2" data-testid="groups-editor-rules">
          {p.rules.filter((r) => !isCustomRule(r.id) && !r.id.startsWith("sub-")).length === 0 && publicScripts.length === 0
            ? <p className="p-1 text-[11px] text-muted-foreground">规则库为空，去「规则库」新增。</p> : null}
          {p.rules.filter((r) => !isCustomRule(r.id) && !r.id.startsWith("sub-")).map((r) => (
            <label key={r.id} className="flex cursor-pointer items-start gap-1.5 rounded border border-border bg-background/40 px-1.5 py-1 hover:bg-primary/5">
              <input type="checkbox" className="mt-0.5" checked={draft.rule_ids.includes(r.id)}
                onChange={() => setDraft({ ...draft, rule_ids: toggleIn(draft.rule_ids, r.id) })} data-testid={`groups-rule-${r.id}`} />
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-1">
                  <span className="break-all font-mono text-[10px] text-foreground">{r.id}</span>
                </div>
                <p className="truncate text-[10px] text-muted-foreground">{ruleSummary(r)}</p>
              </div>
            </label>
          ))}
        </div>
        {publicScripts.length ? (
          <div className="mt-1 rounded border border-border bg-background/40 p-1.5" data-testid="groups-editor-public-scripts">
            {publicScripts.map((n) => (
              <label key={n} className="flex cursor-pointer items-center gap-1.5 rounded px-1 py-0.5 hover:bg-primary/5">
                <input type="checkbox" checked={draft.scripts.includes(n)}
                  onChange={() => setDraft({ ...draft, scripts: toggleIn(draft.scripts, n) })} data-testid={`groups-script-${n}`} />
                <span className="font-mono text-[10px] text-foreground">{n}</span>
                <span className="text-[10px] text-muted-foreground">公共 · 去规则库改</span>
              </label>
            ))}
          </div>
        ) : null}
      </div>

      {/* ② 订阅：订阅生成的规则与脚本, 只读, 去订阅页改 */}
      <div>
        <div className="mb-1 flex items-center gap-2">
          <span className="w-20 text-[11px] text-muted-foreground">② 订阅</span>
          <span className="text-[10px] text-muted-foreground">订阅生成，去「订阅」页改源或重新解析；已选规则 {subRuleSelected.length} 条 / 脚本 {subScriptSelected.length} 个</span>
          {(() => {
            const ids = new Set<string>()
            for (const id of [...subRuleSelected, ...subScriptSelected]) { const sid = subIDOf(id); if (sid) ids.add(sid) }
            const names = [...ids].map((sid) => p.subs.find((s) => s.id === sid)?.name ?? sid)
            return names.length ? <span className="rounded bg-amber-500/10 px-1.5 py-0.5 text-[10px] text-amber-700 dark:text-amber-300" data-testid="groups-editor-subnames">订阅：{names.join("、")}</span> : null
          })()}
        </div>
        <div className="rounded border border-border bg-background/40 p-1.5" data-testid="groups-editor-subs">
          {subRules.map((r) => (
            <label key={r.id} className="flex cursor-pointer items-center gap-1.5 rounded px-1 py-0.5 hover:bg-primary/5">
              <input type="checkbox" checked={draft.rule_ids.includes(r.id)}
                onChange={() => setDraft({ ...draft, rule_ids: toggleIn(draft.rule_ids, r.id) })} data-testid={`groups-rule-${r.id}`} />
              <span className="font-mono text-[10px] text-foreground">{r.id}</span>
              <span className="text-[10px] text-muted-foreground">{ruleSummary(r)}</span>
            </label>
          ))}
          {subScripts.map((n) => (
            <label key={n} className="flex cursor-pointer items-center gap-1.5 rounded px-1 py-0.5 hover:bg-primary/5">
              <input type="checkbox" checked={draft.scripts.includes(n)}
                onChange={() => setDraft({ ...draft, scripts: toggleIn(draft.scripts, n) })} data-testid={`groups-script-${n}`} />
              <span className="font-mono text-[10px] text-foreground">{n}</span>
              <span className="rounded bg-amber-500/20 px-1 text-[10px] text-amber-700 dark:text-amber-300">订阅生成 · 规则库可编辑</span>
            </label>
          ))}
          {subRules.length === 0 && subScripts.length === 0 ? <p className="p-1 text-[11px] text-muted-foreground">暂无订阅生成条目，去「订阅」页添加订阅。</p> : null}
        </div>
      </div>

      {/* ③ 自定义：本组私有规则与脚本 */}
      <div>
        <div className="mb-1 flex items-center gap-2">
          <span className="w-20 text-[11px] text-muted-foreground">③ 自定义</span>
          <span className="text-[10px] text-muted-foreground">
            本组私有，可在这里新增、修改、删除（含自定义名字）；勾选 = 随本组生效，不勾选 = 保留在本组但不生效；共 {customRuleIds.length} 条规则 / {customScriptNames.length} 个脚本
          </span>
          <Button size="xs" variant="outline" onClick={p.onNewRule} data-testid="groups-new-custom-rule"><Plus className="h-3 w-3" /> 新增规则</Button>
          <Button size="xs" variant="outline" onClick={p.onNewScript} data-testid="groups-new-custom-script"><Plus className="h-3 w-3" /> 新增脚本</Button>
        </div>
        <div className="rounded border border-border bg-background/40 p-1.5" data-testid="groups-custom-rules">
          {customRuleIds.length === 0 && customScriptNames.length === 0 ? <p className="p-1 text-[11px] text-muted-foreground">暂无自定义条目。点「新增规则」或「新增脚本」写一条只属于本组的配置。</p> : null}
          {customRuleIds.map((id) => {
            const r = p.allRules.find((x) => x.id === id)
            // [v1.7.2.30] 勾选 = 该自定义规则随本组生效(在 rule_ids 里, 引擎才会下发激活);
            // 取消勾选只移出 rule_ids, 归属(custom_rule_ids)保留 —— 条目不消失, 可再勾回。
            const on = draft.rule_ids.includes(id)
            return (
              <div key={id} className={`flex items-center gap-1.5 rounded px-1 py-0.5 hover:bg-primary/5 ${on ? "" : "opacity-60"}`} data-testid={`groups-custom-rule-row-${id}`}>
                <label className="flex min-w-0 flex-1 cursor-pointer items-center gap-1.5">
                  <input type="checkbox" className="mt-0.5 shrink-0" checked={on}
                    onChange={() => toggleCustomRule(id)}
                    data-testid={`groups-custom-rule-${id}`}
                    title={on ? "已勾选：随本组生效。点此取消勾选（条目保留在本组）" : "未勾选：不随本组生效。点此勾选"} />
                  <span className="break-all font-mono text-[10px] text-foreground">{id}</span>
                  <span className="truncate text-[10px] text-muted-foreground">{r ? `描述：${r.description?.trim() || ruleSummary(r)}` : "（规则库里已不存在）"}</span>
                </label>
                <div className="ml-auto flex shrink-0 items-center gap-1">
                  {r ? <Button size="icon-xs" variant="ghost" onClick={() => p.onEditRule(r)} data-testid={`groups-edit-rule-${id}`}><Pencil className="h-3 w-3" /></Button> : null}
                  <Button size="icon-xs" variant="ghost" onClick={() => p.onDelRule(id)} data-testid={`groups-del-rule-${id}`}><Trash2 className="h-3 w-3" /></Button>
                </div>
              </div>
            )
          })}
          {customScriptNames.map((n) => {
            const on = draft.scripts.includes(n)
            return (
              <div key={n} className={`flex items-center gap-1.5 rounded px-1 py-0.5 hover:bg-primary/5 ${on ? "" : "opacity-60"}`} data-testid={`groups-custom-script-row-${n}`}>
                <label className="flex min-w-0 flex-1 cursor-pointer items-center gap-1.5">
                  <input type="checkbox" className="mt-0.5 shrink-0" checked={on}
                    onChange={() => toggleCustomScript(n)}
                    data-testid={`groups-custom-script-${n}`}
                    title={on ? "已勾选：随本组生效。点此取消勾选（条目保留在本组）" : "未勾选：不随本组生效。点此勾选"} />
                  <span className="font-mono text-[10px] text-foreground">{n}</span>
                  <span className="rounded bg-sky-500/20 px-1 text-[10px] text-sky-700 dark:text-sky-300">本组自定义</span>
                </label>
                <div className="ml-auto flex shrink-0 items-center gap-1">
                  <Button size="icon-xs" variant="ghost" onClick={() => p.onEditScript(n)} data-testid={`groups-edit-script-${n}`}><Pencil className="h-3 w-3" /></Button>
                  <Button size="icon-xs" variant="ghost" onClick={() => p.onDelScript(n)} data-testid={`groups-del-script-${n}`}><Trash2 className="h-3 w-3" /></Button>
                </div>
              </div>
            )
          })}
        </div>
      </div>

      {/* ④ 设备：勾选 + 手填 IP */}
      <div>
        <div className="mb-1 flex items-center gap-2">
          <span className="w-20 text-[11px] text-muted-foreground">条件 · 抓取设备</span>
          <span className="text-[10px] text-muted-foreground">在线设备 {p.devices.length} 台{deviceFilter ? `，匹配 ${shownDevices.length} 台` : ""}；不选 = 全部设备</span>
          <input className="nl-set-input h-7 w-48" placeholder="搜索 IP / 名称 / MAC" value={deviceFilter}
            onChange={(e) => setDeviceFilter(e.target.value)} data-testid="groups-device-filter" />
          <Button size="xs" variant="ghost" onClick={() => { settingsAction("refresh-devices"); requestSettings() }} data-testid="groups-devices-refresh">
            <RefreshCw className="h-3 w-3" /> 刷新在线设备
          </Button>
          <Button size="xs" variant="ghost" onClick={() => setDraft({ ...draft, devices: [] })} data-testid="groups-devices-all">清空（全部设备）</Button>
        </div>
        <div className="mb-1.5 flex items-center gap-2">
          <input className="nl-set-input h-7 w-40" placeholder="输入设备 IP 后回车" value={p.deviceInput}
            onChange={(e) => p.setDeviceInput(e.target.value)}
            onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); addDeviceByIP() } }} data-testid="groups-device-ip" />
          <Button size="xs" variant="outline" onClick={addDeviceByIP} data-testid="groups-device-add"><Plus className="h-3 w-3" /> 添加 IP</Button>
          <span className="text-[10px] text-muted-foreground">已选 {draft.devices.length} 台</span>
        </div>
        <div className="max-h-28 overflow-auto rounded border border-border bg-background/40 p-1.5" data-testid="groups-editor-devices">
          {shownDevices.map((d) => {
            const k = deviceKey(d)
            const on = draft.devices.some((x) => deviceKey(x) === k)
            return (
              <label key={k} className="flex cursor-pointer items-center gap-1.5 rounded px-1 py-0.5 hover:bg-primary/5">
                <input type="checkbox" checked={on}
                  onChange={() => setDraft({ ...draft, devices: on ? draft.devices.filter((x) => deviceKey(x) !== k) : [...draft.devices, { ...d }] })}
                  data-testid={`groups-device-${d.ip || d.mac}`} />
                <span className="font-mono text-[10px] text-foreground">{d.ip || d.mac || d.name}</span>
                <span className="text-[10px] text-muted-foreground">{d.name || d.mac}</span>
              </label>
            )
          })}
          {draft.devices.filter((d) => !p.devices.some((x) => deviceKey(x) === deviceKey(d))).map((d) => (
            <div key={deviceKey(d)} className="flex items-center gap-1.5 rounded px-1 py-0.5">
              <span className="font-mono text-[10px] text-foreground">{d.ip || d.mac}</span>
              <span className="rounded bg-sky-500/20 px-1 text-[10px] text-sky-700 dark:text-sky-300">手填</span>
              <Button size="icon-xs" variant="ghost" className="ml-auto" onClick={() => setDraft({ ...draft, devices: draft.devices.filter((x) => deviceKey(x) !== deviceKey(d)) })}><X className="h-3 w-3" /></Button>
            </div>
          ))}
          {p.devices.length === 0 && draft.devices.length === 0 ? <p className="p-1 text-[11px] text-muted-foreground">设备表为空，可直接填 IP；不选则分析全部设备。</p> : null}
        </div>
      </div>

      {/* ⑤ 代理 / 记录模式 */}
      <div>
        <div className="mb-1 flex items-center gap-3">
          <span className="w-20 text-[11px] text-muted-foreground">代理 · 记录</span>
          <label className="flex items-center gap-1 text-[11px] text-foreground"><input type="radio" checked={draft.capture_mode === "proxy_record"} onChange={() => setDraft({ ...draft, capture_mode: "proxy_record" })} data-testid="groups-capture-record" /> 又代理又记录</label>
          <label className="flex items-center gap-1 text-[11px] text-foreground"><input type="radio" checked={draft.capture_mode === "proxy_only"} onChange={() => setDraft({ ...draft, capture_mode: "proxy_only" })} data-testid="groups-capture-proxy-only" /> 只代理不记录</label>
          <label className="flex items-center gap-1 text-[11px] text-foreground"><input type="radio" checked={draft.capture_mode === "off"} onChange={() => setDraft({ ...draft, capture_mode: "off" })} data-testid="groups-capture-off" /> 不代理不记录</label>
        </div>
        <p className="text-[10px] text-muted-foreground">只代理不记录：照常解密与规则/脚本改写，但不保存会话；不代理不记录：本组流量直接放行 —— 不解密、不改写、不保存（按「设备 × 域名」生效，组内规则条件不参与）。</p>
      </div>

      {/* ⑥ 域名范围 */}
      <div>
        <div className="mb-1 flex items-center gap-3">
          <span className="w-20 text-[11px] text-muted-foreground">条件 · 域名范围</span>
          <label className="flex items-center gap-1 text-[11px] text-foreground"><input type="radio" checked={draft.domain_mode === "all"} onChange={() => setDraft({ ...draft, domain_mode: "all" })} data-testid="groups-domain-all" /> 全部域名</label>
          <label className="flex items-center gap-1 text-[11px] text-foreground"><input type="radio" checked={draft.domain_mode === "only"} onChange={() => setDraft({ ...draft, domain_mode: "only" })} data-testid="groups-domain-only" /> 仅这些域名（不选＝不记录任何域名）</label>
        </div>
        {draft.domain_mode === "only" ? (
          <textarea className="h-20 w-full resize-y rounded border border-border bg-background/40 p-2 font-mono text-[11px] text-foreground"
            placeholder={"每行一个域名，支持 *.example.com / .example.com"} value={draft.domains}
            onChange={(e) => setDraft({ ...draft, domains: e.target.value })} data-testid="groups-editor-domains" />
        ) : <p className="text-[10px] text-muted-foreground">全部域名：不按域名过滤；组内规则与脚本仍只对命中的会话生效。</p>}
      </div>

      <div className="flex items-center gap-2 border-t border-border/70 pt-2">
        <Button size="sm" disabled={p.busy} onClick={p.onSave} data-testid="groups-editor-save"><Save className="mr-1 h-3 w-3" /> 保存并勾选</Button>
        <Button size="xs" variant="ghost" onClick={p.onCancel} data-testid="groups-editor-cancel"><X className="h-3 w-3" /> 取消</Button>
        <span className="ml-auto flex items-center gap-1 text-[10px] text-muted-foreground"><Eye className="h-3 w-3" /> 公共规则去「规则库」改，订阅生成去「订阅」页改，自定义在本组改</span>
      </div>
    </div>
  )
}
