import { atMs, type Tone } from './overview'
import type { Req, StatusData, Wait } from './types'

// Blueprint flow (D-223/D-253): the requirement's phase is the only position;
// there are no steps rows.
export const BP_STAGES = [
  { key: 'queued', label: '排队' },
  { key: 'coding', label: '编码' },
  { key: 'checking', label: '检查' },
  { key: 'reviewing', label: '评审' },
  { key: 'ci_wait', label: 'CI' },
  { key: 'merging', label: '合并' },
] as const
// Legacy flow: the step rows give a stage name.
const LEGACY_STAGES = [
  { key: 'code', label: '编码' },
  { key: 'check', label: '检查' },
  { key: 'review', label: '评审' },
  { key: 'merge', label: '合并' },
] as const

export interface Stage {
  key: string
  label: string
  current: boolean
}

// stageSequence is the stage list of the requirement's flow with the current
// position marked; no stage is current when the requirement is outside the
// sequence (waiting, handed off, held).
export function stageSequence(r: Req): Stage[] {
  const bp = BP_STAGES.some((s) => s.key === r.phase)
  const legacy = !bp && LEGACY_STAGES.some((s) => s.key === r.stage)
  const seq = legacy ? LEGACY_STAGES : BP_STAGES
  const at = legacy ? r.stage : r.phase
  return seq.map((s) => ({ key: s.key, label: s.label, current: s.key === at }))
}

export type PipeStatus = 'ask' | 'failed' | 'running' | 'quota' | 'blocked' | 'hold' | 'queued'

export const STATUS_VIEW: Record<PipeStatus, { tone: Tone; text: string }> = {
  ask: { tone: 'wait', text: '等待回答' },
  failed: { tone: 'fail', text: '失败' },
  running: { tone: 'run', text: '运行中' },
  quota: { tone: 'warn', text: '额度暂停' },
  blocked: { tone: 'mute', text: '等待前置' },
  hold: { tone: 'warn', text: '暂停' },
  queued: { tone: 'mute', text: '排队' },
}

const LIVE = new Set(['running', 'pending'])

// liveReqIds are the requirements a live session works on right now: a
// running check or coder Run counts even though the blueprint flow never
// writes a "running" state (D-497).
export function liveReqIds(d: StatusData | null | undefined): Set<string> {
  const ids = new Set<string>()
  for (const s of d?.sessions ?? []) if (s.status && LIVE.has(s.status)) ids.add(s.req_id)
  for (const r of d?.requirements ?? []) if (r.state === 'running') ids.add(r.id)
  return ids
}

export interface Facts {
  live: Set<string>
  asks: Wait[]
}

export function factsOf(d: StatusData | null | undefined): Facts {
  return { live: liveReqIds(d), asks: (d?.waiting ?? []).filter((w) => w.kind === 'ask' && !w.dev) }
}

export function openAskFor(r: Req, f: Facts): Wait | undefined {
  return f.asks.find((a) => a.req_id === r.id)
}

// pipeStatus ranks what the owner must see first: waiting on an ask, failed,
// running, paused for quota, blocked by a prerequisite, any other hold.
export function pipeStatus(r: Req, f: Facts): PipeStatus {
  const hold = r.hold ?? 'none'
  if (openAskFor(r, f) || hold === 'owner') return 'ask'
  if (hold === 'rescue' || hold === 'replan' || r.phase === 'handed_off' || r.note) return 'failed'
  if (f.live.has(r.id)) return 'running'
  if (r.wait_cause) return r.wait_cause.startsWith('模型额度') ? 'quota' : 'hold'
  if (r.bp_reason === 'deps' || (r.wait_for ?? []).length > 0) return 'blocked'
  if (hold !== 'none' || r.bp_reason || r.phase?.startsWith('hold_')) return 'hold'
  return 'queued'
}

// problemText is the latest thing wrong with the requirement, or ''.
export function problemText(r: Req, f: Facts): string {
  const ask = openAskFor(r, f)
  if (ask) return `提问：${ask.title || ask.text || ask.ref || ''}`
  if (r.wait_cause) return r.wait_cause
  if (r.note) return r.note
  if (r.fault) return `故障：${r.fault}`
  if ((r.wait_for ?? []).length > 0) return `等待前置 ${(r.wait_for ?? []).join('、')}`
  const why = r.bp_reason || r.bp_hold || r.reason
  return why ? `原因：${why}` : ''
}

// problemAt is when the problem happened (the note's time), for "x ago".
export function problemAt(r: Req): string | undefined {
  return atMs(r.note_at) ? r.note_at : undefined
}

export function duration(ms: number): string {
  const min = Math.max(0, Math.floor(ms / 60_000))
  if (min < 1) return '不到 1 分钟'
  if (min < 60) return `${min} 分钟`
  const h = Math.floor(min / 60)
  if (min < 1440) return min % 60 ? `${h} 小时 ${min % 60} 分钟` : `${h} 小时`
  return `${Math.floor(min / 1440)} 天`
}

// elapsedText is how long the live session has run, or '' when none does.
export function elapsedText(r: Req, d: StatusData | null | undefined, now: number): string {
  let from = 0
  for (const s of d?.sessions ?? []) {
    if (s.req_id === r.id && s.status && LIVE.has(s.status)) from = from ? Math.min(from, atMs(s.started_at) || from) : atMs(s.started_at)
  }
  return from ? `已运行 ${duration(now - from)}` : ''
}

// projectOf reads the project from the id R-<project>-<n>.
export function projectOf(id: string): string {
  const m = /^R-(.+)-\d+$/.exec(id)
  return m?.[1] ?? '其他'
}

export interface ProjectGroup {
  project: string
  reqs: Req[]
}

export function groupByProject(reqs: Req[]): ProjectGroup[] {
  const by = new Map<string, Req[]>()
  for (const r of reqs) by.set(projectOf(r.id), [...(by.get(projectOf(r.id)) ?? []), r])
  return [...by.keys()].sort().map((project) => ({ project, reqs: by.get(project) ?? [] }))
}

// Finished phases: not active, shown in the recent section.
export const FINISHED_VIEW: Record<string, { tone: Tone; text: string }> = {
  done: { tone: 'ok', text: '已完成' },
  dropped: { tone: 'mute', text: '已放弃' },
  rejected: { tone: 'fail', text: '已拒绝' },
}

export function finishedText(r: Req): { tone: Tone; text: string } {
  if (r.phase === 'done' && r.pr?.state === 'merged') return { tone: 'ok', text: '已合并' }
  return FINISHED_VIEW[r.phase ?? ''] ?? { tone: 'mute', text: r.phase || '—' }
}

// prHref only ever returns an https url, so a bad value never becomes a link.
export function prHref(r: Req): string | null {
  const u = r.pr?.url
  return u && /^https:\/\//.test(u) ? u : null
}

