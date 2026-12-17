import { useMemo } from 'react'
import { useEnvelope } from './data'
import { serviceState } from './overview'
import type { CheckResult, Episode, Service, ServicesHistoryData } from './types'

// HistoryState is the failure history by service name, or why there is none.
// A failed fetch leaves no map, so a page never reads "no failures" from it.
export interface HistoryState {
  byName: Map<string, Episode[]> | null
  checksByName: Map<string, CheckResult[]> | null
  failure: string | null
}

// useServicesHistory reads /api/services/history through the shared
// envelope hook and keys the episodes by service name.
export function useServicesHistory(): HistoryState {
  const { env, failure, loaded } = useEnvelope<ServicesHistoryData>('/api/services/history')
  return useMemo(() => {
    const list = env?.data?.services
    if (list) return { byName: new Map(list.map((s) => [s.name, s.episodes])), checksByName: new Map(list.map((s) => [s.name, s.checks ?? []])), failure: null }
    return { byName: null, checksByName: null, failure: loaded ? (failure ?? env?.error ?? '历史不可用') : null }
  }, [env, failure, loaded])
}

const RANK: Record<string, number> = { down: 0, problem: 1, unknown: 2 }

// problemFirst orders services down, problem, unknown, then healthy; within a
// rank the keeper's own order is kept.
export function problemFirst(list: Service[]): Service[] {
  const rank = (s: Service) => (s.status === 'down' ? RANK.down! : (RANK[serviceState(s)] ?? 3))
  return list.map((s, i) => ({ s, i })).sort((a, b) => rank(a.s) - rank(b.s) || a.i - b.i).map((x) => x.s)
}
