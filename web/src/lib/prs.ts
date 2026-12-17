import { useCallback, useEffect, useRef, useState } from 'react'
import { getEnvelope } from './api'
import type { Tone } from './overview'
import type { Envelope } from './types'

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

export interface PrsState {
  env: Envelope<PrsData> | null
  failure: string | null
  loaded: boolean
  // at is when the data was fetched (ms); relative times are measured from it.
  at: number
}

const REFRESH_MS = 30_000

// usePrs reads the local mirror endpoint at mount and every REFRESH_MS. A failed
// read clears the data: stale rows are never shown as current.
export function usePrs(): PrsState {
  const [state, setState] = useState<PrsState>({ env: null, failure: null, loaded: false, at: 0 })
  const alive = useRef(true)
  const fetchOnce = useCallback(async () => {
    let next: PrsState
    try {
      next = { env: await getEnvelope<PrsData>('/api/prs'), failure: null, loaded: true, at: Date.now() }
    } catch (e) {
      next = { env: null, failure: e instanceof Error ? e.message : String(e), loaded: true, at: Date.now() }
    }
    if (alive.current) setState(next)
  }, [])
  useEffect(() => {
    alive.current = true
    void fetchOnce()
    const t = setInterval(() => void fetchOnce(), REFRESH_MS)
    return () => {
      alive.current = false
      clearInterval(t)
    }
  }, [fetchOnce])
  return state
}
