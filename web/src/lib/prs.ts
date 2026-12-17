import type { Tone } from './overview'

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
