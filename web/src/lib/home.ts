import { atMs, type Tone } from './overview'
import { allPrs, type PrsData } from './prs'
import type { Req, ServicesData, StatusData } from './types'

// The overview's pipeline tiles. A requirement waiting for CI is on its way to
// the merge, so ci_wait counts under 合并. There is no deploy phase on the wire
// (a merged requirement is finished), so 部署 has no count and shows "—".
const TILES: { label: string; phases: string[]; stages: string[] }[] = [
  { label: '编码', phases: ['coding'], stages: ['code'] },
  { label: '检查', phases: ['checking'], stages: ['check'] },
  { label: '评审', phases: ['reviewing'], stages: ['review'] },
  { label: '合并', phases: ['ci_wait', 'merging'], stages: ['merge'] },
]

// Only these phases place a requirement; any other phase (the legacy flow)
// falls back to the stage of its step rows.
const BLUEPRINT = new Set(['queued', 'coding', 'checking', 'reviewing', 'ci_wait', 'merging'])

export interface Tile {
  label: string
  count: number | null
}

// pipelineTiles counts the requirements per stage; inFlight is their sum.
export function pipelineTiles(reqs: Req[]): {
  tiles: Tile[]
  inFlight: number
} {
  const tiles: Tile[] = TILES.map((t) => ({
    label: t.label,
    count: reqs.filter((r) => (BLUEPRINT.has(r.phase ?? '') ? t.phases.includes(r.phase!) : t.stages.includes(r.stage ?? ''))).length,
  }))
  const inFlight = tiles.reduce((n, t) => n + (t.count ?? 0), 0)
  return { tiles: [...tiles, { label: '部署', count: null }], inFlight }
}

export interface PrCounts {
  open: number
  fail: number
  run: number
  pass: number
  foreman: number
  human: number
}

// prCounts summarises the open PRs by CI state. A PR is foreman's when it
// carries a requirement id; open PRs with no CI state count only in the total.
export function prCounts(d: PrsData | null | undefined): PrCounts {
  const open = allPrs(d).filter((p) => p.state === 'open')
  const c = (f: (ci?: string) => boolean) => open.filter((p) => f(p.ci)).length
  const foreman = open.filter((p) => !!p.req_id).length
  return {
    open: open.length,
    fail: c((ci) => ci === 'failure' || ci === 'error'),
    run: c((ci) => ci === 'pending'),
    pass: c((ci) => ci === 'success'),
    foreman,
    human: open.length - foreman,
  }
}

export interface FeedItem {
  key: string
  at: string
  tone: Tone
  text: string
}

// feed is the recent activity from data the page already has: deploys, merged
// PRs, rejected drafts, and the last Run of each requirement. Newest first.
export function feed(status: StatusData | null, services: ServicesData | null, prs: PrsData | null, limit = 8): FeedItem[] {
  const out: FeedItem[] = []
  for (const s of services?.services ?? []) {
    const d = s.last_deploy
    if (d?.result && atMs(d.time))
      out.push({
        key: `dep-${s.name}-${d.time}`,
        at: d.time!,
        tone: d.result === 'ok' ? 'ok' : 'fail',
        text: `${s.name} 部署 ${d.result}`,
      })
  }
  for (const p of allPrs(prs)) {
    if (p.state === 'merged' && atMs(p.merged_at))
      out.push({
        key: `pr-${p.number}`,
        at: p.merged_at!,
        tone: 'ok',
        text: `PR #${p.number} 已合并${p.title ? ` · ${p.title}` : ''}`,
      })
  }
  for (const r of status?.rejections ?? []) {
    if (atMs(r.at))
      out.push({
        key: `rej-${r.subject}-${r.at}`,
        at: r.at!,
        tone: 'fail',
        text: `草稿 ${r.subject ?? ''} 被拒绝`.replace('  ', ' '),
      })
  }
  for (const r of status?.requirements ?? []) {
    if (atMs(r.last_run))
      out.push({
        key: `run-${r.id}`,
        at: r.last_run!,
        tone: 'run',
        text: `${r.id} 最近运行${r.title ? ` · ${r.title}` : ''}`,
      })
  }
  return out.sort((a, b) => atMs(b.at) - atMs(a.at)).slice(0, limit)
}
