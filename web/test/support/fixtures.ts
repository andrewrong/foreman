import statusDown from '../../fixtures/status.down.golden.json'
import statusUp from '../../fixtures/status.up.golden.json'
import servicesDown from '../../fixtures/services.golden.json'
import statusRich from './status.rich.json'
import pipelineStatus from '../../fixtures/status.pipeline.golden.json'
import recentList from '../../fixtures/recent.golden.json'
import requirementDetail from '../../fixtures/requirement.golden.json'

// The Go golden fixtures are what the server really sends; services.golden.json
// is a daemon-down answer (the keeper's files are read either way).
export const goldenStatusUp = statusUp
export const goldenStatusDown = statusDown
export const goldenServicesDown = servicesDown
export const servicesUp = { ...servicesDown, daemon: { up: true } }
// A full /v1/status snapshot shaped like internal/api/server.Status.
export const richStatusUp = statusRich

// The Pipeline goldens are the bodies foremand really answers (a blueprint
// world: no steps rows, a live check run r2bb); the server wraps them in an
// envelope.
export const envelope = <T,>(data: T) => ({ generated_at: '2026-12-17T10:00:00Z', build: 'test', daemon: { up: true }, data })
export const pipelineStatusUp = envelope(pipelineStatus)
export const recentUp = envelope(recentList)
export const requirementUp = envelope(requirementDetail)

// stubApi answers the two endpoints with the given bodies (or a rejection).
export type Reply = unknown | Error
// extra answers further URLs (query string included) by exact match.
export function stubApi(status: Reply, services: Reply, extra: Record<string, Reply> = {}) {
  const calls: string[] = []
  const answer = (body: Reply): Promise<Response> =>
    body instanceof Error
      ? Promise.reject(body)
      : Promise.resolve(new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } }))
  const fn = (input: RequestInfo | URL) => {
    const url = String(input)
    calls.push(url)
    if (url === '/api/v1/status') return answer(status)
    if (url === '/api/services') return answer(services)
    if (url in extra) return answer(extra[url])
    return Promise.resolve(new Response('not found', { status: 404 }))
  }
  return { fn, calls }
}
