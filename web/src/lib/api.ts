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

// postOp asks the daemon, through the web server's allowlist, to run one
// operation (D-506). The custom header and JSON type are what the server's
// POST guards require; a refusal (429) or an outage (503) still carries an
// envelope. A network failure or a non-envelope answer throws. body carries
// the fields an operation takes (D-507); the server re-encodes them.
export async function postOp<T>(path: string, body: Record<string, unknown> = {}): Promise<{ status: number; env: Envelope<T> }> {
  const res = await fetch(path, {
    method: 'POST',
    headers: { Accept: 'application/json', 'Content-Type': 'application/json', 'X-Foreman-Web': '1' },
    body: JSON.stringify(body),
  })
  let answer: unknown
  try {
    answer = await res.json()
  } catch {
    throw new Error(`${path}: HTTP ${res.status}, not JSON`)
  }
  if (!isEnvelope<T>(answer)) throw new Error(`${path}: HTTP ${res.status}, not an envelope`)
  return { status: res.status, env: answer }
}
