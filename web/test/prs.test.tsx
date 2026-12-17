import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { richStatusUp, servicesUp, stubApi } from './support/fixtures'
import { mountApp } from './support/mount'
import prsBody from './support/prs.json'

function mount(prs: unknown) {
  mountApp(stubApi(richStatusUp, servicesUp, { '/api/prs': prs }), '/prs')
}

afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('PR page', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-17T10:00:00Z'))
  })

  it('shows open PRs of all projects with state, ci, review and requirement', async () => {
    mount(prsBody)
    const list = await screen.findByRole('list', { name: 'PR 列表' })
    expect(within(list).getAllByRole('listitem')).toHaveLength(2)
    const r12 = within(list).getByText('Add cache layer').closest('li')!
    expect(within(r12).getByText(/alpha #12/)).toBeInTheDocument()
    expect(within(r12).getByText(/R-401/)).toBeInTheDocument()
    expect(within(r12).getByText('CI 进行中')).toBeInTheDocument()
    expect(within(r12).getByText('待评审')).toBeInTheDocument()
    expect(within(r12).getByRole('link', { name: /#12/ })).toHaveAttribute('href', 'https://github.com/acme/alpha/pull/12')
    const r11 = within(list).getByText('Draft refactor').closest('li')!
    expect(within(r11).getByText('草稿')).toBeInTheDocument()
    expect(within(r11).getByText('CI 失败')).toBeInTheDocument()
  })

  it('filters by merged and closed', async () => {
    mount(prsBody)
    await screen.findByRole('list', { name: 'PR 列表' })
    await userEvent.click(screen.getByRole('button', { name: /已合并/ }))
    let list = screen.getByRole('list', { name: 'PR 列表' })
    expect(within(list).getByText('Fix parser')).toBeInTheDocument()
    expect(within(list).queryByText('Add cache layer')).not.toBeInTheDocument()
    expect(within(list).getByText('已通过')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: /已关闭/ }))
    list = screen.getByRole('list', { name: 'PR 列表' })
    expect(within(list).getByText('Abandoned idea')).toBeInTheDocument()
    expect(within(list).getByText('要求修改')).toBeInTheDocument()
  })

  it('narrows to one project and explains a failed sync without the raw error', async () => {
    mount(prsBody)
    await screen.findByRole('list', { name: 'PR 列表' })
    expect(screen.getByText(/beta 同步暂时失败，显示的是 1 小时前的数据/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: /^beta/ }))
    expect(screen.getByText('没有符合条件的 PR')).toBeInTheDocument()
    expect(document.body).not.toHaveTextContent(/rate limited until 10:30/)
  })

  it('says nothing is known when the endpoint fails, never an empty list', async () => {
    mount(new Error('boom'))
    expect(await screen.findByRole('alert')).toHaveTextContent('PR 数据暂时读不到')
    expect(screen.queryByRole('list', { name: 'PR 列表' })).not.toBeInTheDocument()
  })

  it('shows unknown enum values as they come and never links a non-https url', async () => {
    const body = structuredClone(prsBody)
    body.data.projects[0]!.prs[0]!.ci = 'weird'
    body.data.projects[0]!.prs[0]!.url = 'javascript:alert(1)'
    mount(body)
    const list = await screen.findByRole('list', { name: 'PR 列表' })
    const r12 = within(list).getByText('Add cache layer').closest('li')!
    expect(within(r12).getByText('weird')).toBeInTheDocument()
    expect(within(r12).queryByRole('link')).not.toBeInTheDocument()
  })
})
