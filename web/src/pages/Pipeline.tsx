import { useState } from 'react'
import { Link } from 'react-router'
import { Empty, PageHead, Panel, Sec } from '@/components/parts'
import { Button } from '@/components/ui/button'
import { useApi, useEnvelope } from '@/lib/data'
import { ago } from '@/lib/overview'
import { elapsedText, factsOf, finishedText, groupByProject, pipeStatus, problemAt, problemText, STATUS_VIEW, type Facts } from '@/lib/pipeline'
import { prIndex, type PrIndex } from '@/lib/prs'
import type { RecentData, Req, StatusData } from '@/lib/types'
import { Card, PrChips, Stepper } from './pipelineCards'
import { Chain } from './pipelineParts'

const RECENT_ROWS = 5

function Asks({ f, reqs }: { f: Facts; reqs: Req[] }) {
  if (f.asks.length === 0) return null
  return (
    <Sec name="等你回答" aside={`${f.asks.length} 个`} className="mt-5">
      <ul className="flex flex-col gap-2">
        {f.asks.map((a) => {
          const r = reqs.find((x) => x.id === a.req_id)
          return (
            <li key={`${a.req_id}-${a.ref}`} className="rounded-xl border border-wait-dot bg-wait-bg p-3">
              <Link to={`/pipeline/${encodeURIComponent(a.req_id ?? '')}`} className="mono text-xs font-[600] hover:underline">
                {a.req_id}
              </Link>
              <p className="mt-1 text-[13.5px] font-[550]">{a.title || a.text || a.ref}</p>
              {r?.title ? <p className="mt-0.5 line-clamp-1 text-xs text-ink-2">{r.title}</p> : null}
            </li>
          )
        })}
      </ul>
    </Sec>
  )
}

function Active({ data, now, idx }: { data: StatusData; now: number; idx: PrIndex | null }) {
  const reqs = data.requirements ?? []
  const f = factsOf(data)
  return (
    <>
      <Asks f={f} reqs={reqs} />
      <Sec name="进行中" aside={`${reqs.length} 个`}>
        {reqs.length === 0 ? (
          <Empty>当前没有进行中的需求</Empty>
        ) : (
          <div className="flex flex-col gap-4">
            {groupByProject(reqs).map((g) => (
              <section key={g.project} aria-label={`项目 ${g.project}`}>
                <h3 className="mb-1.5 text-xs font-[650] text-ink-3">项目 {g.project}</h3>
                <ul className="grid gap-2 min-[880px]:grid-cols-2">
                  {g.reqs.map((r) => {
                    const st = pipeStatus(r, f)
                    const view = STATUS_VIEW[st]
                    const problem = problemText(r, f)
                    const at = ago(problemAt(r), now)
                    return (
                      <Card key={r.id} r={r} tone={view.tone} status={view.text} kind={st} extra={elapsedText(r, data, now)}>
                        <PrChips r={r} idx={idx} />
                        <div className="basis-full">
                          <Stepper r={r} />
                        </div>
                        {problem ? <p className="basis-full text-xs text-ink-2">{problem}{at ? ` · ${at}` : ''}</p> : null}
                      </Card>
                    )
                  })}
                </ul>
              </section>
            ))}
          </div>
        )}
      </Sec>
    </>
  )
}

function Recent({ idx }: { idx: PrIndex | null }) {
  const { env, loaded } = useEnvelope<RecentData>('/api/v1/requirements/recent')
  const [all, setAll] = useState(false)
  const list = env?.data?.requirements
  const rows = list ? (all ? list : list.slice(0, RECENT_ROWS)) : []
  return (
    <Sec name="最近结束" aside={list ? `${list.length} 个` : undefined}>
      {!loaded ? (
        <p className="text-ink-3">加载中…</p>
      ) : !list ? (
        <Empty>最近结束的需求暂时读不到</Empty>
      ) : list.length === 0 ? (
        <Empty>最近没有结束的需求</Empty>
      ) : (
        <>
          <Panel>
            <ul>
              {rows.map((r) => {
                const v = finishedText(r)
                return (
                  <li key={r.id} className="flex flex-wrap items-center gap-x-2.5 gap-y-1 border-t border-line px-3.5 py-2.5 first:border-t-0">
                    <Link to={`/pipeline/${encodeURIComponent(r.id)}`} className="mono text-[12.5px] font-[600] hover:underline">
                      {r.id}
                    </Link>
                    <span className="min-w-0 flex-1 truncate text-[13px]">{r.title}</span>
                    <span className="text-xs text-ink-3">{v.text}</span>
                    {r.dropped_reason ? <span className="text-xs text-ink-2">原因：{r.dropped_reason}</span> : null}
                    <PrChips r={r} idx={idx} />
                    <div className="basis-full">
                      <Chain r={r} />
                    </div>
                  </li>
                )
              })}
            </ul>
          </Panel>
          {list.length > RECENT_ROWS ? (
            <Button className="mt-2" aria-expanded={all} onClick={() => setAll(!all)}>
              {all ? '收起' : `展开全部 ${list.length} 个`}
            </Button>
          ) : null}
        </>
      )}
    </Sec>
  )
}

export function Pipeline() {
  const { status, prs, fetchedAt, loaded } = useApi()
  const data = status.env?.data ?? null
  const idx = prs.env?.data ? prIndex(prs.env.data) : null
  return (
    <div>
      <PageHead title="流水线" />
      {!loaded ? (
        <p className="mt-4 text-ink-3">加载中…</p>
      ) : !data?.requirements ? (
        <div className="mt-4">
          <Empty role="alert">需求状态暂时读不到（foremand 不可达），当前进度未知。</Empty>
        </div>
      ) : (
        <Active data={data} now={fetchedAt} idx={idx} />
      )}
      <Recent idx={idx} />
    </div>
  )
}
