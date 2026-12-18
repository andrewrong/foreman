import { atMs } from './overview'
import type { StatusData } from './types'

// QUOTA_PAUSE_PCT is the 5-hour window level at which dispatch pauses (D-173).
// The daemon does not send the threshold, so the page states the documented one.
export const QUOTA_PAUSE_PCT = 90

export interface Quota {
  usedPct: number
  used: number
  limit: number
  resetsAt?: string
}

// quota5h is the fullest 5-hour model window the daemon reads (D-173: the
// limit that pauses dispatch), or null when there is no reading. Nothing is
// guessed: the meter writes the used percent as Capacity 100.
export function quota5h(d: StatusData | null | undefined): Quota | null {
  let best: Quota | null = null
  for (const m of d?.resources?.models ?? []) {
    if (!m.resource.endsWith('/5h') || !(m.limit > 0)) continue
    const usedPct = Math.min(100, Math.max(0, Math.round(((m.limit - m.remaining) / m.limit) * 100)))
    if (!best || usedPct > best.usedPct) best = { usedPct, used: m.limit - m.remaining, limit: m.limit, resetsAt: atMs(m.resets_at) ? m.resets_at : undefined }
  }
  return best
}

// fmtTokens writes a count the short way: 900K, 1.25M.
export function fmtTokens(n: number): string {
  if (n >= 1_000_000) return `${+(n / 1_000_000).toFixed(2)}M`
  if (n >= 1_000) return `${+(n / 1_000).toFixed(n >= 100_000 ? 0 : 1)}K`
  return String(n)
}
