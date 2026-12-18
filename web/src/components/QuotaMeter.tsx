import { atMs, type Tone } from '@/lib/overview'
import { duration } from '@/lib/pipeline'
import type { QuotaWindow, StatusData } from '@/lib/types'
import { WINDOWS } from '@/lib/usage'
import { cn } from '@/lib/utils'

const BAR: Record<Tone, string> = {
  ok: 'bg-ok-dot',
  warn: 'bg-warn-dot',
  fail: 'bg-fail-dot',
  run: 'bg-run-dot',
  wait: 'bg-wait-dot',
  mute: 'bg-line',
}

// quotaNote is the line under a window's bar: how old a stale reading is, or
// the pause rule and the time to reset.
export function quotaNote(w: QuotaWindow, pausePct: number, now: number): string {
  const reset = atMs(w.resets_at)
  if (w.stale) {
    const taken = atMs(w.measured_at)
    const age = taken > 0 && now > taken ? `取自 ${duration(now - taken)}前` : '取得时间未知'
    return `读数已过期，${age}${reset > 0 && reset <= now ? ' · 窗口已重置' : ''}`
  }
  const left = reset > now ? ` · ${duration(reset - now)}后重置` : ''
  return w.used_pct >= pausePct ? `已达暂停线，暂停派发${left}` : `达到 ${pausePct}% 将暂停派发${left}`
}

function Window({ label, w, pausePct, now }: { label: string; w: QuotaWindow | undefined; pausePct: number; now: number }) {
  if (!w) {
    return (
      <div>
        <span className="text-xs text-ink-3">{label}</span>
        <p className="text-[13px] text-ink-3">暂无读数</p>
      </div>
    )
  }
  const pct = Math.min(100, Math.max(0, Math.round(w.used_pct)))
  const tone: Tone = w.stale ? 'mute' : pct >= pausePct ? 'fail' : pct >= pausePct - 15 ? 'warn' : 'ok'
  return (
    <div className={cn(w.stale && 'opacity-70')}>
      <div className="flex items-baseline gap-2">
        <span className="text-xs text-ink-3">{label}</span>
        <b className="num ml-auto text-2xl font-[650] leading-none">{pct}%</b>
      </div>
      <div role="progressbar" aria-label={`${label}额度`} aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct} className="relative mt-2 h-2 overflow-hidden rounded-full bg-surface-2">
        <div className={cn('h-full rounded-full', BAR[tone])} style={{ width: `${pct}%` }} />
        <u data-threshold={pausePct} aria-hidden className="absolute inset-y-0 w-0.5 bg-ink-3 no-underline" style={{ left: `${pausePct}%` }} />
      </div>
      <p className={cn('mt-2 text-xs text-ink-3', tone === 'fail' && 'font-[600] text-fail', w.stale && 'font-[600] text-warn')}>{quotaNote(w, pausePct, now)}</p>
      {w.using_overage ? <p className="mt-1 text-xs text-ink-3">正在使用额外用量</p> : null}
    </div>
  )
}

// QuotaMeter shows both Claude Code windows (5 hours, 7 days): the percent, a
// bar with a tick at the pause line the daemon sends, and the reset or stale
// note. A window with no reading says so; with none at all it says none was taken.
export function QuotaMeter({ d, now }: { d: StatusData | null; now: number }) {
  const q = d?.resources?.quota ?? null
  const paused = atMs(d?.quota_pause_until) > now
  const byKey = new Map((q?.windows ?? []).filter((w) => !w.harness || w.harness === 'claude').map((w) => [w.window, w]))
  return (
    <div className="flex flex-col gap-4">
      {!q || byKey.size === 0 ? (
        <div>
          <p className="text-[13px] text-ink-3">暂无读数</p>
          <p className="mt-1 text-xs text-ink-3">尚未取得过读数</p>
        </div>
      ) : null}
      {!q || byKey.size === 0 ? null : WINDOWS.map((k) => <Window key={k.key} label={k.label} w={byKey.get(k.key)} pausePct={q.pause_pct} now={now} />)}
      {paused ? (
        <p className="text-xs font-[600] text-fail">
          额度用完，暂停派发，预计 {duration(atMs(d?.quota_pause_until) - now)}
          后恢复
        </p>
      ) : null}
    </div>
  )
}
