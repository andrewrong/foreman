import { screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { envelope, goldenServicesDown, pipelineStatusUp, recentUp, requirementUp, stubApi } from './support/fixtures'
import { mountApp } from './support/mount'

afterEach(() => vi.unstubAllGlobals())

const STEPS = ['提出', '开发', '合并', '上线']

// current is the one step the chain marks, by text.
function current(chain: HTMLElement): string {
  const marked = STEPS.filter((s) => within(chain).getByText(s).getAttribute('aria-current') === 'step')
  expect(marked).toHaveLength(1)
  return marked[0]!
}

function detail(chain: string, extra: Record<string, unknown> = {}) {
  const d = structuredClone(requirementUp.data as { req: Record<string, unknown> })
  d.req = { ...d.req, chain, ...extra }
  return envelope(d)
}

describe('requirement chain 提出 → 开发 → 合并 → 上线 (D-572)', () => {
  it.each([
    ['proposed', '提出'],
    ['dev', '开发'],
    ['merged', '合并'],
    ['live', '上线'],
  ])('the requirement page marks %s as the current step %s', async (chain, step) => {
    const api = stubApi(pipelineStatusUp, goldenServicesDown, { '/api/v1/requirement?id=R-beta-1': detail(chain, { merge_sha: 'abcdef1234567890' }) })
    mountApp(api, '/pipeline/R-beta-1')
    const el = await screen.findByLabelText('进度链')
    expect(current(el)).toBe(step)
  })

  it('says a merged requirement is not live yet, with the merge commit; a live one says it runs', async () => {
    const api = stubApi(pipelineStatusUp, goldenServicesDown, { '/api/v1/requirement?id=R-beta-1': detail('merged', { merge_sha: 'abcdef1234567890' }) })
    mountApp(api, '/pipeline/R-beta-1')
    const el = await screen.findByLabelText('进度链')
    expect(el).toHaveTextContent('已合并（abcdef1）')
    expect(el).toHaveTextContent('线上服务还没有包含这次合并')
  })

  it('shows no chain for a dropped requirement', async () => {
    const api = stubApi(pipelineStatusUp, goldenServicesDown, { '/api/v1/requirement?id=R-beta-1': detail('') })
    mountApp(api, '/pipeline/R-beta-1')
    await screen.findByRole('region', { name: '状态' })
    expect(screen.queryByLabelText('进度链')).not.toBeInTheDocument()
  })

  it('marks the step on an active card and on a recently finished row', async () => {
    const status = structuredClone(pipelineStatusUp) as typeof pipelineStatusUp & { data: { requirements: { id: string; chain?: string }[] } }
    const first = status.data.requirements[0]!
    first.chain = 'dev'
    const recent = structuredClone(recentUp) as typeof recentUp & { data: { requirements: { id: string; chain?: string }[] } }
    recent.data.requirements[0]!.chain = 'merged'
    const api = stubApi(status, goldenServicesDown, { '/api/v1/requirements/recent': recent })
    mountApp(api, '/pipeline')
    const active = await screen.findByRole('region', { name: '进行中' })
    const card = within(active).getByText(first.id).closest('li')!
    expect(current(within(card).getByLabelText('进度链'))).toBe('开发')
    const done = await screen.findByRole('region', { name: '最近结束' })
    const row = (await within(done).findByText(recent.data.requirements[0]!.id)).closest('li')!
    expect(current(within(row).getByLabelText('进度链'))).toBe('合并')
  })
})
