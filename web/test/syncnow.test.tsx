import { act, fireEvent, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { richStatusUp, servicesUp, stubApi } from './support/fixtures'
import { mountApp } from './support/mount'
import prsBody from './support/prs.json'

// test:web-sync-now-button (D-506): the PR page's "立即同步" button posts the
// allowlisted operation, waits for the mirror's time to move, and explains a
// refusal (with the wait) or an outage in Chinese.
const OP = '/api/v1/ops/sync-now'

function syncedBody(at: string) {
  return { ...prsBody, data: { projects: prsBody.data.projects.map((p) => ({ ...p, last_synced_at: at })) } }
}

// mount serves the PR page; the operation answers with (status, body), and the
// mirror shows newer sync times once fresh is set.
function mount(op: { status: number; body: unknown } | Error) {
  const state = { prs: prsBody as unknown, posts: [] as { url: string; init?: RequestInit }[] }
  const base = stubApi(richStatusUp, servicesUp)
  const fn = (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    if (init?.method === 'POST') {
      state.posts.push({ url, init })
      if (op instanceof Error) return Promise.reject(op)
      return Promise.resolve(new Response(JSON.stringify(op.body), { status: op.status, headers: { 'Content-Type': 'application/json' } }))
    }
    if (url === '/api/prs') return Promise.resolve(new Response(JSON.stringify(state.prs), { status: 200, headers: { 'Content-Type': 'application/json' } }))
    return base.fn(input)
  }
  mountApp({ fn, calls: base.calls } as ReturnType<typeof stubApi>, '/prs')
  return state
}

const envelope = (data: unknown, error = '') => ({ generated_at: '2026-12-17T10:00:00Z', build: 'test', daemon: { up: true }, data, ...(error ? { error } : {}) })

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

describe('PR page sync now', () => {
  it('posts the operation, shows pending, then the refreshed time', async () => {
    const st = mount({ status: 200, body: envelope({ allowed: true, message: '已请求立即同步' }) })
    await settle()
    const button = screen.getByRole('button', { name: '立即同步' })
    expect(button).toBeEnabled()
    expect(screen.getByText(/数据同步自 GitHub 1 小时前/)).toBeInTheDocument()

    fireEvent.click(button)
    await settle()
    expect(st.posts).toHaveLength(1)
    expect(st.posts[0]!.url).toBe(OP)
    const headers = new Headers(st.posts[0]!.init?.headers)
    expect(headers.get('X-Foreman-Web')).toBe('1')
    expect(headers.get('Content-Type')).toBe('application/json')
    expect(screen.getByRole('button', { name: '同步中…' })).toBeDisabled()

    // The daemon has not read GitHub yet: still pending after a poll.
    await settle(3_000)
    expect(screen.getByRole('button', { name: '同步中…' })).toBeDisabled()

    // The mirror's time moves: the button is back and the line shows it.
    st.prs = syncedBody('2026-12-17T10:00:05Z')
    await settle(3_000)
    expect(screen.getByRole('button', { name: '立即同步' })).toBeEnabled()
    expect(screen.getByText(/数据同步自 GitHub 刚刚/)).toBeInTheDocument()
    expect(screen.getByText('已同步')).toBeInTheDocument()
    expect(st.posts).toHaveLength(1)
  })

  it('shows the wait of a refusal and enables the button when it is over', async () => {
    const st = mount({ status: 429, body: envelope({ allowed: false, reason: '同步过于频繁，请 3 秒后再试', retry_after_seconds: 3 }) })
    await settle()
    fireEvent.click(screen.getByRole('button', { name: '立即同步' }))
    await settle()
    expect(screen.getByText('同步过于频繁，请 3 秒后再试')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '3 秒后可再同步' })).toBeDisabled()
    await settle(1_000)
    expect(screen.getByRole('button', { name: '2 秒后可再同步' })).toBeDisabled()
    await settle(2_000)
    expect(screen.getByRole('button', { name: '立即同步' })).toBeEnabled()
    expect(screen.queryByText(/同步过于频繁/)).not.toBeInTheDocument()
    expect(st.posts).toHaveLength(1)
  })

  it('explains an unreachable daemon and a failed request in Chinese', async () => {
    mount({ status: 503, body: { ...envelope(null, 'foremand 未运行'), daemon: { up: false } } })
    await settle()
    fireEvent.click(screen.getByRole('button', { name: '立即同步' }))
    await settle()
    expect(screen.getByRole('alert')).toHaveTextContent('foremand 未运行，无法同步')
    expect(screen.getByRole('button', { name: '立即同步' })).toBeEnabled()
  })

  it('says so when the request itself fails', async () => {
    mount(new Error('network down'))
    await settle()
    fireEvent.click(screen.getByRole('button', { name: '立即同步' }))
    await settle()
    expect(screen.getByRole('alert')).toHaveTextContent('同步请求失败')
    expect(document.body).not.toHaveTextContent(/network down/)
  })
})

describe('other pages', () => {
  it('has no sync button on the overview', async () => {
    mountApp(stubApi(richStatusUp, servicesUp, { '/api/prs': prsBody }), '/')
    await settle()
    expect(screen.queryByRole('button', { name: '立即同步' })).not.toBeInTheDocument()
  })
})
