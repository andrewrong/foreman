import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import prsBody from './support/prs.json'
import { envelope, goldenServicesDown, pipelineStatusUp, recentUp, stubApi, type Reply } from './support/fixtures'
import { mountApp } from './support/mount'

const RAW = 'gate wait: stale:github/graphql'
const clone = <T,>(v: T): T => JSON.parse(JSON.stringify(v)) as T

// prsWith edits the shared PR fixture: a failing-CI open PR (#11) is in it.
function prsWith(edit: (d: { projects: { sync_error: string; last_synced_at: string; prs: Record<string, unknown>[] }[] }) => void) {
  const b = clone(prsBody)
  edit(b.data as never)
  return b
}
const prsFailing = prsWith(() => {})
const prsSyncError = prsWith((d) => {
  for (const p of d.projects) p.sync_error = ''
  d.projects[0]!.sync_error = RAW
  d.projects[0]!.last_synced_at = '2026-12-17T07:00:00Z'
  d.projects[0]!.prs = d.projects[0]!.prs.filter((p) => p.ci !== 'failure')
})
const prsCiOnly = prsWith((d) => {
  for (const p of d.projects) p.sync_error = ''
})
const servicesAllOk = envelope({ keeper: 'ok', services: [{ name: 'alpha', status: 'ok' }, { name: 'beta', status: 'ok' }] })
const statusQuiet = envelope({ requirements: [], waiting: [], sessions: [] })
const prsClean = prsWith((d) => {
  for (const p of d.projects) p.sync_error = ''
  d.projects[0]!.prs = d.projects[0]!.prs.filter((p) => p.ci !== 'failure')
})

