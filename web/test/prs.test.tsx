import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { App } from '../src/App'
import { richStatusUp, servicesUp } from './support/fixtures'
import prsBody from './support/prs.json'

function mount(prs: unknown) {
  const reply = (b: unknown) => Promise.resolve(new Response(JSON.stringify(b), { status: 200, headers: { 'Content-Type': 'application/json' } }))
  vi.stubGlobal(
    'fetch',
    vi.fn((input: RequestInfo | URL) => {
      const url = String(input)
      if (url === '/api/prs') return prs instanceof Error ? Promise.reject(prs) : reply(prs)
      if (url === '/api/v1/status') return reply(richStatusUp)
      if (url === '/api/services') return reply(servicesUp)
      return Promise.resolve(new Response('nf', { status: 404 }))
    }),
  )
  render(
    <MemoryRouter initialEntries={['/prs']}>
      <App />
    </MemoryRouter>,
  )
}

afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('PR page', () => {
  it('shows open PRs of the first project with state, ci, review and requirement', async () => {
    mount(prsBody)
    const list = await screen.findByRole('list', { name: 'alpha 的 PR' })
    expect(within(list).getAllByRole('listitem')).toHaveLength(2)
    const r12 = within(list).getByText('Add cache layer').closest('li')!
    expect(within(r12).getByText('#12')).toBeInTheDocument()
    expect(within(r12).getByText('R-401')).toBeInTheDocument()
    expect(within(r12).getByText('CI 进行中')).toBeInTheDocument()
    expect(within(r12).getByText('待评审')).toBeInTheDocument()
    expect(within(r12).getByRole('link', { name: 'GitHub' })).toHaveAttribute('href', 'https://github.com/acme/alpha/pull/12')
    const r11 = within(list).getByText('Draft refactor').closest('li')!
    expect(within(r11).getByText('草稿')).toBeInTheDocument()
    expect(within(r11).getByText('CI 失败')).toBeInTheDocument()
  })

  it('filters by merged and closed', async () => {
    mount(prsBody)
    await screen.findByRole('list', { name: 'alpha 的 PR' })
    await userEvent.click(screen.getByRole('button', { name: /已合并/ }))
    let list = screen.getByRole('list', { name: 'alpha 的 PR' })
    expect(within(list).getByText('Fix parser')).toBeInTheDocument()
    expect(within(list).queryByText('Add cache layer')).not.toBeInTheDocument()
    expect(within(list).getByText('已通过')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: /已关闭/ }))
    list = screen.getByRole('list', { name: 'alpha 的 PR' })
    expect(within(list).getByText('Abandoned idea')).toBeInTheDocument()
    expect(within(list).getByText('要求修改')).toBeInTheDocument()
  })

  it('switches project tab and shows the sync error with the sync age', async () => {
    mount(prsBody)
    await screen.findByRole('list', { name: 'alpha 的 PR' })
    await userEvent.click(screen.getByRole('tab', { name: 'beta' }))
    expect(screen.getByText(/rate limited until 10:30/)).toBeInTheDocument()
    expect(screen.getByText(/同步于/)).toBeInTheDocument()
    expect(screen.getByText('没有符合条件的 PR。')).toBeInTheDocument()
  })

  it('says nothing is known when the endpoint fails, never an empty list', async () => {
    mount(new Error('boom'))
    expect(await screen.findByText(/无数据/)).toBeInTheDocument()
    expect(screen.queryByRole('tab')).not.toBeInTheDocument()
  })

  it('shows unknown enum values as they come and never links a non-https url', async () => {
    const body = structuredClone(prsBody)
    body.data.projects[0]!.prs[0]!.ci = 'weird'
    body.data.projects[0]!.prs[0]!.url = 'javascript:alert(1)'
    mount(body)
    const list = await screen.findByRole('list', { name: 'alpha 的 PR' })
    const r12 = within(list).getByText('Add cache layer').closest('li')!
    expect(within(r12).getByText('weird')).toBeInTheDocument()
    expect(within(r12).queryByRole('link')).not.toBeInTheDocument()
  })
})
