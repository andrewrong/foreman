import { Link, useParams } from 'react-router'
import { cn } from '@/lib/utils'
import { AskActions, ReqActions } from '@/components/Ops'
import { Badge } from '@/components/ui/badge'
import { useApi, useEnvelope } from '@/lib/data'
import { ago, atMs } from '@/lib/overview'
import { duration, factsOf, finishedText, pipeStatus, problemText, STATUS_VIEW } from '@/lib/pipeline'
import type { RequirementData, RunRow } from '@/lib/types'
import { Chain, NoData, PRLink, Section, TONE_BORDER, anchor, useTarget } from './pipelineParts'

function runTone(r: RunRow) {
  if (r.status === 'running' || r.status === 'pending') return 'run' as const
  return !r.outcome || r.outcome === 'ok' ? ('ok' as const) : ('fail' as const)
}

function RunItem({ r, now }: { r: RunRow; now: number }) {
  const tone = runTone(r)
  const start = atMs(r.started_at)
  const end = atMs(r.ended_at)
  const took = start && end ? duration(end - start) : start ? `已运行 ${duration(now - start)}` : ''
  return (
    <li className={`flex flex-wrap items-center gap-x-2 gap-y-1 border-l-4 py-2 pl-3 ${TONE_BORDER[tone]}`}>
      <span className="font-mono text-xs">{r.id}</span>
      <Badge>{r.role}</Badge>
      <Badge variant={tone}>{r.outcome || r.status}</Badge>
      {took ? <span className="text-xs text-ink-2">{took}</span> : null}
      {start ? <span className="text-xs text-ink-3">{ago(r.started_at, now)}</span> : null}
      {r.note ? <span className="basis-full whitespace-pre-wrap break-words text-xs text-ink-2">{r.note}</span> : null}
    </li>
  )
}

export function Requirement() {
  const { id = '' } = useParams()
  const { setEl, on } = useTarget('status')
  const { status, fetchedAt } = useApi()
  const { env, failure, loaded } = useEnvelope<RequirementData>(`/api/v1/requirement?id=${encodeURIComponent(id)}`)
  const d = env?.data
  const back = (
    <Link to="/pipeline" className="text-xs text-ink-3 underline">
      返回流水线
    </Link>
  )
  if (!loaded) return <NoData>加载中…</NoData>
  if (!d) {
    return (
      <div className="mx-auto flex max-w-5xl flex-col gap-2">
        {back}
        <h1 className="text-xl font-semibold tracking-tight">{id}</h1>
        <NoData>无数据（{failure ?? env?.error ?? '没有这个需求或 foremand 不可达'}）</NoData>
      </div>
    )
  }
  const r = d.req
  const f = factsOf(status.env?.data)
  const live = pipeStatus(r, f)
  const finished = ['done', 'dropped', 'rejected'].includes(r.phase ?? '')
  const view = finished ? finishedText(r) : STATUS_VIEW[live]
  const problem = problemText(r, f)
  const runs = d.runs ?? []
  const asks = d.asks ?? []
  const waitOf = (ref: string) => (status.env?.data?.waiting ?? []).find((w) => w.kind === 'ask' && w.ref === ref)
  const handedOff = r.phase === 'handed_off'
  const cancellable = !finished && (handedOff || (r.hold ?? 'none') !== 'none')
  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-4">
      {back}
      <section aria-label="状态" ref={setEl} {...anchor('status', on)} className={cn('flex flex-col gap-1', on && 'rounded-xl ring-2 ring-wait-dot')}>
        <h1 className="text-xl font-semibold tracking-tight">
          <span className="font-mono">{r.id}</span> {r.title}
        </h1>
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant={view.tone}>{view.text}</Badge>
          {r.phase ? <span className="text-xs text-ink-3">{r.phase}</span> : null}
          <PRLink r={r} />
          {r.dropped_reason ? <span className="text-xs text-ink-2">原因：{r.dropped_reason}</span> : null}
        </div>
        <Chain r={r} detail />
        {problem && !finished ? <p className="text-sm text-ink-2">{problem}</p> : null}
        {handedOff || cancellable ? <ReqActions id={r.id} resume={handedOff} cancel={cancellable} /> : null}
      </section>
      <Section name="运行" id="runs">
        {runs.length === 0 ? (
          <NoData>还没有运行记录。</NoData>
        ) : (
          <ol aria-label="运行时间线">
            {runs.map((x) => (
              <RunItem key={x.id} r={x} now={fetchedAt} />
            ))}
          </ol>
        )}
      </Section>
      <Section name="提问" id="asks">
        {asks.length === 0 ? (
          <NoData>没有提问。</NoData>
        ) : (
          <ul>
            {asks.map((a) => (
              <li key={a.id} className="flex flex-wrap items-center gap-x-2 gap-y-1 border-t border-line py-2 first:border-t-0">
                <span className="font-mono text-xs">{a.id}</span>
                <Badge variant={a.status === 'open' ? 'wait' : 'mute'}>{a.status}</Badge>
                <span className="basis-full text-sm">{a.what}</span>
                {a.answer ? <span className="basis-full text-xs text-ink-2">回答：{a.answer}</span> : null}
                {a.status === 'open' && waitOf(a.id) ? (
                  <div className="basis-full">
                    <AskActions ask={waitOf(a.id)!} />
                  </div>
                ) : null}
              </li>
            ))}
          </ul>
        )}
      </Section>
    </div>
  )
}
