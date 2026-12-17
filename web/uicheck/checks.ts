// The hard checks and warnings of design v2 section 4, run inside one loaded page.
import AxeBuilder from '@axe-core/playwright'
import type { Page } from 'playwright-core'
import type { PageDef } from './contract.ts'
import type { Scenario } from './scenarios.ts'

export interface Finding {
  level: 'fail' | 'warn'
  check: string
  detail: string
}

const AXE_SCENARIOS: Scenario[] = ['base', 'empty', 'error']

export async function structure(page: Page, def: PageDef, scenario: Scenario): Promise<Finding[]> {
  const out: Finding[] = []
  const miss = (what: string) => out.push({ level: 'fail', check: 'structure', detail: `missing ${what}` })
  if (scenario === 'error') {
    if ((await page.getByRole(def.error_state.role as 'alert').count()) === 0) miss(`role=${def.error_state.role}`)
    return out
  }
  for (const r of def.regions) {
    if ((await page.getByRole(r.role as 'heading', { name: r.name }).count()) === 0) miss(`${r.role} "${r.name}"`)
  }
  if (scenario === 'empty') {
    if ((await page.getByText(def.empty_state.text).count()) === 0) miss(`empty text "${def.empty_state.text}"`)
  } else {
    for (const r of def.data_regions) {
      if ((await page.getByRole(r.role as 'heading', { name: r.name }).count()) === 0) miss(`${r.role} "${r.name}"`)
    }
  }
  return out
}

export async function noHorizontalScroll(page: Page): Promise<Finding[]> {
  const w = await page.evaluate(() => {
    const c = document.documentElement.clientWidth
    const s = document.documentElement.scrollWidth
    let who = ''
    if (s > c + 1) {
      for (const el of document.querySelectorAll<HTMLElement>('body *')) {
        // An element inside its own horizontal scroller does not widen the page.
        const clipped = el.closest('[class*="overflow-x-auto"]')
        if (!clipped && el.getBoundingClientRect().right > c + 1) {
          who = `${el.tagName.toLowerCase()}.${String(el.className).slice(0, 40)} "${(el.textContent ?? '').trim().slice(0, 20)}"`
          break
        }
      }
    }
    return { s, c, who }
  })
  return w.s > w.c + 1 ? [{ level: 'fail', check: 'no-hscroll', detail: `scrollWidth ${w.s} > clientWidth ${w.c}${w.who ? `; first overflowing: ${w.who}` : ''}` }] : []
}

// Labels marked data-oneline (short fixed captions such as the funnel stages)
// must stay on one line: their box is no taller than 1.5 line-heights.
export async function oneLine(page: Page): Promise<Finding[]> {
  const bad = await page.evaluate(() => {
    const out: string[] = []
    for (const el of document.querySelectorAll<HTMLElement>('[data-oneline]')) {
      const cs = getComputedStyle(el)
      const lh = parseFloat(cs.lineHeight) || parseFloat(cs.fontSize) * 1.5
      if (el.getBoundingClientRect().height > lh * 1.5) out.push(`"${(el.textContent ?? '').trim().slice(0, 20)}"`)
    }
    return out
  })
  return bad.map((d): Finding => ({ level: 'fail', check: 'one-line', detail: `${d} wraps onto more than one line` }))
}

// Every health bar must fit its row: inside the viewport, with segments wide enough to see.
export async function healthBars(page: Page): Promise<Finding[]> {
  const bad = await page.evaluate(() => {
    const out: string[] = []
    for (const el of document.querySelectorAll<HTMLElement>('[data-healthbar]')) {
      const b = el.getBoundingClientRect()
      const segs = [...el.querySelectorAll<HTMLElement>('[data-seg]')].filter((x) => x.getBoundingClientRect().width > 0)
      const min = Math.min(...segs.map((x) => x.getBoundingClientRect().width))
      if (b.right > document.documentElement.clientWidth + 1 || b.left < -1) out.push(`bar outside the viewport (${Math.round(b.left)}..${Math.round(b.right)})`)
      else if (segs.length === 0 || min < 3) out.push(`${segs.length} visible segments, narrowest ${min.toFixed(1)}px`)
    }
    return out
  })
  return bad.slice(0, 3).map((d): Finding => ({ level: 'fail', check: 'health-bar', detail: d }))
}

// Clickable elements must be the hit target at their own center (not covered).
export async function notObscured(page: Page): Promise<Finding[]> {
  const bad = await page.evaluate(() => {
    const out: string[] = []
    for (const el of document.querySelectorAll<HTMLElement>('a[href],button,[role=button],input,select')) {
      const r = el.getBoundingClientRect()
      if (r.width === 0 || r.height === 0 || getComputedStyle(el).visibility === 'hidden') continue
      if (r.left + r.width / 2 < 0 || r.top + r.height / 2 < 0 || r.left + r.width / 2 > innerWidth || r.top + r.height / 2 > innerHeight) continue
      const hitAt = () => {
        const b = el.getBoundingClientRect()
        return document.elementFromPoint(b.left + b.width / 2, b.top + b.height / 2)
      }
      let hit = hitAt()
      if (hit && hit !== el && !el.contains(hit)) {
        // Fixed bars cover whatever is scrolled under them; only an element
        // that stays covered once centred in the viewport is really obscured.
        const y0 = scrollY
        el.scrollIntoView({ block: 'center' })
        hit = hitAt()
        scrollTo(0, y0)
      }
      if (hit && hit !== el && !el.contains(hit)) out.push(`${el.tagName.toLowerCase()} "${(el.textContent ?? '').trim().slice(0, 24)}" covered by ${hit.tagName.toLowerCase()}`)
    }
    return out
  })
  return bad.map((d) => ({ level: 'fail', check: 'obscured', detail: d }))
}

export async function axe(page: Page, scenario: Scenario, allow: { rule: string }[]): Promise<Finding[]> {
  if (!AXE_SCENARIOS.includes(scenario)) return []
  const res = await new AxeBuilder({ page }).analyze()
  const skip = new Set(allow.map((a) => a.rule))
  return res.violations
    .filter((v) => (v.impact === 'serious' || v.impact === 'critical') && !skip.has(v.id))
    .map((v) => ({ level: 'fail', check: 'axe', detail: `${v.id}: ${v.nodes[0]?.target.join(' ')} (${v.nodes.length})` }))
}

export async function warnings(page: Page, mobile: boolean): Promise<Finding[]> {
  const w = await page.evaluate((m) => {
    const out: { check: string; detail: string }[] = []
    for (const el of document.querySelectorAll<HTMLElement>('body *')) {
      if (el.children.length === 0 && el.scrollWidth > el.clientWidth + 1 && getComputedStyle(el).textOverflow === 'clip' && getComputedStyle(el).overflow !== 'visible') {
        out.push({ check: 'truncation', detail: `${el.tagName.toLowerCase()} "${(el.textContent ?? '').slice(0, 24)}"` })
      }
      if (m && el.matches('a[href],button,[role=button]')) {
        const r = el.getBoundingClientRect()
        if (r.width > 0 && (r.height < 44 || r.width < 44)) out.push({ check: 'tap-target', detail: `${el.tagName.toLowerCase()} "${(el.textContent ?? '').trim().slice(0, 24)}" ${Math.round(r.width)}x${Math.round(r.height)}` })
      }
    }
    return out
  }, mobile)
  return w.map((x) => ({ level: 'warn', ...x }))
}
