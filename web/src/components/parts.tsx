import type { ReactNode } from 'react'
import type { Tone } from '@/lib/overview'
import { cn } from '@/lib/utils'

export const DOT_BG: Record<Tone, string> = {
  ok: 'bg-ok-dot',
  warn: 'bg-warn-dot',
  fail: 'bg-fail-dot',
  run: 'bg-run-dot',
  wait: 'bg-wait-dot',
  mute: 'bg-mute-dot',
}

export const TONE_TEXT: Record<Tone, string> = { ok: 'text-ok', warn: 'text-warn', fail: 'text-fail', run: 'text-run', wait: 'text-wait', mute: 'text-mute' }
export const TONE_TINT: Record<Tone, string> = { ok: 'bg-ok-bg', warn: 'bg-warn-bg', fail: 'bg-fail-bg', run: 'bg-run-bg', wait: 'bg-wait-bg', mute: 'bg-mute-bg' }

// Dot is the 9px status dot; it only repeats what the text beside it says.
export function Dot({ tone, className }: { tone: Tone; className?: string }) {
  return <span aria-hidden className={cn('inline-block size-[9px] shrink-0 rounded-full', DOT_BG[tone], tone === 'run' && 'pulse', className)} />
}

// Chip is a small bordered label (PR number, CI state).
export function Chip({ children, tone, className }: { children: ReactNode; tone?: Tone; className?: string }) {
  return (
    <span className={cn('inline-flex h-5 min-w-5 items-center justify-center gap-1 rounded-[5px] border border-line bg-surface-2 px-1.5 text-[11px] font-[650] whitespace-nowrap text-ink-2', tone && TONE_TEXT[tone], className)}>
      {children}
    </span>
  )
}

// Sec is a page section: a named region with the 13px header row.
export function Sec({ name, aside, children, className }: { name: string; aside?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <section aria-label={name} className={cn('mt-[18px]', className)}>
      <div className="mb-2 flex min-h-5 items-center justify-between gap-2">
        <h2 className="text-[13px] font-[650] text-ink-2">{name}</h2>
        {aside ? <div className="text-xs text-ink-3">{aside}</div> : null}
      </div>
      {children}
    </section>
  )
}

export function Panel({ children, className }: { children: ReactNode; className?: string }) {
  return <div className={cn('rounded-xl border border-line bg-surface', className)}>{children}</div>
}

// Empty is the dashed "nothing here" box.
export function Empty({ children, role }: { children: ReactNode; role?: 'alert' }) {
  return (
    <div role={role} className={cn('rounded-xl border border-dashed border-line-2 px-4 py-6 text-center text-[13px] text-ink-3', role === 'alert' && 'border-fail-dot bg-fail-bg text-fail')}>
      {children}
    </div>
  )
}

// PageHead is the h1 with its muted subtitle and an optional action.
export function PageHead({ title, sub, action }: { title: string; sub?: ReactNode; action?: ReactNode }) {
  return (
    <div className="flex items-end justify-between gap-3">
      <div className="min-w-0">
        <h1>{title}</h1>
        {sub ? <div className="mt-0.5 text-[12.5px] text-ink-3">{sub}</div> : null}
      </div>
      {action}
    </div>
  )
}

// Pill is a filter toggle (pressed = brand fill); count is part of the name.
export function Pill({ pressed, onClick, children }: { pressed: boolean; onClick: () => void; children: ReactNode }) {
  return (
    <button
      type="button"
      aria-pressed={pressed}
      onClick={onClick}
      className={cn(
        'inline-flex h-[34px] shrink-0 items-center gap-1.5 rounded-full border px-3.5 text-[13px] font-[550] whitespace-nowrap',
        pressed ? 'border-brand bg-brand text-on-brand' : 'border-line-2 bg-surface text-ink-2 hover:bg-surface-2',
      )}
    >
      {children}
    </button>
  )
}

// Pip is the nav count bubble: fail-coloured, or wait-coloured for asks. In
// the tab bar it sits on the icon's corner instead of the row end.
export function Pip({ n, wait, bar }: { n: number; wait?: boolean; bar?: boolean }) {
  if (n <= 0) return null
  return (
    <span
      className={cn(
        'inline-flex h-[18px] min-w-[18px] items-center justify-center rounded-full px-1 text-[11.5px] font-bold text-white num',
        wait ? 'bg-(--pip-wait)' : 'bg-(--pip-fail)',
        bar ? 'absolute left-1/2 top-1.5 ml-1.5 h-4 min-w-4 text-[10.5px]' : 'ml-auto',
      )}
    >
      {n}
    </span>
  )
}
