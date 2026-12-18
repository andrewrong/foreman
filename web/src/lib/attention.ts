import { isProblem, openAskList, type Tone } from './overview'
import { failingCi, syncFailed, syncNote, type PrsData } from './prs'
import type { Service, ServicesData, StatusData, Wait } from './types'

export interface AttentionItem {
  key: string
  tone: Tone
  // verb is the short action the owner takes (回答, 恢复或取消, ...).
  verb: string
  title: string
  desc: string
  // icon picks the row's glyph: a disk problem draws a disk, the rest a warning.
  icon?: 'disk' | 'alert'
  to: string
  // act is the write operation the item offers in place (D-507).
  act?: { kind: 'ask'; ask: Wait } | { kind: 'req'; id: string; resume: boolean }
}

export interface Inputs {
  status: StatusData | null
  services: ServicesData | null
  prs: PrsData | null
  now: number
}

const FINISHED = new Set(['done', 'dropped', 'rejected'])
const reqLink = (id: string, anchor: string) => `/pipeline/${encodeURIComponent(id)}#${anchor}`

// ownerItems are the requirements foreman cannot move without the owner: an
// open ask (回答), a hold the owner has to decide (审批), a rescue/replan hold
// or a hand-off meant for the owner (恢复或取消). CI failures are not here:
// foreman retries them itself, and a PR that waits on the owner already shows
// up as an ask or an owner hold (D-504).
function ownerItems(status: StatusData): AttentionItem[] {
  const out: AttentionItem[] = []
  const asked = new Set<string>()
  for (const a of openAskList(status)) {
    const id = a.req_id ?? ''
    asked.add(id)
    out.push({ key: `ask-${id}-${a.ref}`, tone: 'wait', verb: '回答', title: `${id} 在等你回答`.trim(), desc: a.title || a.text || a.ref || '', to: reqLink(id, 'asks'), act: { kind: 'ask', ask: a } })
  }
  for (const r of status.requirements ?? []) {
    if (FINISHED.has(r.phase ?? '') || asked.has(r.id)) continue
    const hold = r.hold ?? 'none'
    if (hold === 'rescue' || hold === 'replan' || (r.phase === 'handed_off' && (r.handoff_class ?? 'owner') === 'owner')) {
      out.push({ key: `req-${r.id}`, tone: 'fail', verb: '恢复或取消', title: `${r.id} ${r.title ?? ''}`.trim(), desc: r.note || r.reason || (r.phase === 'handed_off' ? '已移交，等你处理' : `需要${hold === 'replan' ? '重新规划' : '救援'}`), to: reqLink(r.id, 'status'), act: { kind: 'req', id: r.id, resume: r.phase === 'handed_off' } })
    } else if (hold === 'owner') {
      out.push({ key: `req-${r.id}`, tone: 'wait', verb: r.phase === 'ci_wait' || r.phase === 'merging' ? '合并前审批' : '审批', title: `${r.id} ${r.title ?? ''}`.trim(), desc: '等你决定', to: reqLink(r.id, 'status') })
    }
  }
  return out
}

// serviceProblem names the first problem of a service in a few words for the
// alert row's title. Keys it does not know read as a generic abnormality.
function serviceProblem(s: Service): { label: string; icon: 'disk' | 'alert' } {
  if (s.status === 'down') return { label: '已宕机', icon: 'alert' }
  const key = s.problems?.[0]?.key ?? ''
  if (key.startsWith('disk')) return { label: '磁盘将满', icon: 'disk' }
  if (key === 'error_spike') return { label: '错误激增', icon: 'alert' }
  if (key.startsWith('health')) return { label: '健康检查不稳定', icon: 'alert' }
  return { label: '服务异常', icon: 'alert' }
}

// attention is what the owner has to act on, most urgent first: asks and
// requirements waiting for the owner, problem services, PR sync trouble. Missing
// data is never read as "fine"; the caller decides whether the list may be
// called quiet.
export function attention({ status, services, prs, now }: Inputs): AttentionItem[] {
  const out: AttentionItem[] = status ? ownerItems(status) : []
  for (const s of services?.services ?? []) {
    if (!isProblem(s)) continue
    const why = s.status === 'down' ? '服务已宕机' : (s.problems?.[0]?.detail ?? s.detail ?? '服务异常')
    const p = serviceProblem(s)
    out.push({ key: `svc-${s.name}`, tone: 'fail', verb: '检查', title: `${s.name}：${p.label}`, desc: why, icon: p.icon, to: `/services/${encodeURIComponent(s.name)}` })
  }
  for (const p of syncFailed(prs)) {
    out.push({ key: `sync-${p.project}`, tone: 'warn', verb: '查看', title: 'PR 同步失败', desc: syncNote(p, now), to: '/prs' })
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
    services: (i.services?.services ?? []).filter(isProblem).length,
    pipeline: i.status ? openAskList(i.status).length : 0,
    prs: failingCi(i.prs).length,
  }
}
