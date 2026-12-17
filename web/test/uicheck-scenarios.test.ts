import { describe, expect, it } from 'vitest'
import { applyScenario, select, type DataSpec } from '../uicheck/scenarios.ts'

const spec: DataSpec = {
  list: '$.data.services',
  ids: ['name'],
  text: ['$.data.services[*].name', '$.data.services[*].detail'],
  number: ['$.data.services[*].health_bad'],
  counts: ['$.data.total'],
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

  it('empty clears the declared list and zeroes the declared counts only', () => {
    const out = applyScenario(base(), spec, 'empty')
    expect(out.data.services).toEqual([])
    expect(out.data.total).toBe(0)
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

  it('base returns the data unchanged', () => {
    expect(applyScenario(base(), spec, 'base')).toEqual(base())
  })
})
