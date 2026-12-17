import { ExternalLink } from 'lucide-react'
import { useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Card, CardContent } from '@/components/ui/card'
import { useApi, useEnvelope } from '@/lib/data'
import { ago } from '@/lib/overview'
import { FILTERS, STATE, ciLabel, countPrs, filterPrs, reviewLabel, safeHref, type Pr, type PrFilter, type PrProject, type PrsData } from '@/lib/prs'
import { cn } from '@/lib/utils'

function PrRow({ pr, now }: { pr: Pr; now: number }) {
  const st = STATE[pr.state ?? ''] ?? { text: pr.state ?? '?', tone: 'mute' as const }
  const ci = ciLabel(pr.ci)
  const review = reviewLabel(pr.review)
  const href = safeHref(pr.url)
  const when = pr.state === 'merged' && pr.merged_at ? `合并于 ${ago(pr.merged_at, now)}` : `更新于 ${ago(pr.updated_at, now)}`
  return (
    <li className="flex flex-col gap-1.5 border-t border-line py-3 first:border-t-0">
      <div className="flex items-start gap-2">
        <span className="font-mono text-sm text-ink-3">#{pr.number}</span>
        <span className="min-w-0 flex-1 break-words text-sm font-medium">{pr.title}</span>
        {href ? (
          <a href={href} target="_blank" rel="noopener noreferrer" aria-label="GitHub" className="shrink-0 text-ink-3 hover:text-ink">
            <ExternalLink className="size-4" />
          </a>
        ) : null}
      </div>
      <div className="flex flex-wrap items-center gap-1.5 text-xs">
        <Badge variant={st.tone}>{st.text}</Badge>
        {pr.draft ? <Badge variant="outline">草稿</Badge> : null}
        {ci ? <Badge variant={ci.tone}>{ci.text}</Badge> : null}
        {review ? <Badge variant={review.tone}>{review.text}</Badge> : null}
        {pr.req_id ? <span className="font-mono text-ink-2">{pr.req_id}</span> : null}
        <span className="text-ink-3">{when}</span>
      </div>
    </li>
  )
}

function SyncLine({ p, now }: { p: PrProject; now: number }) {
  return (
    <div className="mb-2 flex flex-col gap-1 text-xs text-ink-3">
      <span>{p.last_synced_at ? `同步于 ${ago(p.last_synced_at, now)}` : '同步于 尚未成功'}</span>
      {p.sync_error ? (
        <span role="alert" className="break-words text-fail">
          同步出错：{p.sync_error}
        </span>
      ) : null}
    </div>
  )
}

export function PRs() {
  const { fetchedAt: now } = useApi()
  const { env, failure, loaded } = useEnvelope<PrsData>('/api/prs')
  const [picked, setPicked] = useState<string | null>(null)
  const [filter, setFilter] = useState<PrFilter>('open')

  const projects = env?.data?.projects
  let body
  if (!loaded) {
    body = <p className="py-2 text-sm text-ink-3">加载中…</p>
  } else if (!projects) {
    body = <p className="py-2 text-sm text-ink-3">无数据（{failure ?? env?.error ?? 'daemon 不可用'}）</p>
  } else if (projects.length === 0) {
    body = <p className="py-2 text-sm text-ink-3">还没有同步过任何项目。</p>
  } else {
    const cur = projects.find((p) => p.project === picked) ?? projects[0]!
    const rows = filterPrs(cur.prs, filter)
    body = (
      <>
        <div role="tablist" aria-label="项目" className="flex gap-1 overflow-x-auto border-b border-line">
          {projects.map((p) => (
            <button
              key={p.project}
              role="tab"
              type="button"
              aria-selected={p.project === cur.project}
              onClick={() => setPicked(p.project)}
              className={cn('shrink-0 border-b-2 border-transparent px-3 py-2 text-sm text-ink-2', p.project === cur.project && 'border-ink font-semibold text-ink')}
            >
              {p.project}
            </button>
          ))}
        </div>
        <div className="mt-3">
          <SyncLine p={cur} now={now} />
          <div className="mb-2 flex flex-wrap gap-2">
            {FILTERS.map((f) => (
              <button
                key={f.key}
                type="button"
                aria-pressed={filter === f.key}
                onClick={() => setFilter(f.key)}
                className={cn('rounded-full border border-line px-3 py-1 text-xs text-ink-2', filter === f.key && 'bg-surface-2 font-semibold text-ink')}
              >
                {f.label} {countPrs(cur.prs, f.key)}
              </button>
            ))}
          </div>
          {rows.length === 0 ? (
            <p className="py-2 text-sm text-ink-3">没有符合条件的 PR。</p>
          ) : (
            <ul aria-label={`${cur.project} 的 PR`}>
              {rows.map((pr) => (
                <PrRow key={pr.number} pr={pr} now={now} />
              ))}
            </ul>
          )}
        </div>
      </>
    )
  }
  return (
    <div className="mx-auto flex max-w-3xl flex-col gap-4">
      <h1 className="text-lg font-semibold">PR</h1>
      <Card>
        <CardContent>{body}</CardContent>
      </Card>
    </div>
  )
}
