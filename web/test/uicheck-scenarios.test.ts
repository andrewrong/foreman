import { describe, expect, it } from 'vitest'
import { applyScenario, select, type DataSpec } from '../uicheck/scenarios.ts'

const spec: DataSpec = {
  list: '$.data.services',
  ids: ['name'],
  text: ['$.data.services[*].name', '$.data.services[*].detail'],
  number: ['$.data.services[*].health_bad'],
}
const base = () => ({
  keeper: 'kept-outside-the-declared-paths',
  data: {
    total: 2,
    status: 'ok',
    services: [
      { name: 'alpha', detail: 'fine', health_bad: 0, status: 'ok' },
      { name: 'beta', detail: 'bad', health_bad: 3, status: 'problem' },
    ],
  },
})

describe('uicheck scenario mutators', () => {
  it('select walks wildcards and returns one reference per match', () => {
    const refs = select(base(), '$.data.services[*].name')
    expect(refs.map((r) => (r.obj as Record<string, unknown>)[r.key])).toEqual(['alpha', 'beta'])
  })

  it('empty clears the declared list only', () => {
    const out = applyScenario(base(), spec, 'empty')
    expect(out.data.services).toEqual([])
    expect(out.data.total).toBe(2)
    expect(out.data.status).toBe('ok')
    expect(out.keeper).toBe('kept-outside-the-declared-paths')
  })

  it('many grows the list to 200 items with unique ids and untouched enums', () => {
    const out = applyScenario(base(), spec, 'many')
    const names = out.data.services.map((s) => s.name)
    expect(out.data.services).toHaveLength(200)
    expect(new Set(names).size).toBe(200)
    expect(names.slice(0, 2)).toEqual(['alpha', 'beta'])
    expect(names[2]).toBe('alpha-2')
    expect(out.data.services[3]?.status).toBe('problem')
  })

  it('long lengthens only declared text fields tenfold, with CJK and emoji, and leaves enums alone', () => {
    const out = applyScenario(base(), spec, 'long')
    const first = out.data.services[0]!
    expect(first.detail.length).toBeGreaterThanOrEqual(40)
    expect(first.name.startsWith('alpha')).toBe(true)
    expect(first.name.length).toBeGreaterThanOrEqual(50)
    expect(/[一-龥]/.test(first.detail)).toBe(true)
    expect(first.detail).toContain('🚀')
    expect(first.status).toBe('ok')
  })

  it('wide makes declared numbers wide and nothing else', () => {
    const out = applyScenario(base(), spec, 'wide')
    expect(out.data.services[1]?.health_bad).toBe(9999999999)
    expect(out.data.services[0]?.name).toBe('alpha')
    expect(out.data.total).toBe(2)
  })

  it('stress is many, long and wide together and is reproducible', () => {
    const a = applyScenario(base(), spec, 'stress')
    expect(a.data.services).toHaveLength(200)
    expect(a.data.services[0]?.health_bad).toBe(9999999999)
    expect(a.data.services[199]?.detail.length).toBeGreaterThanOrEqual(40)
    expect(JSON.stringify(applyScenario(base(), spec, 'stress'))).toBe(JSON.stringify(a))
  })

  const hist = () => ({
    data: {
      services: [
        { name: 'alpha', episodes: [], checks: [{ at: 't1', ok: true, code: 200 }, { at: 't2', ok: true, code: 200 }] },
        { name: 'beta', episodes: [], checks: [] },
      ],
    },
  })
  const histSpec: DataSpec = { series: ['$.data.services[*].checks'], flags: ['$.data.services[*].checks[*].ok'] }

  it('many grows each non-empty series to 200 points far past what a bar can draw, leaving empty ones empty', () => {
    const out = applyScenario(hist(), histSpec, 'many')
    expect(out.data.services[0]?.checks).toHaveLength(200)
    expect(out.data.services[1]?.checks).toHaveLength(0)
    expect(out.data.services[0]?.checks[199]?.code).toBe(200)
  })

  it('nodata clears the series but keeps the services', () => {
    const out = applyScenario(hist(), histSpec, 'nodata')
    expect(out.data.services.map((s) => s.name)).toEqual(['alpha', 'beta'])
    expect(out.data.services.every((s) => s.checks.length === 0)).toBe(true)
  })

  it('down turns every declared flag false and keeps the points', () => {
    const out = applyScenario(hist(), histSpec, 'down')
    expect(out.data.services[0]?.checks.map((c) => c.ok)).toEqual([false, false])
    expect(out.data.services[0]?.checks[0]?.code).toBe(200)
  })

  it('leaves a spec without series or flags alone under nodata and down', () => {
    expect(applyScenario(base(), spec, 'nodata')).toEqual(base())
    expect(applyScenario(base(), spec, 'down')).toEqual(base())
  })

  it('base returns the data unchanged', () => {
    expect(applyScenario(base(), spec, 'base')).toEqual(base())
  })
})
