import { chromium } from "playwright"

// [perf-defect P1-1] 真 Chromium E2E: 列表精简 DTO + 点击后按需拉详情。
const BASE = process.env.E2E_BASE || "http://127.0.0.1:18094"
const out = (k, v) => console.log(`${k}: ${JSON.stringify(v)}`)

const browser = await chromium.launch({ headless: true, args: ["--no-sandbox"] })
const page = await browser.newPage()
const listURLs = [], listTexts = [], detailURLs = []
page.on("response", (res) => {
  const u = res.url()
  if (u.includes("/api/flows/") && !u.includes("/api/flows?")) detailURLs.push(u)
  else if (/\/api\/flows(\?|$)/.test(u)) {
    listURLs.push(u)
    res.text().then((t) => listTexts.push(t)).catch(() => {})
  }
})
const errs = []
page.on("pageerror", (e) => errs.push(String(e)))

await page.goto(BASE + "/", { waitUntil: "load", timeout: 30000 })
await page.waitForTimeout(1500)
out("page_title", await page.title())

// 切到「会话瀑布」tab（列表视图）
const tab = page.getByRole("tab", { name: /会话瀑布/ }).or(page.getByText("会话瀑布", { exact: false }).first())
await tab.first().click({ timeout: 5000 }).catch(() => {})
await page.waitForTimeout(800)

// 列表请求必须不含 body/bodyDisplay
const listHasBody = listTexts.some((b) => /"body":/.test(b) || /bodyDisplay/.test(b))
out("list_urls", listURLs.slice(0, 3))
out("list_contains_body", listHasBody)

// 点开一条流量行
let clicked = false
const rowSelectors = ["table tbody tr", "[data-testid='flow-row']", ".flow-row", "[role='row']"]
for (const sel of rowSelectors) {
  const rows = page.locator(sel)
  if (await rows.count() > 0) {
    try { await rows.first().click({ timeout: 3000 }); clicked = true; break } catch {}
  }
}
if (!clicked) {
  const cand = page.getByText(/18097|DETAIL-BODY|small/i).first()
  if (await cand.count()) { await cand.click({ timeout: 3000 }).catch(() => {}); clicked = true }
}
out("row_clicked", clicked)
await page.waitForTimeout(1200)
// 详情面板默认 overview 子标签; bodyDisplay 在「响应」子标签
const respTab = page.getByRole("button", { name: /响应/ }).last()
await respTab.click({ timeout: 4000 }).catch(async () => {
  await page.getByText("响应", { exact: true }).last().click({ timeout: 3000 }).catch(() => {})
})
await page.waitForTimeout(700)

out("detail_urls", detailURLs.slice(0, 3))
out("detail_request_happened", detailURLs.length > 0)
const bodyTxt = await page.locator("body").innerText()
out("sentinel_rendered", /DETAIL-BODY-SENTINEL-42/.test(bodyTxt))
out("page_errors", errs.slice(0, 3))

const pass = listURLs.length > 0 && !listHasBody && detailURLs.length > 0 && /DETAIL-BODY-SENTINEL-42/.test(bodyTxt) && errs.length === 0
out("E2E_RESULT", pass ? "PASS" : "FAIL")
await browser.close()
process.exit(pass ? 0 : 1)
