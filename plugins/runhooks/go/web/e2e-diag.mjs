import { chromium } from "playwright"
const BASE = process.env.E2E_BASE || "http://127.0.0.1:18094"
const browser = await chromium.launch({ headless: true, args: ["--no-sandbox"] })
const page = await browser.newPage()
const reqs = []
page.on("request", (r) => reqs.push(r.url()))
const fails = []
page.on("requestfailed", (r) => fails.push([r.url(), r.failure()?.errorText]))
page.on("pageerror", (e) => fails.push(["PAGEERROR", String(e)]))
await page.goto(BASE + "/", { waitUntil: "load", timeout: 30000 })
await page.waitForTimeout(2000)
console.log("TITLE:", await page.title())
console.log("URL:", page.url())
console.log("BODY_HEAD:", (await page.locator("body").innerText()).slice(0, 700).replace(/\n+/g, " | "))
console.log("SCRIPTS:", await page.locator("script").evaluateAll((els) => els.map((e) => e.src || "(inline)")))
console.log("REQUESTS:", reqs.slice(0, 15))
console.log("FAILS:", fails.slice(0, 10))
console.log("LINKS/BUTTONS:", await page.locator("a,button,[role=tab]").evaluateAll((els) => els.slice(0, 25).map((e) => (e.innerText || e.getAttribute("aria-label") || "").trim().slice(0, 30))))
await browser.close()
