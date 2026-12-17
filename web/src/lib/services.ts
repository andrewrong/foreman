import { useEffect, useState } from 'react'
import { getEnvelope } from './api'
import type { Episode, ServicesHistoryData } from './types'

// HistoryState is the failure history by service name, or why there is none.
// A failed fetch leaves no map, so a page never reads "no failures" from it.
export interface HistoryState {
  byName: Map<string, Episode[]> | null
  failure: string | null
}

// useServicesHistory reads /api/services/history at mount and whenever
// fetchedAt (the shared refresh stamp) changes.
export function useServicesHistory(fetchedAt: number): HistoryState {
  const [state, setState] = useState<HistoryState>({ byName: null, failure: null })
  useEffect(() => {
    let alive = true
    getEnvelope<ServicesHistoryData>('/api/services/history')
      .then((env) => {
        if (!alive) return
        const list = env.data?.services
        setState(
          list ? { byName: new Map(list.map((s) => [s.name, s.episodes])), failure: null } : { byName: null, failure: env.error ?? '历史不可用' },
        )
      })
      .catch((e: unknown) => {
        if (alive) setState({ byName: null, failure: e instanceof Error ? e.message : String(e) })
      })
    return () => {
      alive = false
    }
  }, [fetchedAt])
  return state
}

// newestFirst orders episodes by start time, newest first.
export function newestFirst(eps: Episode[]): Episode[] {
  return [...eps].sort((a, b) => Date.parse(b.started) - Date.parse(a.started))
}
