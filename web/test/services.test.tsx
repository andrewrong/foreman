import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { App } from '../src/App'
import history from '../fixtures/services.history.golden.json'
import { richStatusUp, servicesUp, stubApi } from './support/fixtures'

// Services pulls its own endpoint, so the shared stub is wrapped, not edited.
function mount(historyBody: unknown | Error, path = '/services') {
  const withVersion = {
    ...servicesUp,
    data: { ...servicesUp.data, services: servicesUp.data.services.map((s) => (s.name === 'alpha' ? { ...s, version: 'abc1234def' } : s)) },
  }
  const api = stubApi(richStatusUp, withVersion)
  const calls: string[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn((input: RequestInfo | URL) => {
      const url = String(input)
      calls.push(url)
      if (url === '/api/services/history')
        return historyBody instanceof Error
          ? Promise.reject(historyBody)
          : Promise.resolve(new Response(JSON.stringify(historyBody), { status: 200 }))
      return api.fn(input)
    }),
  )
  render(
    <MemoryRouter initialEntries={[path]}>
      <App />
    </MemoryRouter>,
  )
  return calls
}

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('Services page', () => {
  it('shows each service with project, way, health since when, version and last deploy', async () => {
    mount(history)
    const alpha = (await screen.findByText('alpha')).closest('article')!
    expect(within(alpha).getByText('正常')).toBeInTheDocument()
    expect(within(alpha).getByText('abc1234def')).toBeInTheDocument()
    expect(within(alpha).getByText(/部署成功/)).toBeInTheDocument()
    const delta = screen.getByText('delta').closest('article')!
    expect(within(delta).getByText('acme/delta')).toBeInTheDocument()
    expect(within(delta).getAllByText('docker')[0]).toBeInTheDocument() // the way badge, then the episode source
    expect(within(delta).getByText('宕机')).toBeInTheDocument()
    expect(within(delta).getAllByText(/container delta-1 exited/).length).toBeGreaterThan(0) // the live detail and the open episode
    expect(within(delta).getByText(/自 /)).toBeInTheDocument()
    const gamma = screen.getByText('gamma').closest('article')!
    expect(within(gamma).getByText('未知')).toBeInTheDocument()
    expect(within(gamma).queryByText('正常')).not.toBeInTheDocument()
  })

  it('lists failure episodes newest first, open ones marked ongoing', async () => {
    mount(history)
    const delta = (await screen.findByText('delta')).closest('article')!
    const rows = await within(delta).findAllByRole('listitem')
    expect(rows).toHaveLength(2)
    expect(within(rows[0]!).getByText('进行中')).toBeInTheDocument()
    expect(within(rows[0]!).getByText(/container delta-1 exited/)).toBeInTheDocument()
    expect(within(rows[1]!).getByText(/outside the window/)).toBeInTheDocument()
    expect(within(rows[1]!).queryByText('进行中')).not.toBeInTheDocument()
    const alpha = screen.getByText('alpha').closest('article')!
    expect(within(alpha).getByText('近 7 天无故障')).toBeInTheDocument()
  })

  it('renders the episodes in the order the server sent them', async () => {
    const [open, old] = history.data.services[2]!.episodes
    mount({ ...history, data: { ...history.data, services: [{ name: 'delta', episodes: [old, open] }] } })
    const delta = (await screen.findByText('delta')).closest('article')!
    const rows = await within(delta).findAllByRole('listitem')
    expect(within(rows[0]!).getByText(/outside the window/)).toBeInTheDocument()
    expect(within(rows[1]!).getByText('进行中')).toBeInTheDocument()
  })

  it('says history is unavailable instead of claiming no failures', async () => {
    mount(new Error('boom'))
    const alpha = (await screen.findByText('alpha')).closest('article')!
    await waitFor(() => expect(within(alpha).getByText(/历史不可用/)).toBeInTheDocument())
    expect(within(alpha).queryByText('近 7 天无故障')).not.toBeInTheDocument()
  })

  it('is linked from the overview service list', async () => {
    mount(history, '/')
    const section = await screen.findByRole('region', { name: '服务' })
    await userEvent.click(within(section).getByRole('link', { name: /alpha/ }))
    expect(await screen.findByRole('heading', { name: '服务' })).toBeInTheDocument()
  })
})
