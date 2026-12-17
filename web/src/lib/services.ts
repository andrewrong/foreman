import { useMemo } from 'react'
import { useEnvelope } from './data'
import type { Episode, ServicesHistoryData } from './types'

// HistoryState is the failure history by service name, or why there is none.
// A failed fetch leaves no map, so a page never reads "no failures" from it.
export interface HistoryState {
  byName: Map<string, Episode[]> | null
  failure: string | null
}

// useServicesHistory reads /api/services/history through the shared
// envelope hook and keys the episodes by service name.
export function useServicesHistory(): HistoryState {
  const { env, failure, loaded } = useEnvelope<ServicesHistoryData>('/api/services/history')
  return useMemo(() => {
    const list = env?.data?.services
    if (list) return { byName: new Map(list.map((s) => [s.name, s.episodes])), failure: null }
    return { byName: null, failure: loaded ? (failure ?? env?.error ?? '历史不可用') : null }
  }, [env, failure, loaded])
}
