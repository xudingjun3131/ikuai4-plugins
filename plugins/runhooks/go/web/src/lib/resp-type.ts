// 会话瀑布「响应类型」下拉的分类。必须与后端 internal/store/resp_type.go 的
// ClassifyResponseType 保持一致：初始列表由 /api/flows?resp_type= 在服务端过滤，
// SSE 增量流由 hooks/use-flows.ts 在浏览器侧用这里的同一套分类过滤。

export const RESP_TYPES = [
  { value: "", label: "响应类型" },
  { value: "json", label: "JSON" },
  { value: "html", label: "HTML" },
  { value: "xml", label: "XML" },
  { value: "text", label: "文本" },
  { value: "script", label: "脚本/样式" },
  { value: "image", label: "图片" },
  { value: "media", label: "音视频/字体" },
  { value: "other", label: "其它类型" },
  { value: "none", label: "无响应/无类型" },
] as const

export type HeadersLike = Readonly<Record<string, readonly string[]>> | undefined

export function responseContentType(headers: HeadersLike): string {
  if (!headers) return ""
  for (const [k, vv] of Object.entries(headers)) {
    if (k.toLowerCase() === "content-type" && vv && vv.length > 0) return vv[0] ?? ""
  }
  return ""
}

export function classifyResponseType(headers: HeadersLike): string {
  let ct = responseContentType(headers).toLowerCase().trim()
  const semi = ct.indexOf(";")
  if (semi >= 0) ct = ct.slice(0, semi).trim()
  if (!ct) return "none"
  // image/svg+xml 既是 image/ 也含 xml，按媒体大类优先归图片。
  if (ct.startsWith("image/")) return "image"
  if (ct.includes("json")) return "json"
  if (ct.includes("html")) return "html"
  if (ct.includes("xml")) return "xml"
  if (
    ct.includes("javascript") ||
    ct.includes("ecmascript") ||
    ct.includes("css") ||
    ct.includes("wasm") ||
    ct.includes("typescript")
  ) return "script"
  if (ct.startsWith("text/") || ct.startsWith("application/csv")) return "text"
  if (
    ct.startsWith("audio/") ||
    ct.startsWith("video/") ||
    ct.startsWith("font/") ||
    ct.includes("font-") ||
    ct.startsWith("application/vnd.ms-fontobject")
  ) return "media"
  return "other"
}
