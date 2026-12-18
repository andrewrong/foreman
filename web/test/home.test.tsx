import { screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { pipelineStatusUp, servicesUp, stubApi } from './support/fixtures'
import { mountApp } from './support/mount'
import prsBody from './support/prs.json'

const clone = <T,>(v: T): T => JSON.parse(JSON.stringify(v)) as T

// A status with the 5h window at 78/100 used, resetting 2h30 after "now".
function status(edit: (d: Record<string, unknown>) => void = () => {}) {
  const st = clone(pipelineStatusUp)
  const d = st.data as unknown as Record<string, unknown>
  d.resources = {
    models: [
      {
        resource: 'model/claude/main/5h',
        remaining: 22,
        limit: 100,
        resets_at: '2026-12-17T12:30:00Z',
      },
    ],
  }
  edit(d)
  return st
}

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

describe('sidebar quota card and footer (D-513)', () => {
  it('shows the 5h quota percent, a bar with the 90% tick, the pause and reset text', async () => {
    mount()
    const card = await screen.findByRole('region', { name: '5 小时模型额度' })
    await waitFor(() => expect(within(card).getByText('78%')).toBeInTheDocument())
    const bar = within(card).getByRole('progressbar')
    expect(bar).toHaveAttribute('aria-valuenow', '78')
    expect(bar.querySelector('[data-threshold="90"]')).not.toBeNull()
    expect(card).toHaveTextContent('达到 90% 将暂停派发 · 2 小时 30 分钟后重置')
  })

  it('says dispatch is paused once the window is at the pause line', async () => {
    mount(status((d) => ((d.resources as { models: { remaining: number }[] }).models[0]!.remaining = 5)))
    const card = await screen.findByRole('region', { name: '5 小时模型额度' })
    await waitFor(() => expect(within(card).getByText('95%')).toBeInTheDocument())
    expect(card).toHaveTextContent('已达暂停线，暂停派发')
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
  it('draws the quota card with the used/limit, the 90% tick and the reset text', async () => {
    mount()
    const sec = await screen.findByRole('region', { name: '模型额度' })
    await waitFor(() => expect(within(sec).getByText('78%')).toBeInTheDocument())
    expect(sec).toHaveTextContent('共享 5 小时窗口')
    expect(sec).toHaveTextContent('78 / 100')
    expect(sec.querySelector('[data-threshold="90"]')).not.toBeNull()
    expect(sec).toHaveTextContent('达到 90% 将暂停派发 · 2 小时 30 分钟后重置')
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
