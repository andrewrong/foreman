import { ChevronLeft } from 'lucide-react'
import { useState } from 'react'
import { Link, useParams } from 'react-router'
import { HealthBar } from '@/components/healthbar'
import { Empty, PageHead, Panel, Pill, Sec } from '@/components/parts'
import { Badge } from '@/components/ui/badge'
import { useApi } from '@/lib/data'
import { ago, isProblem, type Tone } from '@/lib/overview'
import { problemFirst, useServicesHistory } from '@/lib/services'
import type { CheckResult, Episode, Service } from '@/lib/types'

const HEALTH: Record<string, { tone: Tone; text: string }> = {
  ok: { tone: 'ok', text: '正常' },
  problem: { tone: 'fail', text: '异常' },
  down: { tone: 'fail', text: '宕机' },
  stopped: { tone: 'warn', text: '已停止' },
}
const UNKNOWN = { tone: 'mute' as Tone, text: '未知' }
const healthOf = (s: Service) => HEALTH[s.status ?? ''] ?? UNKNOWN

function Deploy({ s, now }: { s: Service; now: number }) {
  const d = s.last_deploy
  if (!d) return <span className="text-ink-3">无部署记录</span>
  const ok = d.result === 'ok'
  return (
    <span>
      <span className={ok ? 'text-ok' : 'text-fail'}>{ok ? '部署成功' : '部署失败'}</span>
      {d.time ? ` · ${ago(d.time, now)}` : ''}
      {!ok && d.detail ? <span className="block text-xs text-fail">{d.detail}</span> : null}
    </span>
  )
}

// Episodes renders the list in the order the server sends it: newest first.
function Episodes({ eps, failure, now }: { eps: Episode[] | undefined; failure: string | null; now: number }) {
  if (!eps) return <p className="text-xs text-ink-3">历史不可用{failure ? '（读取失败）' : ''}</p>
  if (eps.length === 0) return <p className="text-xs text-ink-3">近 7 天无故障</p>
  return (
    <ul className="space-y-1.5">
      {eps.map((e) => (
        <li key={`${e.source}-${e.started}`} className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs">
          <Badge variant={e.ended ? 'mute' : 'fail'}>{e.ended ? '已恢复' : '进行中'}</Badge>
          <span className="mono">{e.source}</span>
          <span className="text-ink-3">
            {ago(e.started, now)}
            {e.ended ? ` → ${ago(e.ended, now)}恢复` : ''}
          </span>
          {e.detail ? <span className="basis-full text-ink-2">{e.detail}</span> : null}
        </li>
      ))}
    </ul>
  )
}

const COLS = 'min-[880px]:grid-cols-[minmax(150px,1.3fr)_96px_minmax(90px,0.8fr)_minmax(120px,1.2fr)_minmax(110px,1fr)]'

// An install-way service is a binary that gets installed, not a process the
// keeper probes, so it never has health checks (D-507): no empty bar for it.
const NO_HEALTH = '该服务无健康检查（install 方式，不运行进程）'
const noHealth = (s: Service) => s.way === 'install'

function Row({ s, now, checks }: { s: Service; now: number; checks: CheckResult[] | undefined }) {
  const h = healthOf(s)
  return (
    <li className={`grid grid-cols-[1fr_auto] items-center gap-x-3 gap-y-1 border-t border-line px-3.5 py-3 min-[880px]:px-4 min-[880px]:py-[11px] first:border-t-0 ${COLS}`}>
      <Link to={`/services/${encodeURIComponent(s.name)}`} className="mono min-w-0 truncate font-[600] hover:underline">
        {s.name}
      </Link>
      <span>
        <Badge variant={h.tone}>{h.text}</Badge>
      </span>
      <span className="text-[12.5px] text-ink-3">{[s.way, s.project].filter(Boolean).join(' · ') || '—'}</span>
      <span className="mono min-w-0 truncate text-ink-2">{s.version || '无版本记录'}</span>
      <span className="text-[12.5px] text-ink-2">
        <Deploy s={s} now={now} />
      </span>
      {checks && !noHealth(s) ? (
        <div className="col-span-full">
          <HealthBar checks={checks} />
        </div>
      ) : checks ? (
        <p className="col-span-full text-xs text-ink-3">{NO_HEALTH}</p>
      ) : null}
    </li>
  )
}

function Header() {
  return (
    <div aria-hidden className={`hidden grid-cols-[1fr_auto] gap-x-3 rounded-t-xl border-b border-line bg-surface-2 px-3.5 py-2 text-xs text-ink-3 min-[880px]:grid ${COLS}`}>
      <span>服务</span>
      <span>状态</span>
      <span>来源</span>
      <span>版本</span>
      <span>最近部署</span>
    </div>
  )
}

