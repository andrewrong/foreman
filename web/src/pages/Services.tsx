import { Badge } from '@/components/ui/badge'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { useApi } from '@/lib/data'
import { ago } from '@/lib/overview'
import { useServicesHistory } from '@/lib/services'
import type { Episode, Service } from '@/lib/types'
import type { Tone } from '@/lib/overview'

const HEALTH: Record<string, { tone: Tone; text: string }> = {
  ok: { tone: 'ok', text: '正常' },
  problem: { tone: 'fail', text: '异常' },
  down: { tone: 'fail', text: '宕机' },
  stopped: { tone: 'warn', text: '已停止' },
}
const UNKNOWN = { tone: 'mute' as Tone, text: '未知' }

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
  if (!eps) return <p className="text-xs text-ink-3">历史不可用{failure ? `（${failure}）` : ''}</p>
  if (eps.length === 0) return <p className="text-xs text-ink-3">近 7 天无故障</p>
  return (
    <ul className="space-y-1">
      {eps.map((e) => (
        <li key={`${e.source}-${e.started}`} className="flex flex-wrap items-baseline gap-x-2 text-xs">
          <Badge variant={e.ended ? 'mute' : 'fail'}>{e.ended ? '已恢复' : '进行中'}</Badge>
          <span className="font-mono">{e.source}</span>
          <span className="text-ink-3">
            {ago(e.started, now)}
            {e.ended ? ` → ${ago(e.ended, now)}恢复` : ''}
          </span>
          {e.detail ? <span className="basis-full break-words text-ink-2">{e.detail}</span> : null}
        </li>
      ))}
    </ul>
  )
}

function ServiceCard({ s, eps, failure, now }: { s: Service; eps: Episode[] | undefined; failure: string | null; now: number }) {
  const h = HEALTH[s.status ?? ''] ?? UNKNOWN
  return (
    <Card>
      <article aria-label={s.name} className="p-4">
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="font-mono text-sm font-semibold">{s.name}</h2>
          <Badge variant={h.tone}>{h.text}</Badge>
          {s.way ? <Badge variant="mute">{s.way}</Badge> : null}
          {s.project ? <span className="text-xs text-ink-3">{s.project}</span> : null}
        </div>
        {s.since ? <p className="mt-1 text-xs text-ink-3">自 {ago(s.since, now)}起</p> : null}
        {s.detail ? <p className="mt-1 break-words text-xs text-ink-2">{s.detail}</p> : null}
        <dl className="mt-2 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-sm">
          <dt className="text-ink-3">版本</dt>
          <dd className="break-all font-mono text-xs">{s.version || '无记录'}</dd>
          <dt className="text-ink-3">最近部署</dt>
          <dd>
            <Deploy s={s} now={now} />
          </dd>
        </dl>
        <div className="mt-3 border-t border-line pt-2">
          <Episodes eps={eps} failure={failure} now={now} />
        </div>
      </article>
    </Card>
  )
}

export function ServicesPage() {
  const { services, fetchedAt } = useApi()
  const hist = useServicesHistory(fetchedAt)
  const list = services.env?.data?.services
  return (
    <div className="space-y-4">
      <h1 className="text-xl font-semibold tracking-tight">服务</h1>
      {!list ? (
        <Card>
          <CardHeader>
            <CardTitle>无数据</CardTitle>
          </CardHeader>
          <CardContent>
            <p className="text-sm text-ink-3">{services.failure ?? '服务快照不可用'}</p>
          </CardContent>
        </Card>
      ) : list.length === 0 ? (
        <p className="text-sm text-ink-3">没有登记的服务。</p>
      ) : (
        <div className="grid gap-3 md:grid-cols-2">
          {list.map((s) => (
            <ServiceCard key={s.name} s={s} eps={hist.byName?.get(s.name)} failure={hist.failure} now={fetchedAt} />
          ))}
        </div>
      )}
    </div>
  )
}
