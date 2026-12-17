import type { Envelope } from './types'

// getEnvelope reads one loopback endpoint. The server answers an envelope even
// for upstream failures (daemon.up=false, or error set), so a non-2xx body that
// parses as an envelope is returned as is; anything else throws.
export async function getEnvelope<T>(path: string): Promise<Envelope<T>> {
  const res = await fetch(path, { headers: { Accept: 'application/json' } })
  let body: unknown
  try {
    body = await res.json()
  } catch {
    throw new Error(`${path}: HTTP ${res.status}, not JSON`)
  }
  if (!isEnvelope<T>(body)) throw new Error(`${path}: HTTP ${res.status}, not an envelope`)
  return body
}

function isEnvelope<T>(v: unknown): v is Envelope<T> {
  if (typeof v !== 'object' || v === null) return false
  const e = v as Record<string, unknown>
  return typeof e.daemon === 'object' && e.daemon !== null && 'data' in e
}
