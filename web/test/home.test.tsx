import { screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { pipelineStatusUp, servicesUp, stubApi } from './support/fixtures'
import { mountApp } from './support/mount'
import prsBody from './support/prs.json'

const clone = <T,>(v: T): T => JSON.parse(JSON.stringify(v)) as T

// quotaWin is one window as /v1/status resources.quota carries it (D-515).
const quotaWin = (window: string, used_pct: number, resets_at: string, extra: Record<string, unknown> = {}) => ({
  window,
  used_pct,
  resets_at,
  measured_at: '2026-12-17T09:58:00Z',
  status: 'allowed',
  stale: false,
  using_overage: false,
  ...extra,
})

// A status with the 5h window at 78% used, resetting 2h30 after "now", and the
// 7d window at 41%; the daemon says it pauses at 85% (not the old 90).
function status(edit: (d: Record<string, unknown>) => void = () => {}) {
  const st = clone(pipelineStatusUp)
  const d = st.data as unknown as Record<string, unknown>
  d.resources = {
    quota: {
      pause_pct: 85,
      windows: [quotaWin('5h', 78, '2026-12-17T12:30:00Z'), quotaWin('7d', 41, '2026-12-20T10:00:00Z')],
    },
  }
  edit(d)
  return st
}

type Q = { windows: { used_pct: number }[] }
const quotaOf = (d: Record<string, unknown>) => (d.resources as { quota: Q }).quota

function mount(st = status(), services: unknown = servicesUp) {
  mountApp(stubApi(st, services, { '/api/prs': prsBody }), '/')
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date('2026-12-17T10:00:00Z'))
})
afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('sidebar quota card and footer (D-513, D-515)', () => {
  it('shows both windows with percent, reset, and the pause line the daemon sends', async () => {
    mount()
    const card = await screen.findByRole('region', { name: '侧栏模型额度' })
    await waitFor(() => expect(within(card).getByText('78%')).toBeInTheDocument())
    expect(within(card).getByText('41%')).toBeInTheDocument()
    const bars = within(card).getAllByRole('progressbar')
    expect(bars.map((b) => b.getAttribute('aria-valuenow'))).toEqual(['78', '41'])
    expect(bars[0]!.querySelector('[data-threshold="85"]')).not.toBeNull()
    expect(card).toHaveTextContent('达到 85% 将暂停派发 · 2 小时 30 分钟后重置')
    expect(card).toHaveTextContent('7 天')
  })

  it('says dispatch is paused once a window is at the pause line', async () => {
    mount(status((d) => (quotaOf(d).windows[0]!.used_pct = 95)))
    const card = await screen.findByRole('region', { name: '侧栏模型额度' })
    await waitFor(() => expect(within(card).getByText('95%')).toBeInTheDocument())
    expect(card).toHaveTextContent('已达暂停线，暂停派发')
  })

  it('marks a stale reading with how old it is instead of presenting it as current', async () => {
    mount(status((d) => Object.assign(quotaOf(d).windows[0]!, { stale: true, measured_at: '2026-12-17T07:00:00Z' })))
    const card = await screen.findByRole('region', { name: '侧栏模型额度' })
    await waitFor(() => expect(card).toHaveTextContent('读数已过期，取自 3 小时前'))
  })

  it('shows a window past its reset as reset and waiting for a new reading, not the old percent (D-527)', async () => {
    mount(status((d) => Object.assign(quotaOf(d).windows[0]!, { stale: true, reset: true, resets_at: '2026-12-17T09:40:00Z', measured_at: '2026-12-17T09:30:00Z' })))
    const card = await screen.findByRole('region', { name: '侧栏模型额度' })
    await waitFor(() => expect(card).toHaveTextContent('已重置，等待新读数'))
    expect(within(card).queryByText('78%')).not.toBeInTheDocument()
    expect(card).not.toHaveTextContent('读数已过期')
    expect(within(card).getByText('41%')).toBeInTheDocument()
  })

  it('says there is no reading, and that none was ever taken, when the daemon sends no windows', async () => {
    mount(status((d) => (d.resources = { quota: { pause_pct: 90, windows: [] } })))
    const card = await screen.findByRole('region', { name: '侧栏模型额度' })
    await waitFor(() => expect(card).toHaveTextContent('暂无读数'))
    expect(card).toHaveTextContent('尚未取得过读数')
    expect(within(card).queryByText(/%/)).not.toBeInTheDocument()
  })

  it('says a window has no reading, with when the last one was taken, when only the other window is known', async () => {
    mount(status((d) => (quotaOf(d).windows = [quotaOf(d).windows[1]!] as never)))
    const card = await screen.findByRole('region', { name: '侧栏模型额度' })
    await waitFor(() => expect(within(card).getByText('41%')).toBeInTheDocument())
    expect(card).toHaveTextContent('5 小时')
    expect(card).toHaveTextContent('暂无读数')
  })

  it('writes the daemon build and that it is online in the footer', async () => {
    mount()
    const foot = await screen.findByText(/foremand/)
    await waitFor(() => expect(foot).toHaveTextContent('foremand test · 在线'))
  })

  it('draws a line icon on every nav item', async () => {
    mount()
    const nav = await screen.findByRole('navigation', { name: '主导航' })
    for (const a of within(nav).getAllByRole('link')) expect(a.querySelector('svg')).not.toBeNull()
  })
})

