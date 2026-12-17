import { Link } from 'react-router'
import { Badge } from '@/components/ui/badge'
import { useApi } from '@/lib/data'
import { ago } from '@/lib/overview'
import {
  elapsedText,
  factsOf,
  finishedText,
  groupByProject,
  pipeStatus,
  problemAt,
  problemText,
  stageSequence,
  STATUS_VIEW,
  type Facts,
} from '@/lib/pipeline'
import { useEnvelope } from '@/lib/pipelineData'
import type { RecentData, Req, StatusData } from '@/lib/types'
import { NoData, PRLink, Section, TONE_BORDER } from './pipelineParts'

function Stepper({ r }: { r: Req }) {
  return (
    <ol aria-label="阶段" className="flex basis-full flex-wrap gap-1 text-xs">
      {stageSequence(r).map((s) => (
        <li
          key={s.key}
          aria-current={s.current ? 'step' : undefined}
          className={`rounded px-1.5 py-0.5 ${s.current ? 'bg-run-bg font-semibold text-run' : 'bg-mute-bg text-ink-3'}`}
        >
          {s.label}
        </li>
      ))}
    </ol>
  )
}

function ActiveRow({ r, f, data, now }: { r: Req; f: Facts; data: StatusData; now: number }) {
  const st = pipeStatus(r, f)
  const view = STATUS_VIEW[st]
  const problem = problemText(r, f)
  const at = ago(problemAt(r), now)
  const elapsed = elapsedText(r, data, now)
  return (
    <li data-status={st} className={`flex flex-wrap items-center gap-x-2 gap-y-1 border-l-4 py-2 pl-3 ${TONE_BORDER[view.tone]}`}>
      <Link to={`/pipeline/${encodeURIComponent(r.id)}`} className="font-mono text-sm font-medium underline-offset-2 hover:underline">
        {r.id}
      </Link>
      <span className="min-w-0 flex-1 truncate text-sm">{r.title}</span>
      <Badge variant={view.tone}>{view.text}</Badge>
      <Stepper r={r} />
      {elapsed ? <span className="text-xs text-ink-2">{elapsed}</span> : null}
      {problem ? <span className="text-xs text-ink-2">{problem}</span> : null}
      {problem && at ? <span className="text-xs text-ink-3">{at}</span> : null}
      <PRLink r={r} />
    </li>
  )
}

function Active({ data, now }: { data: StatusData | null; now: number }) {
  const reqs = data?.requirements
  if (!reqs) return <Section name="进行中"><NoData>无数据（foremand 不可达，需求状态未知）</NoData></Section>
  if (reqs.length === 0) return <Section name="进行中"><NoData>当前没有进行中的需求。</NoData></Section>
  const f = factsOf(data)
  return (
    <div className="flex flex-col gap-4">
      {groupByProject(reqs).map((g) => (
        <Section key={g.project} name={`项目 ${g.project}`} aside={<span className="text-xs text-ink-3">{g.reqs.length}</span>}>
          <ul>
            {g.reqs.map((r) => (
              <ActiveRow key={r.id} r={r} f={f} data={data} now={now} />
            ))}
          </ul>
        </Section>
      ))}
    </div>
  )
}

function Recent() {
  const { env, failure, loaded } = useEnvelope<RecentData>('/api/v1/requirements/recent')
  const list = env?.data?.requirements
  return (
    <Section name="最近完成">
      {!loaded ? (
        <NoData>加载中…</NoData>
      ) : !list ? (
        <NoData>无数据（{failure ?? 'foremand 不可达'}）</NoData>
      ) : list.length === 0 ? (
        <NoData>最近没有完成的需求。</NoData>
      ) : (
        <ul>
          {list.map((r) => {
            const v = finishedText(r)
            return (
              <li key={r.id} className={`flex flex-wrap items-center gap-x-2 gap-y-1 border-l-4 py-2 pl-3 ${TONE_BORDER[v.tone]}`}>
                <Link to={`/pipeline/${encodeURIComponent(r.id)}`} className="font-mono text-sm font-medium underline-offset-2 hover:underline">
                  {r.id}
                </Link>
                <span className="min-w-0 flex-1 truncate text-sm">{r.title}</span>
                <Badge variant={v.tone}>{v.text}</Badge>
                {r.dropped_reason ? <span className="text-xs text-ink-2">原因：{r.dropped_reason}</span> : null}
                <PRLink r={r} />
              </li>
            )
          })}
        </ul>
      )}
    </Section>
  )
}

export function Pipeline() {
  const { status, fetchedAt, loaded } = useApi()
  const data = status.env?.data ?? null
  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-4">
      <h1 className="text-xl font-semibold tracking-tight">流水线</h1>
      {!loaded ? <NoData>加载中…</NoData> : <Active data={data} now={fetchedAt} />}
      <Recent />
    </div>
  )
}
