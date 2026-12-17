import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { App } from '../src/App'
import { goldenServicesDown, goldenStatusDown, goldenStatusUp, richStatusUp, servicesUp, stubApi, type Reply } from './support/fixtures'

function mount(status: Reply, services: Reply, path = '/') {
  const api = stubApi(status, services)
  vi.stubGlobal('fetch', vi.fn(api.fn))
  render(
    <MemoryRouter initialEntries={[path]}>
      <App />
    </MemoryRouter>,
  )
  return api
}

afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('Overview, daemon up', () => {
  it('summarises the services with unknown counted apart from healthy', async () => {
    mount(richStatusUp, servicesUp)
    const section = await screen.findByRole('region', { name: '服务' })
    expect(within(section).getByText('1 正常 · 1 异常 · 1 未知')).toBeInTheDocument()
    const alpha = within(section).getByText('alpha').closest('li')!
    const gamma = within(section).getByText('gamma').closest('li')!
    const beta = within(section).getByText('beta').closest('li')!
    expect(within(alpha).getByText('正常')).toBeInTheDocument()
    expect(within(beta).getByText('异常')).toBeInTheDocument()
    expect(within(beta).getByText(/errors in the log/)).toBeInTheDocument()
    expect(within(gamma).getByText('未知')).toBeInTheDocument()
    expect(within(gamma).queryByText('正常')).not.toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('groups requirements by stage and highlights problems and holds', async () => {
    mount(richStatusUp, servicesUp)
    const code = await screen.findByRole('region', { name: '阶段 code' })
    expect(within(code).getByText('R-401')).toBeInTheDocument()
    expect(within(code).getByText('Add cache layer')).toBeInTheDocument()
    expect(within(code).getByText('R-404')).toBeInTheDocument()
    const review = screen.getByRole('region', { name: '阶段 review' })
    const r403 = within(review).getByText('R-403').closest('li')!
    expect(r403).toHaveAttribute('data-tone', 'fail')
    expect(within(r403).getByText('rescue')).toBeInTheDocument()
    expect(within(r403).getByText(/review loop exceeded/)).toBeInTheDocument()
    const r404 = within(code).getByText('R-404').closest('li')!
    expect(r404).toHaveAttribute('data-tone', 'wait')
    const check = screen.getByRole('region', { name: '阶段 check' })
    expect(within(check).getByText('R-402').closest('li')).toHaveAttribute('data-tone', 'mute')
    expect(within(code).getByText('R-401').closest('li')).toHaveAttribute('data-tone', 'run')
  })

  it('lists the open asks for the owner', async () => {
    mount(richStatusUp, servicesUp)
    const asks = await screen.findByRole('region', { name: '待你处理' })
    expect(within(asks).getByText('R-404')).toBeInTheDocument()
    expect(within(asks).getByText('Pick the storage engine')).toBeInTheDocument()
  })

  it('shows recent failures: rejected drafts, run notes, failed deploys', async () => {
    const failing = structuredClone(servicesUp)
    failing.data.services[0]!.last_deploy!.result = 'failed'
    mount(richStatusUp, failing)
    const box = await screen.findByRole('region', { name: '近期失败' })
    expect(within(box).getByText(/draft-cache\.md/)).toBeInTheDocument()
    expect(within(box).getByText(/acceptance criteria missing/)).toBeInTheDocument()
    expect(within(box).getByText(/bad_result: reviewer returned no verdict/)).toBeInTheDocument()
    expect(within(box).getByText(/alpha/)).toBeInTheDocument()
  })

  it('lists failures newest first, each with its relative time', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-17T04:30:00Z'))
    const failing = structuredClone(servicesUp)
    failing.data.services[0]!.last_deploy!.result = 'failed'
    mount(richStatusUp, failing)
    const box = await screen.findByRole('region', { name: '近期失败' })
    const rows = within(box).getAllByRole('listitem')
    expect(rows).toHaveLength(3)
    expect(rows[0]).toHaveTextContent(/draft-cache\.md.*2 小时前/)
    expect(rows[1]).toHaveTextContent(/R-403.*3 小时前/)
    expect(rows[2]).toHaveTextContent(/alpha.*20 小时前/)
  })

  it('renders the sparse golden status without crashing', async () => {
    mount(goldenStatusUp, servicesUp)
    expect(await screen.findByText('R-1')).toBeInTheDocument()
  })
})

describe('Overview, daemon down', () => {
  it('shows the offline banner, no requirement data, and still the keeper files', async () => {
    mount(goldenStatusDown, goldenServicesDown)
    const banner = await screen.findByRole('alert')
    expect(banner).toHaveTextContent('foremand 离线')
    const section = screen.getByRole('region', { name: '服务' })
    expect(within(section).getByText('beta')).toBeInTheDocument()
    const reqs = screen.getByRole('region', { name: '需求' })
    expect(within(reqs).getByText(/无数据/)).toBeInTheDocument()
    expect(within(reqs).queryByText('0')).not.toBeInTheDocument()
  })

  it('never shows healthy when the backend itself cannot be reached', async () => {
    mount(new Error('network down'), new Error('network down'))
    const banner = await screen.findByRole('alert')
    expect(banner).toHaveTextContent('无法连接')
    expect(screen.queryByText('正常')).not.toBeInTheDocument()
  })
})

describe('refresh', () => {
  it('refetches on the refresh button', async () => {
    const api = mount(richStatusUp, servicesUp)
    await screen.findByText('R-401')
    const before = api.calls.length
    await userEvent.click(screen.getByRole('button', { name: '刷新' }))
    await waitFor(() => expect(api.calls.length).toBe(before + 2))
    expect(api.calls.slice(before).sort()).toEqual(['/api/services', '/api/v1/status'])
  })

  it('refetches every 30 seconds and stops after unmount', async () => {
    vi.useFakeTimers()
    const api = stubApi(richStatusUp, servicesUp)
    vi.stubGlobal('fetch', vi.fn(api.fn))
    const { unmount } = render(
      <MemoryRouter>
        <App />
      </MemoryRouter>,
    )
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0)
    })
    expect(screen.getByText('R-401')).toBeInTheDocument()
    const before = api.calls.length
    await act(async () => {
      await vi.advanceTimersByTimeAsync(29_000)
    })
    expect(api.calls.length).toBe(before)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2_000)
    })
    expect(api.calls.length).toBe(before + 2)
    unmount()
    await vi.advanceTimersByTimeAsync(60_000)
    expect(api.calls.length).toBe(before + 2)
  })
})

describe('routes', () => {
  it.each([
    ['/pipeline', '流水线'],
    ['/prs', 'PR'],
    ['/services', '服务'],
  ])('%s is a placeholder page', async (path, title) => {
    mount(richStatusUp, servicesUp, path)
    expect(await screen.findByRole('heading', { level: 1, name: title })).toBeInTheDocument()
    expect(screen.getByText(/尚未实现/)).toBeInTheDocument()
  })

  it('navigates from the nav', async () => {
    mount(richStatusUp, servicesUp)
    await userEvent.click(screen.getAllByRole('link', { name: /流水线/ })[0]!)
    expect(await screen.findByRole('heading', { level: 1, name: '流水线' })).toBeInTheDocument()
  })
})