function mount(path: string, o: { status?: Reply; services?: Reply; prs?: Reply; recent?: Reply; desktop?: boolean } = {}) {
  if (o.desktop) vi.stubGlobal('matchMedia', (q: string) => ({ matches: q.includes('min-width'), media: q, addEventListener() {}, removeEventListener() {} }))
  const api = stubApi(o.status ?? pipelineStatusUp, o.services ?? goldenServicesDown, {
    '/api/prs': o.prs ?? prsFailing,
    '/api/v1/requirements/recent': o.recent ?? recentUp,
    '/api/services/history': envelope({ window_days: 7, services: [{ name: 'delta', episodes: [{ source: 'health', started: '2026-12-17T08:00:00Z', ended: '', detail: 'port closed' }] }] }),
  })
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

const hrefs = (el: HTMLElement) => within(el).getAllByRole('link').map((a) => a.getAttribute('href'))

describe('nav (deviation 1)', () => {
  it('lists 总览 / 服务 / 流水线 / 项目 PR / 工具版本 in that order in both navs', async () => {
    mount('/')
    for (const name of ['主导航', '底部导航']) {
      const nav = await screen.findByRole('navigation', { name })
      const texts = within(nav).getAllByRole('link').map((a) => a.textContent ?? '')
      expect(texts.map((t) => ['总览', '服务', '流水线', '项目 PR', '工具版本'].find((l) => t.startsWith(l)))).toEqual(['总览', '服务', '流水线', '项目 PR', '工具版本'])
    }
  })
  it('badges: problem services, open asks, failing CI PRs', async () => {
    mount('/')
    const nav = await screen.findByRole('navigation', { name: '主导航' })
    const link = (label: string) => within(nav).getByRole('link', { name: new RegExp(`^${label}`) })
    await waitFor(() => expect(link('服务')).toHaveTextContent('服务2'))
    expect(link('流水线')).toHaveTextContent('流水线1')
    await waitFor(() => expect(link('项目 PR')).toHaveTextContent('项目 PR1'))
    expect(link('总览')).toHaveTextContent(/^总览$/)
  })
})

describe('overview (deviation 2)', () => {
  it('puts what needs the owner on top: ask, hand-off, down service, PR sync error', async () => {
    mount('/', { prs: prsSyncError })
    const att = await screen.findByRole('region', { name: '需要你处理' })
    await waitFor(() => expect(within(att).getByText(/同步暂时失败/)).toBeInTheDocument())
    expect(hrefs(att)).toEqual(expect.arrayContaining(['/pipeline/R-beta-1#asks', '/pipeline/R-alpha-4#status', '/services/delta', '/services/beta', '/prs']))
    expect(within(att).getByText('Pick the schema?')).toBeInTheDocument()
    expect(document.body).not.toHaveTextContent(RAW)
    expect(att.compareDocumentPosition(screen.getByRole('region', { name: '服务' })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })
  it('does not list CI failures: a failing PR is status on the PRs page, not owner work (D-504)', async () => {
    mount('/', { prs: prsCiOnly })
    const att = await screen.findByRole('region', { name: '需要你处理' })
    await waitFor(() => expect(within(att).getByText('Pick the schema?')).toBeInTheDocument())
    expect(within(att).queryByText(/CI 失败/)).not.toBeInTheDocument()
    expect(within(att).queryByRole('link', { name: /#11|#12/ })).not.toBeInTheDocument()
    expect(hrefs(att)).not.toContain('/prs')
    const pr = screen.getByRole('region', { name: '项目 PR' })
    await waitFor(() => expect(within(pr).getByText('CI 失败 1')).toBeInTheDocument())
  })
  it('gives each item a verb and a link to that item', async () => {
    mount('/')
    const att = await screen.findByRole('region', { name: '需要你处理' })
    await waitFor(() => expect(within(att).getByText('Pick the schema?')).toBeInTheDocument())
    const row = (href: string) => within(att).getAllByRole('link').find((a) => a.getAttribute('href') === href)!
    expect(row('/pipeline/R-beta-1#asks')).toHaveTextContent('回答')
    expect(row('/pipeline/R-alpha-4#status')).toHaveTextContent('恢复或取消')
    expect(row('/pipeline/R-alpha-4#status')).toHaveTextContent('R-alpha-4')
    expect(row('/services/delta')).toHaveTextContent('检查')
    // the hold-owner row of R-beta-1 is the same requirement as its ask: one row
    expect(hrefs(att).filter((h) => h?.startsWith('/pipeline/R-beta-1'))).toHaveLength(1)
  })
  it('leaves a hand-off meant for foreman out of the list', async () => {
    const st = clone(pipelineStatusUp)
    for (const r of st.data.requirements as { id: string; handoff_class?: string }[]) if (r.id === 'R-alpha-4') r.handoff_class = 'foreman'
    mount('/', { status: st })
    const att = await screen.findByRole('region', { name: '需要你处理' })
    await waitFor(() => expect(within(att).getByText('Pick the schema?')).toBeInTheDocument())
    expect(hrefs(att)).not.toContain('/pipeline/R-alpha-4#status')
  })
  it('lists an owner hold without an ask as an approval', async () => {
    const st = clone(pipelineStatusUp)
    st.data.waiting = st.data.waiting.filter((w) => w.kind !== 'ask') as never
    mount('/', { status: st })
    const att = await screen.findByRole('region', { name: '需要你处理' })
    const link = await within(att).findByRole('link', { name: /R-beta-1/ })
    expect(link).toHaveAttribute('href', '/pipeline/R-beta-1#status')
    expect(link).toHaveTextContent('合并前审批')
  })
  it('shows services as a dot grid with "N/M 正常"', async () => {
    mount('/')
    const sec = await screen.findByRole('region', { name: '服务' })
    await waitFor(() => expect(within(sec).getByText('1/4 正常')).toBeInTheDocument())
    expect(hrefs(sec)).toEqual(expect.arrayContaining(['/services/alpha', '/services/delta']))
  })
  it('shows the pipeline funnel and the PR summary with a visible sync-failed chip', async () => {
    mount('/', { prs: prsSyncError })
    const pipe = await screen.findByRole('region', { name: '流水线' })
    expect(within(pipe).getByText('编码')).toBeInTheDocument()
    expect(within(pipe).getByText('部署')).toBeInTheDocument()
    expect(within(pipe).getByText('合并')).toBeInTheDocument()
    const pr = screen.getByRole('region', { name: '项目 PR' })
    await waitFor(() => expect(within(pr).getByText('同步失败')).toBeInTheDocument())
  })
  it('is never all-green while PR sync fails: the quiet state is withheld', async () => {
    mount('/', { status: statusQuiet, services: servicesAllOk, prs: prsSyncError })
    const att = await screen.findByRole('region', { name: '需要你处理' })
    await waitFor(() => expect(within(att).getByText(/同步暂时失败/)).toBeInTheDocument())
    expect(screen.queryByText('没有需要你处理的事项')).not.toBeInTheDocument()
  })
  it('says nothing needs attention when everything is really fine', async () => {
    mount('/', { status: statusQuiet, services: servicesAllOk, prs: prsClean })
    expect(await screen.findByText('没有需要你处理的事项')).toBeInTheDocument()
  })
})

describe('services (deviation 3)', () => {
  const names = (list: HTMLElement) => within(list).getAllByRole('listitem').map((li) => within(li).getAllByRole('link')[0]!.textContent)
  it('filters all / problem and sorts problems first', async () => {
    mount('/services')
    const all = await screen.findByRole('button', { name: /^全部 4/ })
    const bad = screen.getByRole('button', { name: /^有问题 2/ })
    expect(all).toHaveAttribute('aria-pressed', 'true')
    expect(names(screen.getByRole('list', { name: '服务列表' }))).toEqual(['delta', 'beta', 'gamma', 'alpha'])
    await userEvent.click(bad)
    expect(bad).toHaveAttribute('aria-pressed', 'true')
    expect(names(screen.getByRole('list', { name: '服务列表' }))).toEqual(['delta', 'beta'])
  })
  it('opens /services/:name with the problem, deploy and failure history', async () => {
    mount('/services/delta')
    expect(await screen.findByRole('heading', { level: 1, name: 'delta' })).toBeInTheDocument()
    await waitFor(() => expect(screen.getByText('port closed')).toBeInTheDocument())
    expect(screen.getByRole('link', { name: /返回服务/ })).toHaveAttribute('href', '/services')
    expect(screen.queryByText('未找到')).not.toBeInTheDocument()
  })
  it('tells an unknown service apart from a missing page', async () => {
    mount('/services/nope')
    expect(await screen.findByText(/没有名为 nope 的服务/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /返回服务/ })).toBeInTheDocument()
  })
  it('shows role=alert when the snapshot fails and an empty text for no services', async () => {
    mount('/services', { services: new Error('boom') })
    expect(await screen.findByRole('alert')).toBeInTheDocument()
  })
  it('says so when no service is registered', async () => {
    mount('/services', { services: envelope({ services: [] }) })
    expect(await screen.findByText('没有登记的服务')).toBeInTheDocument()
  })
})

describe('pipeline (deviation 4)', () => {
  it('pins pending asks on top under 等你回答, before 进行中', async () => {
    mount('/pipeline')
    const ask = await screen.findByRole('region', { name: '等你回答' })
    expect(within(ask).getByText('Pick the schema?')).toBeInTheDocument()
    expect(hrefs(ask)).toContain('/pipeline/R-beta-1')
    const run = screen.getByRole('region', { name: '进行中' })
    expect(ask.compareDocumentPosition(run) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })
  it('collapses 最近结束 to five rows with an expand button', async () => {
    const many = envelope({ requirements: Array.from({ length: 7 }, (_, i) => ({ id: `R-alpha-${20 + i}`, title: `t${i}`, phase: 'done' })) })
    mount('/pipeline', { recent: many })
    const sec = await screen.findByRole('region', { name: '最近结束' })
    await waitFor(() => expect(within(sec).getAllByRole('listitem')).toHaveLength(5))
    await userEvent.click(within(sec).getByRole('button', { name: /展开全部 7/ }))
    expect(within(sec).getAllByRole('listitem')).toHaveLength(7)
  })
  it('joins PR and CI chips from the PR mirror and shows no size chip', async () => {
    const prs = prsWith((d) => {
      d.projects[0]!.prs = [{ number: 42, title: 'x', state: 'open', ci: 'failure', req_id: 'R-beta-1', url: 'https://github.com/acme/beta/pull/42' }]
    })
    mount('/pipeline', { prs })
    const run = await screen.findByRole('region', { name: '进行中' })
    await waitFor(() => expect(within(run).getByText('CI 失败')).toBeInTheDocument())
    expect(within(run).getByText('PR #42')).toBeInTheDocument()
    expect(document.body).not.toHaveTextContent(/\bXL\b/)
  })
  it('shows role=alert when the status fails and an empty text when nothing runs', async () => {
    mount('/pipeline', { status: new Error('boom') })
    expect(await screen.findByRole('alert')).toBeInTheDocument()
  })
  it('says so when nothing is in flight', async () => {
    mount('/pipeline', { status: statusQuiet })
    expect(await screen.findByText('当前没有进行中的需求')).toBeInTheDocument()
  })
})

describe('prs (deviation 5)', () => {
  it('has the heading, an all-projects chip with count, and the author filter', async () => {
    mount('/prs')
    expect(await screen.findByRole('heading', { level: 1, name: '项目 PR' })).toBeInTheDocument()
    const all = await screen.findByRole('button', { name: /^全部项目/ })
    expect(all).toHaveAttribute('aria-pressed', 'true')
    const author = screen.getByRole('combobox', { name: '作者' })
    await userEvent.selectOptions(author, 'dev')
    expect(screen.getByText('Draft refactor')).toBeInTheDocument()
    expect(screen.queryByText('Add cache layer')).not.toBeInTheDocument()
  })
  it('renders a table on desktop and cards on mobile', async () => {
    mount('/prs', { desktop: true })
    expect(await screen.findByRole('table')).toBeInTheDocument()
  })
  it('renders cards without a table on mobile', async () => {
    mount('/prs')
    await screen.findByText('Add cache layer')
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
  })
  it('never shows the raw backend error; says how old the data is', async () => {
    mount('/prs', { prs: prsSyncError })
    const note = await screen.findByText(/同步暂时失败/)
    expect(note).toHaveTextContent('3 小时前')
    expect(document.body).not.toHaveTextContent(RAW)
  })
  it('gives a friendly alert, not the raw error, when the mirror cannot be read', async () => {
    mount('/prs', { prs: new Error(RAW) })
    const a = await screen.findByRole('alert')
    expect(a).not.toHaveTextContent(RAW)
  })
  it('has a friendly empty state', async () => {
    mount('/prs', { prs: envelope({ projects: [] }) })
    expect(await screen.findByText('还没有同步到任何 PR')).toBeInTheDocument()
  })
})

describe('header data age (polish 3)', () => {
  const LINE = '数据同步自 GitHub 1 小时前 · 后台缓存，非实时'
  it('overview says how old the mirrored data is, using the stalest project', async () => {
    mount('/')
    expect(await screen.findByText(LINE)).toBeInTheDocument()
  })
  it('the PR page says the same', async () => {
    mount('/prs')
    expect(await screen.findByText(LINE)).toBeInTheDocument()
  })
  it('says nothing when no project has ever synced', async () => {
    mount('/', { prs: envelope({ projects: [] }) })
    await screen.findByRole('heading', { level: 1, name: '总览' })
    await waitFor(() => expect(screen.queryByText(/数据同步自 GitHub/)).not.toBeInTheDocument())
  })
})
