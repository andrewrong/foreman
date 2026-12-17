import { openAsks, serviceState, type Tone } from './overview'
import { failingCi, syncFailed, syncNote, type PrsData } from './prs'
import type { ServicesData, StatusData } from './types'

export interface AttentionItem {
  key: string
  tone: Tone
  title: string
  desc: string
  to: string
}

export interface Inputs {
  status: StatusData | null
  services: ServicesData | null
  prs: PrsData | null
  now: number
}

// attention is what the owner has to look at, most urgent first: asks,
// problem services, failing CI, PR sync trouble. Missing data is never read
// as "fine"; the caller decides whether the list may be called quiet.
export function attention({ status, services, prs, now }: Inputs): AttentionItem[] {
  const out: AttentionItem[] = []
  for (const a of status ? openAsks(status).filter((w) => w.kind === 'ask') : []) {
    out.push({ key: `ask-${a.req_id}-${a.ref}`, tone: 'wait', title: `${a.req_id ?? ''} 在等你回答`.trim(), desc: a.title || a.text || a.ref || '', to: `/pipeline/${encodeURIComponent(a.req_id ?? '')}` })
  }
  for (const s of services?.services ?? []) {
    if (serviceState(s) !== 'problem') continue
    const why = s.status === 'down' ? '服务已宕机' : (s.problems?.[0]?.detail ?? s.detail ?? '服务异常')
    out.push({ key: `svc-${s.name}`, tone: 'fail', title: s.name, desc: why, to: `/services/${encodeURIComponent(s.name)}` })
  }
  for (const p of failingCi(prs)) {
    out.push({ key: `ci-${p.project}-${p.number}`, tone: 'fail', title: `PR #${p.number} CI 失败`, desc: `${p.project} · ${p.title ?? ''}`, to: '/prs' })
  }
  for (const p of syncFailed(prs)) {
    out.push({ key: `sync-${p.project}`, tone: 'warn', title: 'PR 同步失败', desc: syncNote(p, now), to: '/prs' })
  }
  return out
}

// complete is true when every source answered, so an empty list may be said
// to mean "nothing needs you".
export function complete(i: Inputs): boolean {
  return !!(i.status && i.services && i.prs)
}

export interface NavCounts {
  services: number
  pipeline: number
  prs: number
}

// navCounts are the nav badges: problem services, open asks, failing CI.
export function navCounts(i: Pick<Inputs, 'status' | 'services' | 'prs'>): NavCounts {
  return {
    services: (i.services?.services ?? []).filter((s) => serviceState(s) === 'problem').length,
    pipeline: i.status ? openAsks(i.status).filter((w) => w.kind === 'ask').length : 0,
    prs: failingCi(i.prs).length,
  }
}