describe('overview alert rows (D-513)', () => {
  it('titles a problem service "<name>：<problem>" with its detail, an icon and a chevron', async () => {
    mount()
    const att = await screen.findByRole('region', { name: '需要你处理' })
    const row = within(att).getByRole('link', { name: /beta：/ })
    expect(row).toHaveTextContent('beta：错误激增')
    expect(row).toHaveTextContent('errors in the log')
    expect(row.querySelector('[data-icon="alert"]')).not.toBeNull()
    expect(row.querySelector('[data-icon="chevron"]')).not.toBeNull()
  })

  it('uses the disk icon for a disk problem', async () => {
    const svc = clone(servicesUp)
    svc.data.services[1]!.problems = [
      {
        key: 'disk_low',
        detail: 'data volume 94% full',
        since: '2026-12-16T10:00:00Z',
      },
    ]
    mount(status(), svc)
    const att = await screen.findByRole('region', { name: '需要你处理' })
    const row = within(att).getByRole('link', { name: /beta：/ })
    expect(row).toHaveTextContent('beta：磁盘将满')
    expect(row.querySelector('[data-icon="disk"]')).not.toBeNull()
  })
})

describe('overview grid (D-513)', () => {
  it('draws the quota card with both windows, the daemon pause tick and the reset text', async () => {
    mount()
    const sec = await screen.findByRole('region', { name: '模型额度' })
    await waitFor(() => expect(within(sec).getByText('78%')).toBeInTheDocument())
    expect(within(sec).getByText('41%')).toBeInTheDocument()
    expect(sec).toHaveTextContent('5 小时 / 7 天窗口')
    expect(sec.querySelector('[data-threshold="85"]')).not.toBeNull()
    expect(sec.querySelector('[data-threshold="90"]')).toBeNull()
    expect(sec).toHaveTextContent('达到 85% 将暂停派发 · 2 小时 30 分钟后重置')
  })

  it('counts the in-flight requirements and the five stage tiles', async () => {
    mount()
    const sec = await screen.findByRole('region', { name: '流水线' })
    expect(sec).toHaveTextContent('3 个需求进行中')
    const tile = (label: string) => within(sec).getByText(label).closest('li')!
    // golden: coding 1, checking 1, reviewing 0, ci_wait 1 (counted under 合并)
    expect(tile('编码')).toHaveTextContent('1')
    expect(tile('检查')).toHaveTextContent('1')
    expect(tile('评审')).toHaveTextContent('0')
    expect(tile('合并')).toHaveTextContent('1')
    // there is no deploy phase on the wire: never a made-up number
    expect(tile('部署')).toHaveTextContent('—')
  })

  it('summarises the open PRs by CI state and by who created them', async () => {
    mount()
    const sec = await screen.findByRole('region', { name: '项目 PR' })
    await waitFor(() => expect(sec).toHaveTextContent('2 个 open'))
    expect(sec).toHaveTextContent('CI 失败 1')
    expect(sec).toHaveTextContent('CI 运行中 1')
    expect(sec).toHaveTextContent('CI 通过 0')
    expect(sec).toHaveTextContent('其中 foreman 创建 1 个，人工 1 个')
  })
})

describe('recent activity feed (D-513)', () => {
  it('lists runs, deploys and merged PRs newest first, each with a relative time', async () => {
    const svc = clone(servicesUp)
    svc.data.services[0]!.last_deploy!.time = '2026-12-17T08:00:00Z'
    mount(status(), svc)
    const feed = await screen.findByRole('region', { name: '最近动态' })
    await waitFor(() => expect(within(feed).getAllByRole('listitem').length).toBeGreaterThan(1))
    const rows = within(feed).getAllByRole('listitem')
    expect(rows[0]).toHaveTextContent('5 分钟前')
    expect(rows[0]).toHaveTextContent('R-alpha-2 最近运行')
    const deploy = rows.find((r) => r.textContent?.includes('alpha 部署 ok'))!
    expect(deploy).toHaveTextContent('2 小时前')
    expect(rows.indexOf(deploy)).toBeLessThan(rows.findIndex((r) => r.textContent?.includes('PR #10')))
    expect(feed).toHaveTextContent('PR #10 已合并')
    expect(feed).toHaveTextContent('Fix parser')
  })
})
