import { RefreshCw } from 'lucide-react'
import type { ReactNode } from 'react'
import { Link } from 'react-router'
import { Banner } from '@/components/Banner'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { useApi } from '@/lib/data'
import { ago, countServices, failures, groupByStage, openAsks, reqLabel, reqTone, serviceState, type ServiceState, type Tone } from '@/lib/overview'
import { liveReqIds } from '@/lib/pipeline'
import type { Req, Service, StatusData, Wait } from '@/lib/types'

const SERVICE_BADGE: Record<ServiceState, { tone: Tone; text: string }> = {
  ok: { tone: 'ok', text: '正常' },
  problem: { tone: 'fail', text: '异常' },
  unknown: { tone: 'mute', text: '未知' },
}

const TONE_BORDER: Record<Tone, string> = {
  ok: 'border-l-ok-dot',
  warn: 'border-l-warn-dot',
  fail: 'border-l-fail-dot',
  run: 'border-l-run-dot',
  wait: 'border-l-wait-dot',
  mute: 'border-l-mute-dot',
}

function Section({ name, aside, children }: { name: string; aside?: ReactNode; children: ReactNode }) {
  return (
    <Card>
      <section aria-label={name}>
        <CardHeader>
          <CardTitle>{name}</CardTitle>
          {aside}
        </CardHeader>
        <CardContent>{children}</CardContent>
      </section>
    </Card>
  )
}

function NoData({ children }: { children: ReactNode }) {
  return <p className="py-2 text-sm text-ink-3">{children}</p>
}

function ServiceRow({ s }: { s: Service }) {
  const st = SERVICE_BADGE[serviceState(s)]
  return (
    <li className="flex flex-wrap items-center gap-2 border-t border-line py-2 first:border-t-0">
      <Link to="/services" className="font-mono text-sm font-medium hover:underline">
        {s.name}
      </Link>
      <Badge variant={st.tone}>{st.text}</Badge>
      {s.unavailable ? <Badge variant="fail">不可用：{s.unavailable.reason}</Badge> : null}
      {(s.problems ?? []).map((p) => (
        <span key={p.key} className="basis-full text-xs text-fail">
          {p.key}: {p.detail}
        </span>
      ))}
    </li>
  )
}

function Services() {
  const { services } = useApi()
  const list = services.env?.data?.services
  const c = countServices(list ?? [])
  return (
    <Section name="服务" aside={list ? <span className="text-xs text-ink-3">{`${c.ok} 正常 · ${c.problem} 异常 · ${c.unknown} 未知`}</span> : undefined}>
      {!list ? (
        <NoData>无数据（{services.failure ?? '服务快照不可用'}）</NoData>
      ) : list.length === 0 ? (
        <NoData>没有登记的服务。</NoData>
      ) : (
        <ul>
          {list.map((s) => (
            <ServiceRow key={s.name} s={s} />
          ))}
        </ul>
      )}
    </Section>
  )
}

function ReqRow({ r, asks }: { r: Req; asks: Wait[] }) {
  const tone = reqTone(r, asks)
  const detail = [r.reason, r.note].filter(Boolean).join(' · ')
  return (
    <li data-tone={tone} className={`flex flex-wrap items-center gap-x-2 gap-y-1 border-l-4 py-2 pl-3 ${TONE_BORDER[tone]}`}>
      <span className="font-mono text-sm font-medium">{r.id}</span>
      <span className="min-w-0 flex-1 truncate text-sm">{r.title}</span>
      <Badge variant={tone}>{reqLabel(r)}</Badge>
      {detail ? <span className="basis-full text-xs text-ink-2">{detail}</span> : null}
    </li>
  )
}

function Requirements({ data }: { data: StatusData | null }) {
  const reqs = data?.requirements
  const asks = data ? openAsks(data) : []
  return (
    <Section name="需求">
      {!reqs ? (
        <NoData>无数据（foremand 不可达，需求状态未知）</NoData>
      ) : reqs.length === 0 ? (
        <NoData>当前没有进行中的需求。</NoData>
      ) : (
        <div className="flex flex-col gap-3">
          {groupByStage(reqs).map((g) => (
            <section key={g.stage} aria-label={`阶段 ${g.stage}`}>
              <h3 className="mb-1 text-xs font-semibold uppercase tracking-wide text-ink-3">
                {g.stage} · {g.reqs.length}
              </h3>
              <ul>
                {g.reqs.map((r) => (
                  <ReqRow key={r.id} r={r} asks={asks} />
                ))}
              </ul>
            </section>
          ))}
        </div>
      )}
    </Section>
  )
}

