// Data scenarios for the browser check (design v2 section 3.2). The mutators only
// touch the paths a page contract declares, so ids, enums, dates and urls stay
// valid and a failure is a real layout fault rather than a broken fixture.

export type Scenario = 'base' | 'empty' | 'many' | 'long' | 'wide' | 'stress' | 'error'

// DataSpec declares which parts of one endpoint's body a scenario may change.
export interface DataSpec {
  list?: string // the array that empty clears and many grows
  ids?: string[] // item fields made unique when many clones an item
  counts?: string[] // totals zeroed together with the list by empty
  text?: string[] // free-text fields lengthened by long
  number?: string[] // numeric fields widened by wide
}

export interface Ref {
  obj: unknown
  key: string | number
}

type Bag = Record<string | number, unknown>

const MANY = 200
const WIDE = 9999999999
const FILLER = ['超长内容🚀', 'overlong-unbroken-token-0123456789abcdefghijklmnopqrstuvwxyz', '混合 text 与 emoji 😀', 'words that wrap normally']

// select returns one reference per value a minimal path matches ($.a.b[*].c).
export function select(root: unknown, path: string): Ref[] {
  let cur: Ref[] = [{ obj: { root }, key: 'root' }]
  for (const seg of path.replace(/^\$\.?/, '').split('.').filter(Boolean)) {
    const star = seg.endsWith('[*]')
    const name = star ? seg.slice(0, -3) : seg
    const next: Ref[] = []
    for (const r of cur) {
      const v = (r.obj as Bag)[r.key]
      if (v === null || typeof v !== 'object') continue
      const child = name ? (v as Bag)[name] : v
      if (star) {
        if (Array.isArray(child)) child.forEach((_, i) => next.push({ obj: child, key: i }))
      } else if (name in (v as Bag)) {
        next.push({ obj: v, key: name })
      }
    }
    cur = next
  }
  return cur
}

const get = (r: Ref) => (r.obj as Bag)[r.key]
const set = (r: Ref, v: unknown) => {
  ;(r.obj as Bag)[r.key] = v
}

function empty(body: unknown, spec: DataSpec) {
  if (spec.list) for (const r of select(body, spec.list)) set(r, [])
  for (const c of spec.counts ?? []) for (const r of select(body, c)) set(r, 0)
}

function many(body: unknown, spec: DataSpec) {
  if (!spec.list) return
  for (const r of select(body, spec.list)) {
    const items = get(r)
    if (!Array.isArray(items) || items.length === 0) continue
    const seed = items.length
    for (let i = seed; i < MANY; i++) {
      const copy = structuredClone(items[i % seed]) as Bag
      for (const id of spec.ids ?? []) {
        const v = copy[id]
        copy[id] = typeof v === 'number' ? v + i : `${String(v)}-${i}`
      }
      items.push(copy)
    }
  }
}

function lengthen(s: string): string {
  let out = s
  let i = 0
  while (out.length < Math.max(40, s.length * 10)) out += ` ${FILLER[i++ % FILLER.length]}`
  return out
}

function long(body: unknown, spec: DataSpec) {
  for (const p of spec.text ?? []) for (const r of select(body, p)) if (typeof get(r) === 'string') set(r, lengthen(get(r) as string))
}

function wide(body: unknown, spec: DataSpec) {
  for (const p of spec.number ?? []) for (const r of select(body, p)) if (typeof get(r) === 'number') set(r, WIDE)
}

// applyScenario returns a mutated copy of body; the input is never changed. The
// error scenario is an HTTP answer, not a body, so the runner handles it.
export function applyScenario<T>(body: T, spec: DataSpec, scenario: Scenario): T {
  const out = structuredClone(body)
  if (scenario === 'empty') empty(out, spec)
  if (scenario === 'many' || scenario === 'stress') many(out, spec)
  if (scenario === 'long' || scenario === 'stress') long(out, spec)
  if (scenario === 'wide' || scenario === 'stress') wide(out, spec)
  return out
}
