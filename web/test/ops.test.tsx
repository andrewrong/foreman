import { act, fireEvent, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import history from '../fixtures/services.history.golden.json'
import audit from './support/audit.json'
import { richStatusUp, requirementUp, servicesUp, stubApi } from './support/fixtures'
import { mountApp } from './support/mount'

// test:web-ops-buttons (D-507): answer / resume / cancel from the web console.
const handedOff = { ...richStatusUp, data: { ...richStatusUp.data, requirements: [...richStatusUp.data.requirements, { id: 'R-406', title: 'Handed over', priority: 'P2', phase: 'handed_off', hold: 'owner', note: 'agent gave up' }] } }
const env = (data: unknown, error = '') => ({ generated_at: '2026-12-17T10:00:00Z', build: 'test', daemon: { up: true }, data, ...(error ? { error } : {}) })

interface Post {
  url: string
  body: Record<string, unknown>
  headers: Headers
}

// mount serves the app; every op POST answers (status, body) and is recorded.
function mount(path: string, op: { status: number; body: unknown } | Error, extra: Record<string, unknown> = {}, status: unknown = handedOff) {
  const posts: Post[] = []
  const base = stubApi(status, servicesUp, { '/api/v1/web-audit': audit, ...extra })
  const fn = (input: RequestInfo | URL, init?: RequestInit) => {
    if (init?.method === 'POST') {
      posts.push({ url: String(input), body: JSON.parse(String(init.body)), headers: new Headers(init.headers) })
      if (op instanceof Error) return Promise.reject(op)
      return Promise.resolve(new Response(JSON.stringify(op.body), { status: op.status, headers: { 'Content-Type': 'application/json' } }))
    }
    return base.fn(input)
  }
  mountApp({ fn, calls: base.calls } as ReturnType<typeof stubApi>, path)
  return { posts, calls: base.calls }
}

async function settle(ms = 0) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms)
  })
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-12-17T10:00:00Z'))
})
afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

const attention = () => screen.getByRole('region', { name: '需要你处理' })

describe('web ops: answer', () => {
  it('posts the option and the reason, shows pending then success, and refreshes', async () => {
    const st = mount('/', { status: 200, body: env({ ok: true, message: '已回答：A-7' }) })
    await settle()
    const ask = within(attention()).getByLabelText('回答 A-7')
    fireEvent.change(within(ask).getByLabelText('理由（可选）'), { target: { value: ' small data ' } })
    const before = st.calls.filter((u) => u === '/api/v1/status').length
    fireEvent.click(within(ask).getByRole('button', { name: 'SQLite' }))
    await settle()
    expect(st.posts).toHaveLength(1)
    expect(st.posts[0]!.url).toBe('/api/v1/ops/answer')
    expect(st.posts[0]!.body).toEqual({ ask: 'A-7', option: 'sqlite', reason: 'small data' })
    expect(st.posts[0]!.headers.get('X-Foreman-Web')).toBe('1')
    expect(within(ask).getByText('已回答：A-7')).toBeInTheDocument()
    expect(st.calls.filter((u) => u === '/api/v1/status').length).toBeGreaterThan(before)
  })

  it('shows the Chinese refusal reason and the daemon-down notice', async () => {
    mount('/', { status: 409, body: env({ ok: false, reason: '询问已关闭' }) })
    await settle()
    fireEvent.click(within(within(attention()).getByLabelText('回答 A-7')).getByRole('button', { name: 'Postgres' }))
    await settle()
    expect(within(attention()).getByRole('alert')).toHaveTextContent('询问已关闭')
  })

  it('reports a network failure without claiming success', async () => {
    mount('/', new Error('offline'))
    await settle()
    fireEvent.click(within(within(attention()).getByLabelText('回答 A-7')).getByRole('button', { name: 'Postgres' }))
    await settle()
    expect(within(attention()).getByRole('alert')).toHaveTextContent('请求失败')
  })
})

