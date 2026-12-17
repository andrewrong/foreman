// Wire types of the two endpoints the SPA reads. Every field except the
// envelope is optional on purpose: the daemon adds fields over time and the
// SPA must degrade, never throw, on a field it does not find.

export interface Envelope<T> {
  generated_at: string
  build: string
  daemon: { up: boolean }
  data: T | null
  error?: string
}

// GET /api/v1/status: foremand's /v1/status (internal/api/server.Status).
export interface Req {
  id: string
  title?: string
  priority?: string
  phase?: string
  hold?: string
  step?: string
  state?: string
  stage?: string
  reason?: string
  note?: string
  gate_wait?: string
  wait_for?: string[]
  last_run?: string
}

export interface Wait {
  kind?: string
  req_id?: string
  ref?: string
  text?: string
  title?: string
  situation?: string
  deadline?: string
  dev?: boolean
}

export interface Session {
  run_id: string
  req_id: string
  role?: string
  status?: string
  alive?: boolean
}

export interface Rejection {
  at?: string
  subject?: string
  message?: string
}

export interface StatusData {
  now?: string
  daemon?: string
  breaker?: string
  health?: string[]
  issues?: string[]
  requirements?: Req[]
  sessions?: Session[]
  waiting?: Wait[]
  rejections?: Rejection[]
  cost?: { today_usd: number; today_runs: number; week_usd: number; week_runs: number }
  db_unavailable?: string
}

// GET /api/services: the keeper's files (internal/keeper/peek.Snapshot).
export interface Service {
  name: string
  status?: string
  way?: string
  project?: string
  since?: string
  detail?: string
  version?: string
  health_bad?: number
  problems?: { key?: string; detail?: string; since?: string }[]
  last_deploy?: { result?: string; detail?: string; from?: string; to?: string; time?: string } | null
  unavailable?: { reason?: string; since?: string } | null
}

export interface ServicesData {
  keeper?: string
  services?: Service[]
}

// GET /api/services/history: bad stretches per service over the last window_days.
export interface Episode {
  source: string
  started: string
  ended: string
  detail?: string
}

export interface ServicesHistoryData {
  window_days?: number
  services?: { name: string; episodes: Episode[] }[]
}
