import type { Tone } from './overview'

// Wire types of GET /api/v1/tools/versions (foremand /v1/tools/versions,
// internal/api/server.ToolVersions, D-560). Display only: the page never writes.
export interface ToolLock {
  tool: string
  locked?: string
  locked_at?: string
  available?: string
  available_since?: string
}

export interface ToolCell {
  tool: string
  state: string
  declared?: string
  detail?: string
}

export interface ToolProject {
  project: string
  head?: string
  fetched_at?: string
  stale_note?: string
  error?: string
  cells: ToolCell[]
}

export interface ToolVersionsData {
  source: string
  checked_at?: string // last complete upstream version check (D-572)
  tools: ToolLock[]
  projects: ToolProject[]
  warnings?: string[]
}

// CELL maps the daemon's state words to the owner's text. A state this page does
// not know is shown as it came, never as 一致.
const CELL: Record<string, { text: string; tone: Tone }> = {
  same: { text: '一致', tone: 'ok' },
  differs: { text: '偏离', tone: 'fail' },
  undeclared: { text: '未声明', tone: 'mute' },
  unreadable: { text: '读不到', tone: 'wait' },
  unlocked: { text: '未锁定', tone: 'mute' },
}

export function cellLabel(state: string): { text: string; tone: Tone } {
  return CELL[state] ?? { text: state || '?', tone: 'mute' }
}

// day is the UTC date of an RFC 3339 time, as the daemon wrote it.
export function day(at: string | undefined): string {
  return at ? at.slice(0, 10) : ''
}

// minute is the UTC "date time" of an RFC 3339 time; 从未 when there is none.
export function minute(at: string | undefined): string {
  return at ? at.slice(0, 16).replace('T', ' ') : '从未'
}

// cellFor is a project's cell of one tool; a missing cell is unreadable, so a
// short answer is never read as 一致 or 未声明.
export function cellFor(p: ToolProject, tool: string): ToolCell {
  return p.cells.find((c) => c.tool === tool) ?? { tool, state: 'unreadable', detail: '没有返回这一项' }
}
