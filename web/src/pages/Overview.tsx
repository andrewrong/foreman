import { ChevronRight, HardDrive, RefreshCw, TriangleAlert } from 'lucide-react'
import { Link } from 'react-router'
import { Banner } from '@/components/Banner'
import { AuditList } from '@/components/AuditList'
import { SyncLine } from '@/components/SyncLine'
import { AskActions, ReqActions } from '@/components/Ops'
import { Dot, Empty, PageHead, Panel, Sec, TONE_TEXT, TONE_TINT } from '@/components/parts'
import { QuotaMeter } from '@/components/QuotaMeter'
import { Button } from '@/components/ui/button'
import { attention, complete, type AttentionItem } from '@/lib/attention'
import { useApi } from '@/lib/data'
import { feed, pipelineTiles, prCounts } from '@/lib/home'
import { ago, countServices, failures, serviceState, type Tone } from '@/lib/overview'
import { syncFailed } from '@/lib/prs'
import type { Service, StatusData } from '@/lib/types'
import { cn } from '@/lib/utils'
import { UsageCard } from './UsageCard'

function Item({ it }: { it: AttentionItem }) {
  return (
    <li className="border-t border-line first:border-t-0">
      <Link to={it.to} className="flex min-h-14 items-center gap-3 px-3.5 py-3 hover:bg-surface-2">
        <span aria-hidden className={cn('grid size-8 shrink-0 place-items-center rounded-lg', TONE_TINT[it.tone], TONE_TEXT[it.tone])}>
          {it.icon === 'disk' ? <HardDrive data-icon="disk" className="size-4" /> : <TriangleAlert data-icon="alert" className="size-4" />}
        </span>
        <span className="min-w-0 flex-1">
          <span className="block font-[600] leading-[1.35]">
            <span className={cn('mr-2 rounded-md px-1.5 py-0.5 text-xs', TONE_TINT[it.tone], TONE_TEXT[it.tone])}>{it.verb}</span>
            {it.title}
          </span>
          <span className="block truncate text-[12.5px] leading-[1.4] text-ink-3">{it.desc}</span>
        </span>
        <ChevronRight aria-hidden data-icon="chevron" className="size-4 shrink-0 text-ink-3" />
      </Link>
      {it.act ? <div className="px-3.5 pb-3">{it.act.kind === 'ask' ? <AskActions ask={it.act.ask} /> : <ReqActions id={it.act.id} resume={it.act.resume} cancel />}</div> : null}
    </li>
  )
}

function Attention({ items, sure }: { items: AttentionItem[]; sure: boolean }) {
  return (
    <Sec name="需要你处理" aside={items.length ? `${items.length} 项` : undefined}>
      {items.length > 0 ? (
        <Panel>
          <ul>
            {items.map((it) => (
              <Item key={it.key} it={it} />
            ))}
          </ul>
        </Panel>
      ) : sure ? (
        <Panel className="flex items-center gap-2 px-3.5 py-3 text-[13px] text-ink-2">
          <Dot tone="ok" />
          没有需要你处理的事项
        </Panel>
      ) : (
        <Empty>部分数据暂时读不到，无法确认一切正常。</Empty>
      )}
    </Sec>
  )
}

function ServiceDots({ list, failure }: { list: Service[] | undefined; failure: string | null }) {
  const c = countServices(list ?? [])
  const dot: Record<string, Tone> = {
    ok: 'ok',
    problem: 'fail',
    unknown: 'mute',
  }
  const word: Record<string, string> = {
    ok: '正常',
    problem: '异常',
    unknown: '未知',
  }
  return (
    <Sec name="服务" className="flex flex-col" aside={list ? `${c.ok}/${list.length} 正常` : undefined}>
      {!list ? (
        <Empty>无数据{failure ? '，服务快照读取失败' : ''}</Empty>
      ) : list.length === 0 ? (
        <Empty>没有登记的服务</Empty>
      ) : (
        <Panel className="flex-1 p-3.5">
          <ul className="grid grid-cols-2 content-start gap-x-2.5 gap-y-0.5 min-[560px]:grid-cols-3">
            {list.map((s) => (
              <li key={s.name}>
                <Link to={`/services/${encodeURIComponent(s.name)}`} className="flex min-h-[34px] items-center gap-2 rounded-lg px-1.5 text-[13px] hover:bg-surface-2">
                  <Dot tone={dot[serviceState(s)] ?? 'mute'} />
                  <span className="mono truncate">{s.name}</span>
                  <span className="sr-only">{word[serviceState(s)] ?? '未知'}</span>
                </Link>
              </li>
            ))}
          </ul>
        </Panel>
      )}
    </Sec>
  )
}

function QuotaCard({ data, now }: { data: StatusData | null; now: number }) {
  return (
    <Sec name="模型额度" className="flex flex-col" aside="共享 5 小时窗口">
      {!data ? (
        <Empty>无数据，foremand 不可达</Empty>
      ) : (
        <Panel className="flex-1 p-3.5">
          <QuotaMeter d={data} now={now} aside label="5 小时额度" />
        </Panel>
      )}
    </Sec>
  )
}

