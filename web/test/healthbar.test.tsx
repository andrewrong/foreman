import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import history from '../fixtures/services.history.golden.json'
import { richStatusUp, servicesUp, stubApi } from './support/fixtures'
import { mountApp } from './support/mount'

afterEach(() => vi.unstubAllGlobals())

const mount = (hist: unknown | Error, path = '/services') => mountApp(stubApi(richStatusUp, servicesUp, { '/api/services/history': hist }), path)
const bar = async (row: HTMLElement) => within(row).findByRole('img', { name: /健康历史/ })
const segs = (b: HTMLElement) => [...b.querySelectorAll<HTMLElement>('[data-seg]')]
const rowOf = async (name: string) => (await screen.findByRole('link', { name })).closest('li')!

describe('service health bar', () => {
  it('draws one segment per check, oldest left and newest right, grey where there is no data', async () => {
    mount(history)
    const s = segs(await bar(await rowOf('alpha')))
    expect(s.length).toBeGreaterThanOrEqual(36)
    expect(s.slice(-4).map((x) => x.dataset.seg)).toEqual(['ok', 'fail', 'fail', 'ok'])
    expect(s.slice(0, -4).every((x) => x.dataset.seg === 'none')).toBe(true)
  })

  it('shows time, result and the HTTP code or error when a segment is hovered', async () => {
    mount(history)
    const b = await bar(await rowOf('alpha'))
    const s = segs(b)
    await userEvent.hover(s[s.length - 3]!)
    expect(await within(b.parentElement!).findByRole('status')).toHaveTextContent(/\d{2}:\d{2}:\d{2}.*失败.*HTTP 503/)
    await userEvent.hover(s[s.length - 2]!)
    expect(within(b.parentElement!).getByRole('status')).toHaveTextContent(/失败.*connection refused/)
    await userEvent.hover(s[s.length - 1]!)
    expect(within(b.parentElement!).getByRole('status')).toHaveTextContent(/通过.*HTTP 200/)
  })

  it('shows the same detail on tap and says 无数据 for a grey segment', async () => {
    mount(history)
    const b = await bar(await rowOf('alpha'))
    const s = segs(b)
    await userEvent.click(s[s.length - 3]!)
    expect(within(b.parentElement!).getByRole('status')).toHaveTextContent(/HTTP 503/)
    await userEvent.click(s[0]!)
    expect(within(b.parentElement!).getByRole('status')).toHaveTextContent('无数据')
  })

  it('draws an all-grey bar for a service with no checks, and names it so', async () => {
    mount(history)
    const b = await bar(await rowOf('gamma'))
    expect(b).toHaveAccessibleName(/无检测记录/)
    expect(segs(b).every((x) => x.dataset.seg === 'none')).toBe(true)
  })

  it('shows a docker failure with its error text and no HTTP code', async () => {
    mount(history)
    const b = await bar(await rowOf('delta'))
    const s = segs(b)
    expect(s[s.length - 1]!.dataset.seg).toBe('fail')
    await userEvent.hover(s[s.length - 1]!)
    const tip = within(b.parentElement!).getByRole('status')
    expect(tip).toHaveTextContent(/container delta-1 exited/)
    expect(tip).not.toHaveTextContent(/HTTP/)
  })

  it('also sits on the detail page', async () => {
    mount(history, '/services/alpha')
    const b = await screen.findByRole('img', { name: /健康历史/ })
    expect(segs(b).slice(-1)[0]!.dataset.seg).toBe('ok')
  })

  it('keeps only the newest checks that fit and never claims no data for them', async () => {
    const many = Array.from({ length: 300 }, (_, i) => ({ at: new Date(Date.UTC(2026, 11, 17, 0, 0, 0) + i * 60000).toISOString(), ok: i % 7 !== 0, code: 200 }))
    mount({ ...history, data: { ...history.data, services: [{ name: 'alpha', episodes: [], checks: many }] } })
    const s = segs(await bar(await rowOf('alpha')))
    expect(s.some((x) => x.dataset.seg === 'none')).toBe(false)
    expect(s[s.length - 1]!.dataset.seg).toBe(299 % 7 !== 0 ? 'ok' : 'fail')
  })

  it('draws no bar when the history could not be read, instead of a false grey one', async () => {
    mount(new Error('boom'))
    await rowOf('alpha')
    expect(screen.queryByRole('img', { name: /健康历史/ })).not.toBeInTheDocument()
  })
})
