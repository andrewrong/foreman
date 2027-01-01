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
  // Blueprint-flow facts (D-497): no steps rows exist there, so phase and
  // these fields are the only account of where a requirement is.
  bp_reason?: string
  wait_cause?: string
  bp_hold?: string
  handoff_class?: string
  fault?: string
  dropped_reason?: string
  note_at?: string
  last_ended?: string
  waited_by?: string[]
  pr?: PRRef | null
  // Where it is in 提出 → 开发 → 合并 → 上线 (D-572): proposed|dev|merged|live, absent outside the chain.
  chain?: string
  merge_sha?: string
}

export interface PRRef {
  number: number
  state?: string
  url?: string
}

// GET /api/v1/requirements/recent
export interface RecentData {
  requirements?: Req[]
}

// GET /api/v1/requirement?id=
export interface RunRow {
  id: string
  step?: string
  role?: string
  model?: string
  status?: string
  outcome?: string
  started_at?: string
  ended_at?: string
  note?: string
}

export interface AskRow {
  id: string
  status?: string
  what?: string
  category?: string
  answer?: string
  sent_at?: string
  deadline?: string
}

export interface RequirementData {
  req: Req
  runs?: RunRow[]
  asks?: AskRow[]
}

export interface Wait {
  kind?: string
  req_id?: string
  ref?: string
  text?: string
  title?: string
  situation?: string
  options?: AskOption[]
  deadline?: string
  dev?: boolean
}

// AskOption is one answer an open ask offers (D-507: the web console answers with it).
export interface AskOption {
  id: string
  label: string
  effect?: string
}

export interface Session {
  run_id: string
  req_id: string
  role?: string
  status?: string
  alive?: boolean
  started_at?: string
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
  // The usage card's data (D-504): quota readings, today's tokens, the D-173 pause end.
  resources?: { models?: ResLine[]; quota?: QuotaStatus }
  tokens?: TokenUsage
  quota_pause_until?: string
}

// QuotaStatus is resources.quota (D-515): the latest reading of each Claude
// Code window and the used percent from which the gate pauses model work.
export interface QuotaWindow {
  harness?: string // 'claude' or 'agy'; the page shows claude's 5h and 7d, then each agy account (D-523)
  account?: string // 'default' for claude; the model group slug for agy
  window: string
  used_pct: number
  resets_at?: string
  measured_at?: string
  status?: string
  stale?: boolean
  overage_status?: string
  overage_reason?: string
  using_overage?: boolean
  source?: string // window or session that sent the reading (D-527)
  reset?: boolean // resets_at has passed and no newer reading came (D-527)
}

export interface QuotaStatus {
  pause_pct: number
  windows: QuotaWindow[]
}

export interface ResLine {
  resource: string
  remaining: number
  limit: number
  resets_at?: string
}

export interface TokenUsage {
  today_tokens: number
  today_runs: number
  top?: { req_id: string; title?: string; tokens: number; runs: number }[]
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

// CheckResult is one keeper health check: pass or fail, with the HTTP code or
// the error text when the check had one (a docker poll has no code).
export interface CheckResult {
  at: string
  ok: boolean
  code?: number
  err?: string
}

export interface ServicesHistoryData {
  window_days?: number
  services?: { name: string; episodes: Episode[]; checks?: CheckResult[] }[]
}
