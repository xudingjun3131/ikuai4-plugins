import { chromium } from "playwright"

// [v1.1.47] 反向 E2E: ca证书安装说明页不再有改包样本 APK 下载链接。
const BASE = process.env.E2E_BASE || "http://127.0.0.1:18390"
const out = (k, v) => console.log(`${k}: ${JSON.stringify(v)}`)
const browser = await chromium.launch({ headless: true, args: ["--no-sandbox"] })
const page = await browser.newPage()
const errs = []
page.on("pageerror", (e) => errs.push(String(e)))
await page.goto(BASE + "/plugin_proxy/runhooks/#tool=help", { waitUntil: "load", timeout: 30000 })
await page.waitForTimeout(1500)
out("url", page.url())

const body = await page.locator("body").innerText()
out("ca_card_present", body.includes("ca证书安装说明"))
out("new_notice_rendered", body.includes("非 Root 下不存在") && body.includes("本页不提供任何 APK 下载"))
out("old_link_text_absent", !body.includes("下载（验证用样本）") && !body.includes("改包样本 APK"))

// DOM 级：整个页面不应有任何 .apk 下载链接 / 旧 testid / 旧 URL
const apkAnchors = await page.locator('a[href*=".apk"], a[href*="fdroid-netloom-ca-patched"], [data-testid="android-sample-apk"]').count()
out("apk_anchor_count", apkAnchors)
const allHrefs = await page.locator("a").evaluateAll((els) => els.map((e) => e.getAttribute("href") || ""))
out("hrefs", allHrefs.slice(0, 12))
out("no_apk_href", allHrefs.every((h) => !h.includes(".apk") && !h.includes("/android/")))

// 其余平台说明仍在（不能误删）
const platforms = ["Windows 10 / 11", "macOS", "Linux", "Android（非 Root）", "Android（Root）", "Firefox"]
out("platforms_present", platforms.map((p) => [p, body.includes(p)]))
out("page_errors", errs.slice(0, 3))

const pass = body.includes("ca证书安装说明") && body.includes("非 Root 下不存在") &&
  !body.includes("下载（验证用样本）") && apkAnchors === 0 &&
  allHrefs.every((h) => !h.includes(".apk")) && errs.length === 0
out("E2E_RESULT", pass ? "PASS" : "FAIL")
await browser.close()
process.exit(pass ? 0 : 1)
