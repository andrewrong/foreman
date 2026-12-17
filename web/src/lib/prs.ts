import { ago, type Tone } from './overview'

// Wire types of GET /api/prs (foremand /v1/prs, internal/api/server.PRs).
// The page only reads the mirror the daemon keeps; it never reaches GitHub.
export interface Pr {
  number: number
  title?: string
  url?: string
  author?: string
  state?: string
  draft?: boolean
  head_branch?: string
  base_branch?: string
  ci?: string
  review?: string
  req_id?: string
  created_at?: string
  updated_at?: string
  merged_at?: string
}

export interface PrProject {
  project: string
  repo?: string
  last_synced_at?: string
  sync_error?: string
  backoff_until?: string
  prs?: Pr[]
}

export interface PrsData {
  projects?: PrProject[]
}

export type PrFilter = 'open' | 'merged' | 'closed'
export const FILTERS: { key: PrFilter; label: string }[] = [
  { key: 'open', label: '打开' },
  { key: 'merged', label: '已合并' },
  { key: 'closed', label: '已关闭' },
]

export function filterPrs(prs: Pr[] | undefined, f: PrFilter): Pr[] {
  return (prs ?? []).filter((p) => p.state === f)
}

export function countPrs(prs: Pr[] | undefined, f: PrFilter): number {
  return filterPrs(prs, f).length
}

interface Label {
  text: string
  tone: Tone
}

const CI: Record<string, Label> = {
  success: { text: 'CI 通过', tone: 'ok' },
  failure: { text: 'CI 失败', tone: 'fail' },
  error: { text: 'CI 出错', tone: 'fail' },
  pending: { text: 'CI 进行中', tone: 'run' },
  none: { text: '无 CI', tone: 'mute' },
}

const REVIEW: Record<string, Label> = {
  approved: { text: '已通过', tone: 'ok' },
  changes_requested: { text: '要求修改', tone: 'warn' },
  review_required: { text: '待评审', tone: 'wait' },
}

// An enum value this build does not know is shown as it came, in a neutral tone.
export function ciLabel(v: string | undefined): Label | null {
  if (!v) return null
  return CI[v] ?? { text: v, tone: 'mute' }
}

export function reviewLabel(v: string | undefined): Label | null {
  if (!v) return null
  return REVIEW[v] ?? { text: v, tone: 'mute' }
}

export const STATE: Record<string, Label> = {
  open: { text: '打开', tone: 'run' },
  merged: { text: '已合并', tone: 'ok' },
  closed: { text: '已关闭', tone: 'mute' },
}

// safeHref returns the url only when it is a plain https link.
export function safeHref(url: string | undefined): string | null {
  if (!url) return null
  try {
    return new URL(url).protocol === 'https:' ? url : null
  } catch {
    return null
  }
}

// A PR with the project it belongs to, for cross-project views.
export interface ProjectPr extends Pr {
  project: string
}

export function allPrs(d: PrsData | null | undefined): ProjectPr[] {
  return (d?.projects ?? []).flatMap((p) => (p.prs ?? []).map((pr) => ({ ...pr, project: p.project })))
}

export function ciFailing(pr: Pr): boolean {
  return pr.state === 'open' && (pr.ci === 'failure' || pr.ci === 'error')
}

export function failingCi(d: PrsData | null | undefined): ProjectPr[] {
  return allPrs(d).filter(ciFailing)
}

export function syncFailed(d: PrsData | null | undefined): PrProject[] {
  return (d?.projects ?? []).filter((p) => !!p.sync_error)
}

// syncNote is the owner-facing account of a failed sync: what it means for
// the data on screen and how old that data is. The backend's own error text
// is never shown.
export function syncNote(p: PrProject, now: number): string {
  const age = ago(p.last_synced_at, now)
  return age ? `${p.project} 同步暂时失败，显示的是 ${age}的数据` : `${p.project} 同步暂时失败，还没有成功同步过`
}

// stalestSync is the oldest last_synced_at across projects that have synced
// at all: how old the mirrored data on screen can be. Undefined when no
// project has ever synced.
export function stalestSync(d: PrsData | null | undefined): string | undefined {
  const ts = (d?.projects ?? []).map((p) => p.last_synced_at).filter((t): t is string => !!t && !Number.isNaN(Date.parse(t)))
  if (ts.length === 0) return undefined
  return ts.reduce((a, b) => (Date.parse(a) <= Date.parse(b) ? a : b))
}

// PrIndex joins pipeline requirements to the mirror: by the req_id a PR
// carries, else by the PR number the requirement records (same project).
export interface PrIndex {
  byReq: Map<string, ProjectPr>
  byNum: Map<string, ProjectPr>
}

export function prIndex(d: PrsData | null | undefined): PrIndex {
  const byReq = new Map<string, ProjectPr>()
  const byNum = new Map<string, ProjectPr>()
  for (const p of allPrs(d)) {
    if (p.req_id) byReq.set(p.req_id, p)
    byNum.set(`${p.project}#${p.number}`, p)
  }
  return { byReq, byNum }
}