function Asks({ data }: { data: StatusData | null }) {
  const asks = data ? openAsks(data) : null
  return (
    <Section name="待你处理">
      {!asks ? (
        <NoData>无数据</NoData>
      ) : asks.length === 0 ? (
        <NoData>没有待处理的提问。</NoData>
      ) : (
        <ul>
          {asks.map((a) => (
            <li key={`${a.req_id}-${a.ref}`} className="flex flex-wrap items-center gap-2 border-l-4 border-l-wait-dot py-2 pl-3">
              <span className="font-mono text-sm font-medium">{a.req_id}</span>
              <Badge variant="wait">{a.kind === 'ask' ? '提问' : a.ref}</Badge>
              <span className="min-w-0 flex-1 text-sm">{a.title || a.text}</span>
            </li>
          ))}
        </ul>
      )}
    </Section>
  )
}

function Failures({ data, services, now }: { data: StatusData | null; services: Service[] | null; now: number }) {
  const list = failures(data, services ? { services } : null)
  return (
    <Section name="近期失败">
      {!data && !services ? (
        <NoData>无数据</NoData>
      ) : list.length === 0 ? (
        <NoData>{data ? '没有近期失败。' : '没有已知的部署失败（需求数据不可用）。'}</NoData>
      ) : (
        <ul>
          {list.map((f) => {
            const when = ago(f.at, now)
            return (
            <li key={f.key} className="border-l-4 border-l-fail-dot py-2 pl-3 text-sm">
              <span className="font-mono font-medium">{f.source}</span> <span className="text-ink-2">{f.detail}</span>
              {when && <span className="ml-2 text-xs text-ink-3">{when}</span>}
            </li>
            )
          })}
        </ul>
      )}
    </Section>
  )
}

function Stat({ label, value, tone }: { label: string; value: string; tone?: Tone }) {
  return (
    <Card>
      <CardContent className="py-3">
        <div className="text-xs text-ink-3">{label}</div>
        <div className={`text-2xl font-semibold tabular-nums ${tone === 'fail' ? 'text-fail' : tone === 'wait' ? 'text-wait' : ''}`}>{value}</div>
      </CardContent>
    </Card>
  )
}

export function Overview() {
  const { status, services, loaded, loading, fetchedAt, refresh } = useApi()
  const data = status.env?.data ?? null
  // The blueprint flow has no steps rows, so a requirement runs when a live
  // session works on it (D-497).
  const live = liveReqIds(data)
  const running = data?.requirements ? data.requirements.filter((r) => live.has(r.id)).length : null
  const asks = data ? openAsks(data).length : null
  const bad = data || services.env?.data ? failures(data, services.env?.data ?? null).length : null
  const stamp = status.env?.generated_at ?? services.env?.generated_at
  const show = (n: number | null) => (n === null ? '—' : String(n))
  return (
    <div className="mx-auto flex max-w-5xl flex-col gap-4">
      <div className="flex items-end justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">概览</h1>
          <p className="text-xs text-ink-3">{loaded ? (stamp ? `更新于 ${new Date(stamp).toLocaleTimeString('zh-CN', { hour12: false })}` : '无更新时间') : '加载中…'}</p>
        </div>
        <Button onClick={refresh} disabled={loading} aria-label="刷新">
          <RefreshCw className={`size-4 ${loading ? 'animate-spin' : ''}`} />
          刷新
        </Button>
      </div>
      <Banner />
      <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
        <Stat label="运行中" value={show(running)} />
        <Stat label="待你处理" value={show(asks)} tone={asks ? 'wait' : undefined} />
        <Stat label="近期失败" value={show(bad)} tone={bad ? 'fail' : undefined} />
        <Stat label="今日花费" value={data?.cost ? `$${data.cost.today_usd.toFixed(2)}` : '—'} />
      </div>
      <div className="grid gap-4 md:grid-cols-2">
        <div className="flex flex-col gap-4">
          <Asks data={data} />
          <Services />
        </div>
        <div className="flex flex-col gap-4">
          <Failures data={data} services={services.env?.data?.services ?? null} now={fetchedAt} />
        </div>
      </div>
      <Requirements data={data} />
    </div>
  )
}
