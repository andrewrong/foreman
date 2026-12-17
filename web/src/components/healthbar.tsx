import { useState, type PointerEvent } from 'react'
import { DOT_BG } from '@/components/parts'
import type { CheckResult } from '@/lib/types'
import { cn } from '@/lib/utils'

// WIDE segments fit a desktop row; below 880px only the newest NARROW are
// shown (the same breakpoint the services grid uses), so a phone row never
// needs a horizontal scroll.
const WIDE = 90
const NARROW = 36

type Seg = CheckResult | null

// The segment colours reuse the shared status dot tokens: pass, fail, no data.
const SEG_BG = { ok: DOT_BG.ok, fail: DOT_BG.fail, none: DOT_BG.mute }

// lastChecks keeps the newest WIDE checks (oldest first) and pads the left with
// null, so a service with few checks still gets a bar of the same width.
export function lastChecks(checks: CheckResult[]): Seg[] {
  const tail = checks.slice(-WIDE)
  return [...Array<Seg>(WIDE - tail.length).fill(null), ...tail]
}

const stamp = (at: string) => new Date(at).toLocaleString('zh-CN', { hour12: false, month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit' })

export function describeCheck(c: Seg): string {
  if (!c) return '无数据'
  return [stamp(c.at), c.ok ? '通过' : '失败', c.code ? `HTTP ${c.code}` : '', c.err ?? ''].filter(Boolean).join(' · ')
}

// HealthBar is the status-page strip of the last keeper health checks, oldest
// on the left. Hovering or tapping a segment shows its time, result and code.
export function HealthBar({ checks }: { checks: CheckResult[] }) {
  const [sel, setSel] = useState<number | null>(null)
  const segs = lastChecks(checks)
  const fails = checks.slice(-WIDE).filter((c) => !c.ok).length
  const label = checks.length === 0 ? '健康历史：无检测记录' : `健康历史：近 ${Math.min(checks.length, WIDE)} 次检测，失败 ${fails} 次`
  const pick = (e: PointerEvent) => {
    const i = (e.target as HTMLElement).closest<HTMLElement>('[data-i]')?.dataset.i
    setSel(i === undefined ? null : Number(i))
  }
  return (
    <div className="relative">
      <div
        role="img"
        aria-label={label}
        data-healthbar
        className="flex h-[18px] gap-px"
        onPointerOver={pick}
        onClick={(e) => pick(e as unknown as PointerEvent)}
        onPointerLeave={(e) => e.pointerType === 'mouse' && setSel(null)}
      >
        {segs.map((c, i) => (
          <span
            key={i}
            data-i={i}
            data-seg={c ? (c.ok ? 'ok' : 'fail') : 'none'}
            className={cn('min-w-0 flex-1 rounded-[2px]', SEG_BG[c ? (c.ok ? 'ok' : 'fail') : 'none'], !c && 'opacity-45', i < WIDE - NARROW && 'max-[879px]:hidden')}
          />
        ))}
      </div>
      <p role="status" className={cn('absolute right-0 bottom-full z-10 mb-1 max-w-full rounded-md border border-line bg-surface px-2 py-1 text-[11.5px] text-ink-2 shadow-sm', sel === null && 'sr-only')}>
        {sel === null ? '' : describeCheck(segs[sel] ?? null)}
      </p>
    </div>
  )
}
