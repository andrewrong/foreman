import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { goldenServicesDown, goldenStatusDown, goldenStatusUp, richStatusUp, servicesUp, stubApi, type Reply } from './support/fixtures'
import { mountApp } from './support/mount'

function mount(status: Reply, services: Reply, path = '/') {
  const api = stubApi(status, services)
  mountApp(api, path)
  return api
}

afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('Overview, daemon up', () => {
  it('summarises the services as dots with unknown counted apart from healthy', async () => {
    mount(richStatusUp, servicesUp)
    const section = await screen.findByRole('region', { name: '服务' })
    expect(within(section).getByText('1/4 正常')).toBeInTheDocument()
    const state = (name: string) => within(section).getByRole('link', { name: new RegExp(name) })
    expect(state('alpha')).toHaveTextContent('正常')
    expect(state('beta')).toHaveTextContent('异常')
    expect(state('gamma')).toHaveTextContent('未知')
    expect(state('gamma')).not.toHaveTextContent('正常')
  })

  it('counts legacy requirements by their step stage in the funnel', async () => {
    mount(richStatusUp, servicesUp)
    const sec = await screen.findByRole('region', { name: '流水线' })
    const cell = (label: string) => within(sec).getByText(label).closest('li')!
    // rich fixture (legacy flow): R-401 code, R-402 check, R-403 review, R-404 code
    expect(cell('编码')).toHaveTextContent('2')
    expect(cell('检查')).toHaveTextContent('1')
    expect(cell('评审')).toHaveTextContent('1')
    expect(cell('合并')).toHaveTextContent('0')
  })

  it('lists the open asks for the owner in the attention list', async () => {
    mount(richStatusUp, servicesUp)
    const asks = await screen.findByRole('region', { name: '需要你处理' })
    expect(within(asks).getByText(/R-404/)).toBeInTheDocument()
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
    const sec = await screen.findByRole('region', { name: '流水线' })
    expect(within(sec).getByText('编码')).toBeInTheDocument()
    expect(screen.getByRole('heading', { level: 1, name: '总览' })).toBeInTheDocument()
  })
})

describe('Overview, daemon down', () => {
  it('shows the offline banner, no requirement data, and still the keeper files', async () => {
    mount(goldenStatusDown, goldenServicesDown)
    const banner = await screen.findByRole('alert')
    expect(banner).toHaveTextContent('foremand 离线')
    const section = screen.getByRole('region', { name: '服务' })
    expect(within(section).getByText('beta')).toBeInTheDocument()
    const pipe = screen.getByRole('region', { name: '流水线' })
    expect(within(pipe).getByText(/无数据/)).toBeInTheDocument()
    expect(within(pipe).queryByText('编码')).not.toBeInTheDocument()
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
    await screen.findByRole('region', { name: '服务' })
    await waitFor(() => expect(screen.queryByText('加载中…')).not.toBeInTheDocument())
    const before = api.calls.length
    await userEvent.click(screen.getByRole('button', { name: '刷新' }))
    await waitFor(() => expect(api.calls.length).toBe(before + 4))
    expect(api.calls.slice(before).sort()).toEqual(['/api/prs', '/api/services', '/api/v1/status', '/api/v1/web-audit'])
  })

  it('refetches every 30 seconds and stops after unmount', async () => {
    vi.useFakeTimers()
    const api = stubApi(richStatusUp, servicesUp)
    const { unmount } = mountApp(api)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0)
    })
    expect(screen.getByRole('region', { name: '服务' })).toBeInTheDocument()
    const before = api.calls.length
    await act(async () => {
      await vi.advanceTimersByTimeAsync(29_000)
    })
    expect(api.calls.length).toBe(before)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2_000)
    })
    expect(api.calls.length).toBe(before + 4)
    unmount()
    await vi.advanceTimersByTimeAsync(60_000)
    expect(api.calls.length).toBe(before + 4)
  })
})

describe('routes', () => {
  it.each([
    ['/nope', '未找到'],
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
