import { atMs, type Tone } from '@/lib/overview'
import { duration } from '@/lib/pipeline'
import type { StatusData } from '@/lib/types'
import { QUOTA_PAUSE_PCT, quota5h } from '@/lib/usage'
import { cn } from '@/lib/utils'

const BAR: Record<Tone, string> = {
  ok: 'bg-ok-dot',
  warn: 'bg-warn-dot',
  fail: 'bg-fail-dot',
  run: 'bg-run-dot',
  wait: 'bg-wait-dot',
  mute: 'bg-line',
}

// quotaNote is the line under the meter: the pause rule and the time to reset,
// or the fact that dispatch is paused already.
export function quotaNote(usedPct: number, resetsAt: string | undefined, now: number): string {
  const reset = atMs(resetsAt)
  const left = reset > now ? ` · ${duration(reset - now)}后重置` : ''
  return usedPct >= QUOTA_PAUSE_PCT ? `已达暂停线，暂停派发${left}` : `达到 ${QUOTA_PAUSE_PCT}% 将暂停派发${left}`
}

// QuotaMeter is the 5-hour model window: the percent, the bar with a tick at the
// pause threshold, and the pause/reset note. It draws "暂无额度读数" with no reading.
export function QuotaMeter({ d, now, aside, label = '5 小时额度' }: { d: StatusData | null; now: number; aside?: boolean; label?: string }) {
  const q = quota5h(d)
  if (!q) return <p className="text-[13px] text-ink-3">暂无额度读数</p>
  const paused = atMs(d?.quota_pause_until) > now
  const tone: Tone = paused || q.usedPct >= QUOTA_PAUSE_PCT ? 'fail' : q.usedPct >= 75 ? 'warn' : 'ok'
  return (
    <div>
      <div className="flex items-baseline gap-2">
        <b className="num text-2xl font-[650] leading-none">{q.usedPct}%</b>
        {aside ? <span className="num ml-auto text-xs text-ink-3">{`${q.used} / ${q.limit}`}</span> : null}
      </div>
      <div role="progressbar" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={q.usedPct} className="relative mt-2 h-2 overflow-hidden rounded-full bg-surface-2">
        <div className={cn('h-full rounded-full', BAR[tone])} style={{ width: `${q.usedPct}%` }} />
        <u data-threshold={QUOTA_PAUSE_PCT} aria-hidden className="absolute inset-y-0 w-0.5 bg-ink-3 no-underline" style={{ left: `${QUOTA_PAUSE_PCT}%` }} />
      </div>
      <p className={cn('mt-2 text-xs text-ink-3', tone === 'fail' && 'font-[600] text-fail')}>{quotaNote(q.usedPct, q.resetsAt, now)}</p>
      {paused ? (
        <p className="mt-1 text-xs font-[600] text-fail">
          额度用完，暂停派发，预计 {duration(atMs(d?.quota_pause_until) - now)}
          后恢复
        </p>
      ) : null}
    </div>
  )
}
