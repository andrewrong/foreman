import { screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { goldenServicesDown, pipelineStatusUp, stubApi, type Reply } from './support/fixtures'
import { mountApp } from './support/mount'

const clone = <T,>(v: T): T => JSON.parse(JSON.stringify(v)) as T

// withUsage adds what foremand's /v1/status carries for the usage card (D-504).
function withUsage(edit: (d: Record<string, unknown>) => void) {
  const st = clone(pipelineStatusUp)
  const d = st.data as unknown as Record<string, unknown>
  const win = (window: string, used_pct: number, resets_at: string) => ({ window, used_pct, resets_at, measured_at: '2026-12-17T09:59:00Z', status: 'allowed', stale: false, using_overage: false })
  d.resources = { quota: { pause_pct: 90, windows: [win('5h', 78, '2026-12-17T12:30:00Z'), win('7d', 40, '2026-12-20T00:00:00Z')] } }
  d.tokens = {
    today_tokens: 1_250_000,
    today_runs: 7,
    top: [
      { req_id: 'R-alpha-1', title: 'Add the export command', tokens: 900_000, runs: 4 },
      { req_id: 'R-beta-2', tokens: 350_000, runs: 3 },
    ],
  }
  edit(d)
  return st
}

function mount(status: Reply) {
  mountApp(stubApi(status, goldenServicesDown, {}), '/')
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date('2026-12-17T10:00:00Z'))
})
afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('usage card on the overview (D-504)', () => {
  it('shows the quota used percent of both windows with its reset, and today tokens with the top requirements', async () => {
    mount(withUsage(() => {}))
    const card = await screen.findByRole('region', { name: '用量' })
    const quota = screen.getByRole('region', { name: '模型额度' })
    await waitFor(() => expect(within(quota).getByText('78%')).toBeInTheDocument())
    expect(within(quota).getByText('40%')).toBeInTheDocument()
    expect(within(quota).getByText(/2 小时 30 分钟后重置/)).toBeInTheDocument()
    expect(within(quota).queryByText(/额度用完/)).not.toBeInTheDocument()
    expect(card).toHaveTextContent('今日 1.25M tokens')
    const links = within(card).getAllByRole('link')
    expect(links.map((a) => a.getAttribute('href'))).toEqual(['/pipeline/R-alpha-1', '/pipeline/R-beta-2'])
    expect(links[0]).toHaveTextContent('Add the export command')
    expect(links[0]).toHaveTextContent('900K')
    expect(links[1]).toHaveTextContent('R-beta-2')
  })

  it('says dispatch is paused until the reset when the daemon reports the D-173 pause', async () => {
    mount(withUsage((d) => (d.quota_pause_until = '2026-12-17T12:31:00Z')))
    const card = await screen.findByRole('region', { name: '模型额度' })
    await waitFor(() => expect(within(card).getByText(/额度用完，暂停派发/)).toBeInTheDocument())
    expect(within(card).getByText(/2 小时 31 分钟后恢复/)).toBeInTheDocument()
  })

  it('does not invent a quota when no reading exists', async () => {
    mount(withUsage((d) => (d.resources = { quota: { pause_pct: 90, windows: [] } })))
    const quota = await screen.findByRole('region', { name: '模型额度' })
    expect(within(quota).getByText('暂无读数')).toBeInTheDocument()
    expect(within(quota).queryByText(/^\d+%$/)).not.toBeInTheDocument()
    expect(screen.getByRole('region', { name: '用量' })).toHaveTextContent('今日 1.25M tokens')
  })

  it('omits the token card for a daemon that sends no tokens', async () => {
    mount(withUsage((d) => { delete d.tokens }))
    await screen.findByRole('region', { name: '服务' })
    expect(screen.queryByRole('region', { name: '用量' })).not.toBeInTheDocument()
  })
})
