import { useEffect, useState } from 'react'
import { getEnvelope } from './api'
import { useApi } from './data'
import type { Envelope } from './types'

export interface Fetched<T> {
  env: Envelope<T> | null
  failure: string | null
  loaded: boolean
}

// useEnvelope reads one local endpoint and re-reads it whenever the shared
// status refresh lands (fetchedAt changes), so the page ticks with the
// provider and never polls on its own. A failure clears the data.
export function useEnvelope<T>(path: string): Fetched<T> {
  const { fetchedAt } = useApi()
  const [state, setState] = useState<Fetched<T>>({ env: null, failure: null, loaded: false })
  useEffect(() => {
    let live = true
    getEnvelope<T>(path)
      .then((env) => live && setState({ env, failure: null, loaded: true }))
      .catch((e: unknown) => live && setState({ env: null, failure: e instanceof Error ? e.message : String(e), loaded: true }))
    return () => {
      live = false
    }
  }, [path, fetchedAt])
  return state
}
