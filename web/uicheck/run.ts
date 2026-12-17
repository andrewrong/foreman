// Browser check, phase 1 (design v2). Serves dist, replays each page under every
// scenario at both viewports with injected API data, and applies the hard checks.
// Usage: pnpm build && pnpm uicheck   (UICHECK_CHROMIUM overrides the browser binary,
// UICHECK_SHOTS the screenshot directory).
import { readFileSync, mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { chromium } from 'playwright-core'
import { loadContract } from './contract.ts'
import { applyScenario, type Scenario } from './scenarios.ts'
import { serveDist } from './serve.ts'
import { axe, healthBars, noHorizontalScroll, notObscured, oneLine, structure, warnings, type Finding } from './checks.ts'

const SCENARIOS: Scenario[] = ['base', 'empty', 'error', 'many', 'stress', 'nodata', 'down']
// Every scenario in the light theme, plus the base page under a dark system theme
// (the SPA follows prefers-color-scheme by default), contrast check included.
const RUNS = [...SCENARIOS.map((scenario) => ({ scenario, dark: false })), { scenario: 'base' as Scenario, dark: true }]
const FROZEN = new Date('2026-12-17T10:00:00Z')
const NO_MOTION = '*,*::before,*::after{animation:none!important;transition:none!important;caret-color:transparent!important}'

const contract = loadContract('ui/contract.yaml')
const shots = process.env.UICHECK_SHOTS ?? 'uicheck/out'
mkdirSync(shots, { recursive: true })
const { server, origin } = await serveDist('dist')
const browser = await chromium.launch({ executablePath: process.env.UICHECK_CHROMIUM || undefined })

let failed = 0
for (const [vpName, vp] of Object.entries(contract.viewports)) {
  for (const def of contract.pages) {
    for (const { scenario, dark } of RUNS) {
      const tag = dark ? `${scenario}-dark` : scenario
      const ctx = await browser.newContext({ viewport: vp, colorScheme: dark ? 'dark' : 'light' })
      const page = await ctx.newPage()
      await page.clock.setFixedTime(FROZEN)
      const consoleErrors: string[] = []
      page.on('pageerror', (e) => consoleErrors.push(`exception: ${e.message}`))
      page.on('console', (m) => {
        if (m.type() !== 'error') return
        // The browser logs its own line for an HTTP 500; the error scenario causes that on purpose.
        if (scenario === 'error' && /status of 500/.test(m.text())) return
        consoleErrors.push(m.text())
      })
      await page.route('**/api/**', async (route) => {
        const path = new URL(route.request().url()).pathname
        const api = contract.apis[path]
        if (!api) return route.fulfill({ status: 404, body: '{}' })
        if (scenario === 'error' && def.data[path]) return route.fulfill({ status: 500, body: '{"error":"boom"}' })
        let body = JSON.parse(readFileSync(api.file, 'utf8'))
        if (api.wrap) body = { generated_at: FROZEN.toISOString(), build: 'uicheck', daemon: { up: true }, data: body }
        body.daemon = { up: true }
        for (const spec of def.data[path] ?? []) body = applyScenario(body, spec, scenario)
        return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })
      })
      await page.goto(origin + def.route, { waitUntil: 'networkidle' })
      await page.addStyleTag({ content: NO_MOTION })
      await page.evaluate(() => document.fonts.ready)
      const findings: Finding[] = [
        ...(await structure(page, def, scenario)),
        ...(await noHorizontalScroll(page)),
        ...(await notObscured(page)),
        ...(await oneLine(page)),
        ...(await healthBars(page)),
        ...(await axe(page, scenario, contract.axe_allow)),
        ...(await warnings(page, vp.width < 500)),
        ...consoleErrors.map((d): Finding => ({ level: 'fail', check: 'console', detail: d })),
      ]
      await page.screenshot({ path: join(shots, `${def.name}-${tag}-${vpName}.png`), fullPage: true })
      await ctx.close()
      const hard = findings.filter((f) => f.level === 'fail')
      failed += hard.length
      console.log(`${hard.length ? 'FAIL' : 'ok  '} ${vpName} ${def.name} ${tag}`)
      for (const f of hard) console.log(`     fail ${f.check}: ${f.detail}`)
      const warn = findings.filter((f) => f.level === 'warn')
      for (const c of new Set(warn.map((f) => f.check))) {
        const ws = warn.filter((f) => f.check === c)
        console.log(`     warn ${c}: ${ws.length} (e.g. ${ws[0]!.detail})`)
      }
    }
  }
}
await browser.close()
server.close()
console.log(failed ? `uicheck: ${failed} hard failure(s)` : 'uicheck: all hard checks passed')
process.exit(failed ? 1 : 0)
