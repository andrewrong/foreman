import type { Req, Service, ServicesData, StatusData, Wait } from './types'

export type Tone = 'ok' | 'warn' | 'fail' | 'run' | 'wait' | 'mute'

// Service status. Anything other than the keeper saying "ok" or "problem" is
// unknown: it is never counted or drawn as healthy.
export type ServiceState = 'ok' | 'problem' | 'unknown'

export function serviceState(s: Service): ServiceState {
  if (s.status === 'down') return 'problem' // the recorded process is gone
  return s.status === 'ok' || s.status === 'problem' ? s.status : 'unknown'
}

export function isProblem(s: Service): boolean {
  return serviceState(s) === 'problem'
}

export function countServices(list: Service[]) {
  const c = { ok: 0, problem: 0, unknown: 0 }
  for (const s of list) c[serviceState(s)]++
  return c
}

export const STAGES = ['code', 'check', 'review', 'merge'] as const
export const OTHER_STAGE = '其他'

export interface StageGroup {
  stage: string
  reqs: Req[]
}

// groupByStage keeps the pipeline order and puts requirements outside any
// stage (drafts, parked) last.
export function groupByStage(reqs: Req[]): StageGroup[] {
  const known = new Set<string>(STAGES)
  const by = new Map<string, Req[]>()
  for (const r of reqs) {
    const key = r.stage || OTHER_STAGE
    by.set(key, [...(by.get(key) ?? []), r])
  }
  const order = [...STAGES.filter((s) => by.has(s)), ...[...by.keys()].filter((k) => !known.has(k) && k !== OTHER_STAGE), ...(by.has(OTHER_STAGE) ? [OTHER_STAGE] : [])]
  return order.map((stage) => ({ stage, reqs: by.get(stage) ?? [] }))
}

// reqTone ranks what needs attention first: failed, then waiting for the
// owner, then a foreman hold, then running, then everything idle.
export function reqTone(r: Req, asks: Wait[]): Tone {
  const hold = r.hold ?? 'none'
  if (hold === 'rescue' || hold === 'replan' || r.note) return 'fail'
  if (hold === 'owner' || asks.some((a) => a.req_id === r.id && a.kind === 'ask')) return 'wait'
  if (hold === 'foreman') return 'warn'
  if (hold === 'parked') return 'mute'
  if (r.state === 'running') return 'run'
  return 'mute'
}

export function reqLabel(r: Req): string {
  const hold = r.hold ?? 'none'
  return hold !== 'none' ? hold : r.state || r.phase || '—'
}

export function openAsks(d: StatusData): Wait[] {
  return (d.waiting ?? []).filter((w) => !w.dev)
}

// openAskList: the questions waiting for the owner (the nav badge and the
// attention list both count these).
export function openAskList(d: StatusData): Wait[] {
  return openAsks(d).filter((w) => w.kind === 'ask')
}

export interface Failure {
  key: string
  source: string
  detail: string
  at?: string
}

// failures gathers what went wrong recently from local data only: rejected
// inbox drafts, a requirement's last bad Run, and services whose last deploy
// did not end ok.
export function failures(status: StatusData | null, services: ServicesData | null): Failure[] {
  const out: Failure[] = []
  for (const r of status?.rejections ?? []) {
    out.push({ key: `rej-${r.subject}-${r.at}`, source: `草稿 ${r.subject ?? ''}`.trim(), detail: r.message ?? '被拒绝', at: r.at })
  }
  for (const r of status?.requirements ?? []) {
    const rescue = r.hold === 'rescue' || r.hold === 'replan'
    if (r.note || rescue) out.push({ key: `req-${r.id}`, source: r.id, detail: r.note || r.reason || (r.hold ?? ''), at: r.last_run })
  }
  for (const s of services?.services ?? []) {
    const d = s.last_deploy
    if (d && d.result && d.result !== 'ok') out.push({ key: `dep-${s.name}`, source: `部署 ${s.name}`, detail: `${d.result}${d.detail ? `: ${d.detail}` : ''}`, at: d.time })
  }
  return out.sort((a, b) => atMs(b.at) - atMs(a.at))
}

// atMs is the timestamp in ms, or 0 when absent or the zero time, so
// undated failures sort last.
export function atMs(at?: string): number {
  const t = at ? Date.parse(at) : NaN
  return t > 0 ? t : 0
}

// ago renders a coarse relative time in Chinese, or '' when there is no real time.
export function ago(at: string | undefined, now: number): string {
  const t = atMs(at)
  if (!t) return ''
  const min = Math.max(0, Math.floor((now - t) / 60_000))
  if (min < 1) return '刚刚'
  if (min < 60) return `${min} 分钟前`
  if (min < 1440) return `${Math.floor(min / 60)} 小时前`
  return `${Math.floor(min / 1440)} 天前`
}
