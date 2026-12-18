import type { QuotaStatus, StatusData } from './types'

// WINDOWS are the quota windows the daemon reads, in display order (D-515).
export const WINDOWS = [
  { key: '5h', label: '5 小时' },
  { key: '7d', label: '7 天' },
] as const

// quotaOf is the daemon's quota reading (the pause line and each window), or
// null for a daemon that sends none. The page holds no threshold of its own.
export function quotaOf(d: StatusData | null | undefined): QuotaStatus | null {
  return d?.resources?.quota ?? null
}

// fmtTokens writes a count the short way: 900K, 1.25M.
export function fmtTokens(n: number): string {
  if (n >= 1_000_000) return `${+(n / 1_000_000).toFixed(2)}M`
  if (n >= 1_000) return `${+(n / 1_000).toFixed(n >= 100_000 ? 0 : 1)}K`
  return String(n)
}