export function ServicesPage() {
  const { services, fetchedAt } = useApi()
  const hist = useServicesHistory()
  const [only, setOnly] = useState(false)
  const list = services.env?.data?.services
  const bad = (list ?? []).filter(isProblem).length
  const shown = list ? problemFirst(only ? list.filter(isProblem) : list) : []
  return (
    <div>
      <PageHead title="服务" sub={list ? `${list.length} 个服务 · ${bad} 个有问题` : undefined} />
      {!list ? (
        <div className="mt-4">
          <Empty role="alert">服务快照暂时读不到，状态未知。</Empty>
        </div>
      ) : list.length === 0 ? (
        <div className="mt-4">
          <Empty>没有登记的服务</Empty>
        </div>
      ) : (
        <>
          <div className="mt-4 flex flex-wrap gap-2">
            <Pill pressed={!only} onClick={() => setOnly(false)}>
              全部 {list.length}
            </Pill>
            <Pill pressed={only} onClick={() => setOnly(true)}>
              有问题 {bad}
            </Pill>
          </div>
          <Panel className="mt-3">
            <Header />
            {shown.length === 0 ? (
              <p className="px-3.5 py-6 text-center text-[13px] text-ink-3">没有有问题的服务</p>
            ) : (
              <ul aria-label="服务列表">
                {shown.map((s) => (
                  <Row key={s.name} s={s} now={fetchedAt} checks={hist.checksByName?.get(s.name)} />
                ))}
              </ul>
            )}
          </Panel>
        </>
      )}
    </div>
  )
}

export function ServiceDetail() {
  const { name = '' } = useParams()
  const { services, fetchedAt, loaded } = useApi()
  const hist = useServicesHistory()
  const back = (
    <Link to="/services" className="inline-flex items-center gap-1 text-[13px] text-ink-3 hover:text-ink">
      <ChevronLeft aria-hidden className="size-4" />
      返回服务
    </Link>
  )
  const list = services.env?.data?.services
  const s = list?.find((x) => x.name === name)
  if (!loaded) return <p className="text-ink-3">加载中…</p>
  return (
    <div>
      {back}
      {!list ? (
        <div className="mt-3">
          <Empty role="alert">服务快照暂时读不到，状态未知。</Empty>
        </div>
      ) : !s ? (
        <div className="mt-3">
          <Empty>没有名为 {name} 的服务</Empty>
        </div>
      ) : (
        <>
          <div className="mt-2 flex flex-wrap items-center gap-3">
            <h1 className="mono">{s.name}</h1>
            <Badge variant={healthOf(s).tone}>{healthOf(s).text}</Badge>
            {s.way ? <Badge variant="mute">{s.way}</Badge> : null}
            {s.project ? <span className="text-xs text-ink-3">{s.project}</span> : null}
          </div>
          {s.since ? <p className="mt-1 text-[12.5px] text-ink-3">自 {ago(s.since, fetchedAt)}起</p> : null}
          {s.unavailable ? <p className="mt-1 text-[12.5px] text-fail">不可用：{s.unavailable.reason}</p> : null}
          {s.detail ? <p className="mt-1 text-[12.5px] text-ink-2">{s.detail}</p> : null}
          {(s.problems ?? []).length > 0 ? (
            <Sec name="当前问题">
              <Panel>
                <ul>
                  {(s.problems ?? []).map((p, i) => (
                    <li key={`${p.key}-${i}`} className="border-t border-line px-3.5 py-2.5 text-[13px] first:border-t-0">
                      <span className="mono text-fail">{p.key}</span> <span className="text-ink-2">{p.detail}</span>
                    </li>
                  ))}
                </ul>
              </Panel>
            </Sec>
          ) : null}
          {hist.checksByName ? (
            <Sec name="健康检查">
              <Panel className="px-3.5 py-3 pt-8">
                {noHealth(s) ? <p className="text-xs text-ink-3">{NO_HEALTH}</p> : <HealthBar checks={hist.checksByName.get(s.name) ?? []} />}
              </Panel>
            </Sec>
          ) : null}
          <Sec name="部署">
            <Panel className="px-3.5 py-3">
              <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5 text-[13px]">
                <dt className="text-ink-3">版本</dt>
                <dd className="mono break-all">{s.version || '无记录'}</dd>
                <dt className="text-ink-3">最近部署</dt>
                <dd>
                  <Deploy s={s} now={fetchedAt} />
                </dd>
              </dl>
            </Panel>
          </Sec>
          <Sec name="故障历史">
            <Panel className="px-3.5 py-3">
              <Episodes eps={hist.byName?.get(s.name)} failure={hist.failure} now={fetchedAt} />
            </Panel>
          </Sec>
        </>
      )}
    </div>
  )
}
