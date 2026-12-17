import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { getEnvelope } from './api'
import type { PrsData } from './prs'
import type { Envelope, ServicesData, StatusData } from './types'

// A slot is one endpoint's latest answer: an envelope, or the reason there is
// none. A failed fetch clears the envelope, so stale data is never shown as
// current and nothing is ever inferred healthy from a missing answer.
export interface Slot<T> {
  env: Envelope<T> | null
  failure: string | null
}

export interface ApiState {
  status: Slot<StatusData>
  services: Slot<ServicesData>
  // prs is the PR mirror the daemon keeps; reading it never reaches GitHub.
  prs: Slot<PrsData>
  loaded: boolean
  loading: boolean
  // fetchedAt is when the data was fetched (ms); relative times are measured from it.
  fetchedAt: number
  refresh: () => void
}

export const REFRESH_MS = 30_000

const empty = { env: null, failure: null }
const Ctx = createContext<ApiState | null>(null)

async function load<T>(path: string): Promise<Slot<T>> {
  try {
    return { env: await getEnvelope<T>(path), failure: null }
  } catch (e) {
    return { env: null, failure: e instanceof Error ? e.message : String(e) }
  }
}

// ApiProvider fetches the local endpoints at mount, on refresh(), and every
// REFRESH_MS. Nothing here reaches GitHub; the server only reads local state.
export function ApiProvider({ children }: { children: ReactNode }) {
  const [status, setStatus] = useState<Slot<StatusData>>(empty)
  const [services, setServices] = useState<Slot<ServicesData>>(empty)
  const [prs, setPrs] = useState<Slot<PrsData>>(empty)
  const [loaded, setLoaded] = useState(false)
  const [loading, setLoading] = useState(false)
  const [fetchedAt, setFetchedAt] = useState(0)
  const alive = useRef(true)

  const fetchAll = useCallback(async () => {
    const [s, v, p] = await Promise.all([load<StatusData>('/api/v1/status'), load<ServicesData>('/api/services'), load<PrsData>('/api/prs')])
    if (!alive.current) return
    setStatus(s)
    setServices(v)
    setPrs(p)
    setFetchedAt(Date.now())
    setLoaded(true)
    setLoading(false)
  }, [])

  // refresh is the manual button: it shows the spinner; the timer refreshes quietly.
  const refresh = useCallback(() => {
    setLoading(true)
    void fetchAll()
  }, [fetchAll])

  useEffect(() => {
    alive.current = true
    void fetchAll()
    const t = setInterval(() => void fetchAll(), REFRESH_MS)
    return () => {
      alive.current = false
      clearInterval(t)
    }
  }, [fetchAll])

  const value = useMemo(() => ({ status, services, prs, loaded, loading, fetchedAt, refresh }), [status, services, prs, loaded, loading, fetchedAt, refresh])
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>
}

export function useApi(): ApiState {
  const v = useContext(Ctx)
  if (!v) throw new Error('useApi outside ApiProvider')
  return v
}

export interface Fetched<T> {
  env: Envelope<T> | null
  failure: string | null
  loaded: boolean
}

// useEnvelope reads one local endpoint and re-reads it whenever the shared
// refresh lands (fetchedAt changes), so pages tick with the provider and never
// poll on their own. A failure clears the data.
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
