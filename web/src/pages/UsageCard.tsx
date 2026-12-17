import { Link } from 'react-router'
import { Empty, Panel, Sec } from '@/components/parts'
import { atMs, type Tone } from '@/lib/overview'
import { duration } from '@/lib/pipeline'
import type { StatusData } from '@/lib/types'
import { fmtTokens, hasUsage, quota5h } from '@/lib/usage'
import { cn } from '@/lib/utils'

const BAR: Record<Tone, string> = { ok: 'bg-ok-dot', warn: 'bg-warn-dot', fail: 'bg-fail-dot', run: 'bg-run-dot', wait: 'bg-wait-dot', mute: 'bg-line' }

function Quota({ d, now }: { d: StatusData; now: number }) {
  const q = quota5h(d)
  const pauseAt = atMs(d.quota_pause_until)
  const paused = pauseAt > now
  if (!q) return <p className="text-[13px] text-ink-3">暂无额度读数</p>
  const tone: Tone = paused || q.usedPct >= 90 ? 'fail' : q.usedPct >= 75 ? 'warn' : 'ok'
  const reset = atMs(q.resetsAt)
  return (
    <div>
      <div className="flex items-baseline gap-2">
        <b className="num text-2xl font-[650] leading-none">{q.usedPct}%</b>
        <span className="text-[13px] text-ink-2">5 小时额度已用</span>
        {reset > now ? <span className="ml-auto text-xs text-ink-3">{duration(reset - now)}后重置</span> : null}
      </div>
      <div role="progressbar" aria-label="5 小时额度" aria-valuemin={0} aria-valuemax={100} aria-valuenow={q.usedPct} className="mt-2 h-1.5 overflow-hidden rounded-full bg-surface-2">
        <div className={cn('h-full rounded-full', BAR[tone])} style={{ width: `${q.usedPct}%` }} />
      </div>
      {paused ? <p className="mt-2 text-[13px] font-[600] text-fail-text">额度用完，暂停派发，预计 {duration(pauseAt - now)}后恢复</p> : null}
    </div>
  )
}

// UsageCard is the overview's quota and token card (D-504). It reads only what
// foremand's status already carries; without that it is not drawn at all.
export function UsageCard({ data, now }: { data: StatusData | null; now: number }) {
  if (!data || !hasUsage(data)) return null
  const t = data.tokens
  const top = t?.top ?? []
  return (
    <Sec name="用量" aside={t ? `今日 ${t.today_runs} 次运行` : undefined}>
      <Panel className="p-3.5">
        <Quota d={data} now={now} />
        {t ? (
          <div className="mt-3 border-t border-line pt-3">
            <p className="text-[13px] text-ink-2">
              今日 <b className="num font-[650] text-ink">{fmtTokens(t.today_tokens)}</b> tokens
            </p>
            {top.length ? (
              <ul className="mt-1.5">
                {top.map((r) => (
                  <li key={r.req_id}>
                    <Link to={`/pipeline/${encodeURIComponent(r.req_id)}`} className="flex min-h-9 items-center gap-2 rounded-lg px-1.5 text-[13px] hover:bg-surface-2">
                      <span className="mono shrink-0">{r.req_id}</span>
                      <span className="min-w-0 flex-1 truncate text-ink-3">{r.title}</span>
                      <span className="num shrink-0 text-ink-2">{fmtTokens(r.tokens)}</span>
                    </Link>
                  </li>
                ))}
              </ul>
            ) : (
              <Empty>今天还没有 token 记录</Empty>
            )}
          </div>
        ) : null}
      </Panel>
    </Sec>
  )
}