function Funnel({ data }: { data: StatusData | null }) {
  const reqs = data?.requirements
  const { tiles, inFlight } = pipelineTiles(reqs ?? [])
  return (
    <Sec name="流水线" className="flex flex-col" aside={reqs ? `${inFlight} 个需求进行中` : undefined}>
      {!reqs ? (
        <Empty>无数据，foremand 不可达</Empty>
      ) : (
        <Panel className="flex-1 p-3.5">
          <ul className="grid grid-cols-5 gap-1.5">
            {tiles.map((t) => (
              <li key={t.label} className="rounded-lg bg-surface-2 px-0.5 py-2.5 text-center">
                <b className="num block text-xl font-[650] leading-tight">{t.count ?? '—'}</b>
                <span data-oneline className="block text-[11.5px] whitespace-nowrap text-ink-3 min-[880px]:text-xs">
                  {t.label}
                </span>
              </li>
            ))}
          </ul>
        </Panel>
      )}
    </Sec>
  )
}

const PILL = {
  fail: 'bg-fail-bg text-fail',
  run: 'bg-run-bg text-run',
  ok: 'bg-ok-bg text-ok',
}

function PrSummary() {
  const { prs } = useApi()
  const d = prs.env?.data ?? null
  const c = prCounts(d)
  const bad = syncFailed(d).length
  const pill = (k: keyof typeof PILL, text: string) => <span className={cn('rounded-full px-2.5 py-1 text-xs font-[600]', PILL[k])}>{text}</span>
  return (
    <Sec
      name="项目 PR"
      className="flex flex-col"
      aside={
        d ? (
          `${c.open} 个 open`
        ) : (
          <Link to="/prs" className="underline">
            全部 PR
          </Link>
        )
      }
    >
      {!d ? (
        <Empty>PR 数据暂时读不到</Empty>
      ) : (d.projects ?? []).length === 0 ? (
        <Empty>还没有同步到任何 PR</Empty>
      ) : (
        <Panel className="flex-1 p-3.5">
          <div className="flex flex-wrap items-center gap-2">
            {pill('fail', `CI 失败 ${c.fail}`)}
            {pill('run', `CI 运行中 ${c.run}`)}
            {pill('ok', `CI 通过 ${c.pass}`)}
            {bad ? <span className="rounded-full bg-warn-bg px-2.5 py-1 text-xs font-[600] text-warn">同步失败</span> : null}
          </div>
          <p className="mt-2.5 text-xs text-ink-3">
            其中 foreman 创建 {c.foreman} 个，人工 {c.human} 个 ·{' '}
            <Link to="/prs" className="underline">
              全部 PR
            </Link>
          </p>
        </Panel>
      )}
    </Sec>
  )
}

function Feed({ data, services, prs, now }: { data: StatusData | null; services: Service[] | null; prs: Parameters<typeof feed>[2]; now: number }) {
  const items = feed(data, services ? { services } : null, prs)
  if (items.length === 0) return null
  return (
    <Sec name="最近动态">
      <Panel>
        <ul>
          {items.map((f) => (
            <li key={f.key} className="flex gap-3 border-t border-line px-3.5 py-2.5 text-[13px] first:border-t-0">
              <time dateTime={f.at} className="w-[62px] shrink-0 text-xs leading-[1.6] text-ink-3">
                {ago(f.at, now)}
              </time>
              <span className="min-w-0 flex-1">{f.text}</span>
            </li>
          ))}
        </ul>
      </Panel>
    </Sec>
  )
}

function Failures({ data, services, now }: { data: StatusData | null; services: Service[] | null; now: number }) {
  if (!data && !services) return null
  const list = failures(data, services ? { services } : null)
  if (list.length === 0) return null
  return (
    <Sec name="近期失败" aside={`${list.length} 项`}>
      <Panel>
        <ul>
          {list.map((f) => (
            <li key={f.key} className="border-t border-line px-3.5 py-2.5 text-[13px] first:border-t-0">
              <span className="mono font-[600]">{f.source}</span> <span className="text-ink-2">{f.detail}</span>
              {ago(f.at, now) ? <span className="ml-2 text-xs text-ink-3">{ago(f.at, now)}</span> : null}
            </li>
          ))}
        </ul>
      </Panel>
    </Sec>
  )
}

export function Overview() {
  const { status, services, prs, loaded, loading, fetchedAt, refresh } = useApi()
  const data = status.env?.data ?? null
  const svc = services.env?.data ?? null
  const items = attention({
    status: data,
    services: svc,
    prs: prs.env?.data ?? null,
    now: fetchedAt,
  })
  const stamp = status.env?.generated_at ?? services.env?.generated_at
  const sub = loaded ? (stamp ? `更新于 ${new Date(stamp).toLocaleTimeString('zh-CN', { hour12: false })}` : '无更新时间') : '加载中…'
  return (
    <div>
      <PageHead
        title="总览"
        sub={sub}
        action={
          <Button onClick={refresh} disabled={loading} aria-label="刷新">
            <RefreshCw className={cn('size-4', loading && 'animate-spin')} />
            刷新
          </Button>
        }
      />
      <SyncLine className="mt-1" />
      <div className="mt-3">
        <Banner />
      </div>
      {loaded ? (
        <Attention
          items={items}
          sure={complete({
            status: data,
            services: svc,
            prs: prs.env?.data ?? null,
            now: fetchedAt,
          })}
        />
      ) : null}
      <div className="grid gap-x-6 min-[880px]:grid-cols-2">
        <ServiceDots list={svc?.services} failure={services.failure} />
        <QuotaCard data={data} now={fetchedAt} />
        <Funnel data={data} />
        <PrSummary />
      </div>
      <UsageCard data={data} />
      <Feed data={data} services={svc?.services ?? null} prs={prs.env?.data ?? null} now={fetchedAt} />
      <Failures data={data} services={svc?.services ?? null} now={fetchedAt} />
      <AuditList now={fetchedAt} />
    </div>
  )
}