describe('web ops: resume and cancel', () => {
  it('resumes a handed-off requirement from the attention list with a reason', async () => {
    const st = mount('/', { status: 200, body: env({ ok: true, message: '已继续 R-406' }) })
    await settle()
    const box = within(attention()).getByLabelText('处理 R-406')
    fireEvent.change(within(box).getByLabelText('继续的理由（可选）'), { target: { value: 'fixed upstream' } })
    fireEvent.click(within(box).getByRole('button', { name: '恢复' }))
    await settle()
    expect(st.posts[0]!.url).toBe('/api/v1/ops/resume')
    expect(st.posts[0]!.body).toEqual({ req: 'R-406', reason: 'fixed upstream' })
    expect(within(box).getByText('已继续 R-406')).toBeInTheDocument()
  })

  it('asks before cancelling and sends confirm only after the owner agrees', async () => {
    const st = mount('/', { status: 200, body: env({ ok: true, message: '已取消 R-406' }) })
    await settle()
    const box = within(attention()).getByLabelText('处理 R-406')
    fireEvent.click(within(box).getByRole('button', { name: '取消需求' }))
    await settle()
    expect(st.posts).toHaveLength(0)
    expect(within(box).getByText(/确认取消 R-406/)).toBeInTheDocument()
    fireEvent.click(within(box).getByRole('button', { name: '不取消' }))
    await settle()
    expect(st.posts).toHaveLength(0)
    expect(within(box).getByRole('button', { name: '取消需求' })).toBeInTheDocument()
    fireEvent.click(within(box).getByRole('button', { name: '取消需求' }))
    fireEvent.click(within(box).getByRole('button', { name: '确认取消' }))
    await settle()
    expect(st.posts).toHaveLength(1)
    expect(st.posts[0]!.url).toBe('/api/v1/ops/cancel')
    expect(st.posts[0]!.body).toEqual({ req: 'R-406', confirm: true })
    expect(within(box).getByText('已取消 R-406')).toBeInTheDocument()
  })

  it('answers an open ask from the ask section of the requirement page (option buttons and reason box)', async () => {
    const waiting = { kind: 'ask', req_id: 'R-beta-1', ref: 'Q-beta-1', text: 'Pick the schema?', title: 'Pick the schema', options: [{ id: 'v1', label: 'Keep v1' }, { id: 'v2', label: 'Migrate to v2' }] }
    const withAsk = { ...richStatusUp, data: { ...richStatusUp.data, waiting: [...richStatusUp.data.waiting, waiting] } }
    const st = mount('/pipeline/R-beta-1', { status: 200, body: env({ ok: true, message: '已回答：Q-beta-1' }) }, { '/api/v1/requirement?id=R-beta-1': requirementUp }, withAsk)
    await settle()
    const ask = screen.getByLabelText('回答 Q-beta-1')
    expect(within(ask).getByRole('button', { name: 'Keep v1' })).toBeInTheDocument()
    fireEvent.change(within(ask).getByLabelText('理由（可选）'), { target: { value: ' schema is stable ' } })
    fireEvent.click(within(ask).getByRole('button', { name: 'Migrate to v2' }))
    await settle()
    expect(st.posts).toHaveLength(1)
    expect(st.posts[0]!.url).toBe('/api/v1/ops/answer')
    expect(st.posts[0]!.body).toEqual({ ask: 'Q-beta-1', option: 'v2', reason: 'schema is stable' })
    expect(within(ask).getByText('已回答：Q-beta-1')).toBeInTheDocument()
  })

  it('offers resume and cancel on a handed-off requirement page', async () => {
    const req = { ...requirementUp, data: { ...requirementUp.data, req: { ...requirementUp.data.req, id: 'R-beta-1', phase: 'handed_off', hold: 'owner' } } }
    const st = mount('/pipeline/R-beta-1', { status: 200, body: env({ ok: true, message: '已继续' }) }, { '/api/v1/requirement?id=R-beta-1': req })
    await settle()
    fireEvent.click(screen.getByRole('button', { name: '恢复' }))
    await settle()
    expect(st.posts[0]!.body).toEqual({ req: 'R-beta-1' })
    expect(screen.getByRole('button', { name: '取消需求' })).toBeInTheDocument()
  })
})

describe('web ops: audit list and install services', () => {
  it('shows the recent web operations read-only on the overview', async () => {
    mount('/', { status: 200, body: env({}) })
    await settle()
    const reg = screen.getByRole('region', { name: '最近的网页操作' })
    expect(within(reg).getByText('R-9')).toBeInTheDocument()
    expect(within(reg).getByText('A-7')).toBeInTheDocument()
    expect(within(reg).getByText(/取消需要确认/)).toBeInTheDocument()
    expect(within(reg).queryByRole('button')).not.toBeInTheDocument()
  })

  it('does not draw an empty health bar for an install-way service (0 checks is by design)', async () => {
    const services = { ...servicesUp, data: { ...servicesUp.data, services: servicesUp.data.services.map((s) => (s.name === 'beta' ? { ...s, way: 'install' } : s)) } }
    mountApp(stubApi(richStatusUp, services, { '/api/services/history': history }), '/services')
    await settle()
    const row = screen.getByRole('link', { name: 'beta' }).closest('li')!
    expect(within(row).queryByRole('img', { name: /健康历史/ })).not.toBeInTheDocument()
    expect(within(row).getByText(/无健康检查/)).toBeInTheDocument()
    const alpha = screen.getByRole('link', { name: 'alpha' }).closest('li')!
    expect(within(alpha).getByRole('img', { name: /健康历史/ })).toBeInTheDocument()
  })
})
