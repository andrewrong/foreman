import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import history from '../fixtures/services.history.golden.json'
import { richStatusUp, servicesUp, stubApi } from './support/fixtures'
import { mountApp } from './support/mount'

function mount(historyBody: unknown | Error, path = '/services') {
  const withVersion = {
    ...servicesUp,
    data: { ...servicesUp.data, services: servicesUp.data.services.map((s) => (s.name === 'alpha' ? { ...s, version: 'abc1234def' } : s)) },
  }
  mountApp(stubApi(richStatusUp, withVersion, { '/api/services/history': historyBody }), path)
}

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('Services page', () => {
  const row = async (name: string) => (await screen.findByRole('link', { name })).closest('li')!

  it('shows each service row with project, way, health, version and last deploy', async () => {
    mount(history)
    const alpha = await row('alpha')
    expect(within(alpha).getByText('正常')).toBeInTheDocument()
    expect(within(alpha).getByText('abc1234def')).toBeInTheDocument()
    expect(within(alpha).getByText(/部署成功/)).toBeInTheDocument()
    const delta = await row('delta')
    expect(within(delta).getByText(/acme\/delta/)).toBeInTheDocument()
    expect(within(delta).getByText(/docker/)).toBeInTheDocument()
    expect(within(delta).getByText('宕机')).toBeInTheDocument()
    const gamma = await row('gamma')
    expect(within(gamma).getByText('未知')).toBeInTheDocument()
    expect(within(gamma).queryByText('正常')).not.toBeInTheDocument()
  })

  it('lists failure episodes newest first on the detail page, open ones marked ongoing', async () => {
    mount(history, '/services/delta')
    expect(await screen.findByRole('heading', { level: 1, name: 'delta' })).toBeInTheDocument()
    const sec = await screen.findByRole('region', { name: '故障历史' })
    const rows = await within(sec).findAllByRole('listitem')
    expect(rows).toHaveLength(2)
    expect(within(rows[0]!).getByText('进行中')).toBeInTheDocument()
    expect(within(rows[0]!).getByText(/container delta-1 exited/)).toBeInTheDocument()
    expect(within(rows[1]!).getByText(/outside the window/)).toBeInTheDocument()
    expect(within(rows[1]!).queryByText('进行中')).not.toBeInTheDocument()
  })

  it('says a healthy service had no failures in the window', async () => {
    mount(history, '/services/alpha')
    expect(await screen.findByText('近 7 天无故障')).toBeInTheDocument()
  })

  it('renders the episodes in the order the server sent them', async () => {
    const [open, old] = history.data.services[2]!.episodes
    mount({ ...history, data: { ...history.data, services: [{ name: 'delta', episodes: [old, open] }] } }, '/services/delta')
    const sec = await screen.findByRole('region', { name: '故障历史' })
    const rows = await within(sec).findAllByRole('listitem')
    expect(within(rows[0]!).getByText(/outside the window/)).toBeInTheDocument()
    expect(within(rows[1]!).getByText('进行中')).toBeInTheDocument()
  })

  it('says history is unavailable instead of claiming no failures', async () => {
    mount(new Error('boom'), '/services/alpha')
    await waitFor(() => expect(screen.getByText(/历史不可用/)).toBeInTheDocument())
    expect(screen.queryByText('近 7 天无故障')).not.toBeInTheDocument()
  })

  it('is linked from the overview service list to its detail page', async () => {
    mount(history, '/')
    const section = await screen.findByRole('region', { name: '服务' })
    await userEvent.click(within(section).getByRole('link', { name: /alpha/ }))
    expect(await screen.findByRole('heading', { level: 1, name: 'alpha' })).toBeInTheDocument()
  })
})
