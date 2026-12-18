import { screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { goldenServicesDown, pipelineStatusUp, stubApi } from './support/fixtures'
import { mountApp } from './support/mount'

// The quota block captured live from GET /api/v1/status (task 523).
const live = {
  pause_pct: 90,
  windows: [
    { harness: 'agy', account: 'claude-and-gpt-models', window: '5h', used_pct: 0, resets_at: '0001-01-01T00:00:00Z', measured_at: '2026-12-18T19:00:52.91322+08:00', status: 'allowed', stale: false, using_overage: false },
    { harness: 'agy', account: 'claude-and-gpt-models', window: '7d', used_pct: 79, resets_at: '2026-12-24T08:52:40Z', measured_at: '2026-12-18T19:00:52.91322+08:00', status: 'allowed', stale: false, using_overage: false },
    { harness: 'agy', account: 'gemini-models', window: '7d', used_pct: 100, resets_at: '2026-12-21T07:42:27Z', measured_at: '2026-12-18T19:00:52.91322+08:00', status: 'allowed', stale: false, using_overage: false },
    { harness: 'claude', account: 'default', window: '5h', used_pct: 43, resets_at: '2026-12-18T21:40:00+08:00', measured_at: '2026-12-18T11:08:42.029Z', status: 'allowed', stale: false, overage_status: 'rejected', overage_reason: 'out_of_credits', using_overage: false },
    { harness: 'claude', account: 'default', window: '7d', used_pct: 49, resets_at: '2026-12-22T11:00:00+08:00', measured_at: '2026-12-18T11:08:42.029Z', status: 'allowed', stale: false, overage_status: 'rejected', overage_reason: 'out_of_credits', using_overage: false },
  ],
}

function mount(edit?: (w: typeof live.windows) => void) {
  const st = JSON.parse(JSON.stringify(pipelineStatusUp)) as typeof pipelineStatusUp
  const q = JSON.parse(JSON.stringify(live)) as typeof live
  edit?.(q.windows)
  ;(st.data as unknown as Record<string, unknown>).resources = { quota: q }
  mountApp(stubApi(st, goldenServicesDown, {}), '/')
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date('2026-12-18T11:10:00Z'))
})
afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

const group = (quota: HTMLElement, name: string) => within(quota).getByRole('group', { name })

describe('quota meter shows agy accounts (task 523)', () => {
  it('lists each agy account under its own heading, with only the windows that exist', async () => {
    mount()
    const quota = await screen.findByRole('region', { name: '模型额度' })
    await waitFor(() => expect(within(quota).getByText('Agy · claude-and-gpt-models')).toBeInTheDocument())
    expect(within(quota).getByText('Agy · gemini-models')).toBeInTheDocument()
    const gpt = group(quota, 'Agy · claude-and-gpt-models')
    expect(within(gpt).getByText('0%')).toBeInTheDocument()
    expect(within(gpt).getByText('79%')).toBeInTheDocument()
    const gem = group(quota, 'Agy · gemini-models')
    expect(within(gem).getAllByRole('progressbar')).toHaveLength(1)
    expect(within(gem).queryByText('暂无读数')).not.toBeInTheDocument()
  })

  it('hides the Go zero time instead of showing year 1', async () => {
    mount()
    const quota = await screen.findByRole('region', { name: '模型额度' })
    const gpt = await waitFor(() => group(quota, 'Agy · claude-and-gpt-models'))
    expect(quota).not.toHaveTextContent(/0001|-\d{5,} /)
    expect(within(gpt).getByText('重置时间未知')).toBeInTheDocument()
    expect(within(gpt).getByText(/5 天 21 小时 42 分钟后重置|5 天.*后重置/)).toBeInTheDocument()
  })

  it('renders 100% as exhausted even though the status says allowed', async () => {
    mount()
    const quota = await screen.findByRole('region', { name: '模型额度' })
    const gem = await waitFor(() => group(quota, 'Agy · gemini-models'))
    expect(within(gem).getByText('100%')).toBeInTheDocument()
    expect(within(gem).getByText(/已用尽/)).toBeInTheDocument()
  })

  it('keeps the claude display unchanged', async () => {
    mount()
    const quota = await screen.findByRole('region', { name: '模型额度' })
    await waitFor(() => expect(within(quota).getByText('43%')).toBeInTheDocument())
    expect(within(quota).getByText('49%')).toBeInTheDocument()
    expect(within(quota).getByText(/达到 90% 将暂停派发 · 2 小时 30 分钟后重置/)).toBeInTheDocument()
    expect(within(quota).queryByRole('group', { name: /Claude/ })).not.toBeInTheDocument()
  })

  it('marks a stale agy reading as stale', async () => {
    mount((w) => (w[2]!.stale = true))
    const quota = await screen.findByRole('region', { name: '模型额度' })
    const gem = await waitFor(() => group(quota, 'Agy · gemini-models'))
    expect(within(gem).getByText(/读数已过期/)).toBeInTheDocument()
    expect(within(gem).queryByText(/已用尽/)).not.toBeInTheDocument()
  })
})
