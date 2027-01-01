import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { envelope, goldenServicesDown, pipelineStatusUp, recentUp, requirementUp, stubApi, type Reply } from './support/fixtures'
import { mountApp } from './support/mount'

function mount(path: string, status: Reply = pipelineStatusUp, extra: Record<string, Reply> = {}) {
  const api = stubApi(status, goldenServicesDown, { '/api/v1/requirements/recent': recentUp, ...extra })
  mountApp(api, path)
  return api
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date('2026-12-17T10:00:00Z'))
})
afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

// The blueprint flow has no steps rows, so state is never "running": a
// requirement is running when a live session works on it (D-497).
describe('Overview running count', () => {
  it('counts the in-flight requirements by stage', async () => {
    mount('/')
    const sec = await screen.findByRole('region', { name: '流水线' })
    await waitFor(() => expect(within(sec).getByText(/3 个需求进行中/)).toBeInTheDocument())
  })
})

describe('Pipeline page', () => {
  it('groups active requirements by project with a status each', async () => {
    mount('/pipeline')
    const alpha = await screen.findByRole('region', { name: '项目 alpha' })
    const beta = screen.getByRole('region', { name: '项目 beta' })
    const row = (reg: HTMLElement, id: string) => within(reg).getByText(id).closest('li')!
    expect(row(alpha, 'R-alpha-1')).toHaveAttribute('data-status', 'running')
    expect(row(alpha, 'R-alpha-2')).toHaveAttribute('data-status', 'running')
    expect(within(row(alpha, 'R-alpha-2')).getByText('已运行 5 分钟')).toBeInTheDocument()
    expect(row(alpha, 'R-alpha-3')).toHaveAttribute('data-status', 'quota')
    expect(row(alpha, 'R-alpha-4')).toHaveAttribute('data-status', 'failed')
    expect(row(beta, 'R-beta-1')).toHaveAttribute('data-status', 'ask')
    expect(row(beta, 'R-beta-2')).toHaveAttribute('data-status', 'blocked')
    expect(within(row(beta, 'R-beta-2')).getByText(/R-alpha-1/)).toBeInTheDocument()
  })

  // D-729: a wait the daemon explains is shown with that cause, and is "model
  // quota" only when the cause says so.
  it('names why a waiting requirement has not started', async () => {
    const st = structuredClone(pipelineStatusUp)
    const reqs = st.data.requirements as { id: string; wait_cause?: string }[]
    reqs.find((r) => r.id === 'R-alpha-3')!.wait_cause = '项目未被服务：OB-8 隐私基线未通过'
    mount('/pipeline', st)
    const row = (await screen.findByText('R-alpha-3')).closest('li')!
    expect(row).toHaveAttribute('data-status', 'hold')
    expect(within(row).getByText(/项目未被服务：OB-8 隐私基线未通过/)).toBeInTheDocument()
  })

  it('shows the stage sequence with the current position', async () => {
    mount('/pipeline')
    const r2 = (await screen.findByText('R-alpha-2')).closest('li')!
    const steps = within(r2).getByRole('list', { name: '阶段' })
    expect(within(steps).getAllByRole('listitem').map((s) => s.textContent)).toEqual(['排队', '编码', '检查', '评审', 'CI', '合并'])
    expect(within(steps).getByText('检查')).toHaveAttribute('aria-current', 'step')
    expect(within(steps).getByText('编码')).not.toHaveAttribute('aria-current')
  })

  it('shows the latest problem: failure note, ask text, and the PR link', async () => {
    mount('/pipeline')
    const r4 = (await screen.findByText('R-alpha-4')).closest('li')!
    expect(within(r4).getByText(/tests still red after 3 repair rounds/)).toBeInTheDocument()
    expect(within(r4).getByText(/2 小时前|1 小时前/)).toBeInTheDocument()
    const pinned = screen.getByRole('region', { name: '等你回答' })
    expect(within(pinned).getByText(/Pick the schema\?/)).toBeInTheDocument()
    const b1 = within(screen.getByRole('region', { name: '进行中' })).getByText('R-beta-1').closest('li')!
    const link = within(b1).getByRole('link', { name: /#42/ })
    expect(link).toHaveAttribute('href', 'https://github.com/acme/beta/pull/42')
    expect(link).toHaveAttribute('rel', expect.stringContaining('noopener'))
  })

  it('never links a PR url that is not https', async () => {
    const bad = structuredClone(pipelineStatusUp)
    const reqs = bad.data.requirements as { id: string; pr?: { number: number; state: string; url: string } }[]
    reqs.find((r) => r.id === 'R-beta-1')!.pr!.url = 'javascript:alert(1)'
    mount('/pipeline', bad)
    const active = await screen.findByRole('region', { name: '进行中' })
    const b1 = within(active).getByText('R-beta-1').closest('li')!
    expect(within(b1).queryByRole('link', { name: /#42/ })).not.toBeInTheDocument()
    expect(within(b1).getByText(/#42/)).toBeInTheDocument()
  })

  it('lists recently finished requirements with PR and dropped reason', async () => {
    mount('/pipeline')
    const sec = await screen.findByRole('region', { name: '最近结束' })
    await within(sec).findByText('R-alpha-5')
    const rows = within(sec).getAllByRole('listitem')
    expect(rows[0]).toHaveTextContent(/R-alpha-5.*已合并/)
    expect(within(rows[0]!).getByRole('link', { name: /#7/ })).toHaveAttribute('href', 'https://github.com/acme/alpha/pull/7')
    expect(rows[1]).toHaveTextContent(/R-alpha-6.*已放弃.*superseded/)
  })

  it('says the data is missing, not that nothing runs, when the daemon is down', async () => {
    mount('/pipeline', { ...pipelineStatusUp, daemon: { up: false }, data: null })
    expect(await screen.findByRole('alert')).toHaveTextContent('暂时读不到')
    expect(screen.queryByText(/当前没有进行中的需求/)).not.toBeInTheDocument()
  })

  it('opens the detail view from a row', async () => {
    const api = mount('/pipeline', pipelineStatusUp, { '/api/v1/requirement?id=R-beta-1': requirementUp })
    const active = await screen.findByRole('region', { name: '进行中' })
    await userEvent.click(within(active).getByRole('link', { name: 'R-beta-1' }))
    expect(await screen.findByRole('heading', { name: /R-beta-1/ })).toBeInTheDocument()
    expect(api.calls).toContain('/api/v1/requirement?id=R-beta-1')
  })
})

describe('Requirement anchors (D-504)', () => {
  const scrolled: string[] = []
  beforeEach(() => {
    scrolled.length = 0
    Element.prototype.scrollIntoView = function (this: Element) {
      scrolled.push(this.getAttribute('aria-label') ?? '')
    }
  })
  it.each([
    ['#asks', '提问'],
    ['#status', '状态'],
  ])('scrolls to and marks the section for %s', async (hash, name) => {
    mount(`/pipeline/R-beta-1${hash}`, pipelineStatusUp, { '/api/v1/requirement?id=R-beta-1': requirementUp })
    const sec = await screen.findByRole('region', { name })
    await waitFor(() => expect(sec.closest('[data-target]')).toHaveAttribute('data-target', 'true'))
    expect(scrolled).toContain(name)
    expect(screen.getByRole('region', { name: '运行' }).closest('[data-target]')).toHaveAttribute('data-target', 'false')
  })
})

describe('Requirement detail', () => {
  it('shows the runs timeline oldest first with outcome and note, and the asks', async () => {
    const detail = envelope({
      req: { id: 'R-alpha-4', title: 'Handed off after bad result', phase: 'handed_off', hold: 'none', handoff_class: 'owner', note: 'tests still red', last_run: '2026-12-17T08:00:00Z' },
      runs: [
        { id: 'r4aa', role: 'coder', status: 'ended', outcome: 'ok', started_at: '2026-12-17T06:00:00Z', ended_at: '2026-12-17T06:30:00Z' },
        { id: 'r4dd', role: 'coder', status: 'ended', outcome: 'bad_result', note: 'tests still red after 3 repair rounds', started_at: '2026-12-17T08:00:00Z', ended_at: '2026-12-17T08:20:00Z' },
      ],
      asks: [{ id: 'Q-alpha-4', status: 'answered', what: 'Keep the flag?', answer: 'yes', sent_at: '2026-12-17T07:00:00Z', deadline: '2026-12-20T07:00:00Z' }],
    })
    mount('/pipeline/R-alpha-4', pipelineStatusUp, { '/api/v1/requirement?id=R-alpha-4': detail })
    const tl = await screen.findByRole('list', { name: '运行时间线' })
    const items = within(tl).getAllByRole('listitem')
    expect(items).toHaveLength(2)
    expect(items[0]).toHaveTextContent(/r4aa.*coder.*ok/)
    expect(items[1]).toHaveTextContent(/r4dd.*coder.*bad_result.*tests still red after 3 repair rounds/)
    expect(items[1]).toHaveTextContent('20 分钟')
    const asks = screen.getByRole('region', { name: '提问' })
    expect(within(asks).getByText(/Keep the flag\?/)).toBeInTheDocument()
    expect(within(asks).getByText(/yes/)).toBeInTheDocument()
  })

  it('says so for an unknown requirement', async () => {
    mount('/pipeline/R-nope-9')
    expect(await screen.findByText(/没有这个需求|无数据/)).toBeInTheDocument()
  })
})
