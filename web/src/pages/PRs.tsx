import { ExternalLink } from 'lucide-react'
import { useEffect, useState } from 'react'
import { SyncLine } from '@/components/SyncLine'
import { Chip, Empty, PageHead, Panel, Pill } from '@/components/parts'
import { Badge } from '@/components/ui/badge'
import { useApi } from '@/lib/data'
import { ago } from '@/lib/overview'
import { FILTERS, STATE, allPrs, ciLabel, reviewLabel, safeHref, syncFailed, syncNote, type PrFilter, type ProjectPr } from '@/lib/prs'

const DESKTOP = '(min-width: 880px)'

// useDesktop is false where matchMedia is missing (jsdom) so the card layout
// is the default.
function useDesktop(): boolean {
  const mq = () => (typeof window.matchMedia === 'function' ? window.matchMedia(DESKTOP) : null)
  const [on, setOn] = useState(() => mq()?.matches ?? false)
  useEffect(() => {
    const m = mq()
    if (!m) return
    const h = () => setOn(m.matches)
    m.addEventListener('change', h)
    return () => m.removeEventListener('change', h)
  }, [])
  return on
}

function when(pr: ProjectPr, now: number): string {
  return pr.state === 'merged' && pr.merged_at ? `合并于 ${ago(pr.merged_at, now)}` : `更新于 ${ago(pr.updated_at, now)}`
}

function Badges({ pr }: { pr: ProjectPr }) {
  const st = STATE[pr.state ?? ''] ?? { text: pr.state ?? '?', tone: 'mute' as const }
  const ci = ciLabel(pr.ci)
  const review = reviewLabel(pr.review)
  return (
    <>
      <Badge variant={st.tone}>{st.text}</Badge>
      {pr.draft ? <Chip>草稿</Chip> : null}
      {ci ? <Badge variant={ci.tone}>{ci.text}</Badge> : null}
      {review ? <Badge variant={review.tone}>{review.text}</Badge> : null}
    </>
  )
}

function Ext({ pr }: { pr: ProjectPr }) {
  const href = safeHref(pr.url)
  if (!href) return null
  return (
    <a href={href} target="_blank" rel="noopener noreferrer" aria-label={`在 GitHub 打开 #${pr.number}`} className="inline-flex size-6 shrink-0 items-center justify-center text-ink-3 hover:text-ink">
      <ExternalLink className="size-4" />
    </a>
  )
}

function Cards({ rows, now }: { rows: ProjectPr[]; now: number }) {
  return (
    <ul aria-label="PR 列表" className="flex flex-col gap-2">
      {rows.map((pr) => (
        <li key={`${pr.project}#${pr.number}`} className="rounded-xl border border-line bg-surface p-3">
          <div className="flex items-start gap-2">
            <span className="mono text-xs text-ink-3">
              {pr.project} #{pr.number}
            </span>
            <span className="flex-1" />
            <Ext pr={pr} />
          </div>
          <p className="mt-1 text-[13.5px] font-[550]">{pr.title}</p>
          <div className="mt-2 flex flex-wrap items-center gap-1.5">
            <Badges pr={pr} />
          </div>
          <p className="mt-2 text-xs text-ink-3">
            {pr.author ? `${pr.author} · ` : ''}
            {pr.req_id ? `${pr.req_id} · ` : ''}
            {when(pr, now)}
          </p>
        </li>
      ))}
    </ul>
  )
}

function Table({ rows, now }: { rows: ProjectPr[]; now: number }) {
  const th = 'px-3.5 py-2 text-left text-xs font-[600] text-ink-3'
  return (
    <Panel>
      <table className="w-full table-fixed border-collapse text-[13px]">
        <thead className="bg-surface-2">
          <tr>
            <th className={`${th} w-[17%]`}>项目 / 编号</th>
            <th className={th}>标题</th>
            <th className={`${th} w-[10%]`}>作者</th>
            <th className={`${th} w-[26%]`}>状态</th>
            <th className={`${th} w-[12%]`}>更新</th>
            <th className={`${th} w-10`}>
              <span className="sr-only">链接</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {rows.map((pr) => (
            <tr key={`${pr.project}#${pr.number}`} className="border-t border-line align-top">
              <td className="mono px-4 py-[11px] text-xs text-ink-2 break-words">
                {pr.project} #{pr.number}
              </td>
              <td className="px-4 py-[11px] font-[550]">
                {pr.title}
                {pr.req_id ? <span className="mono ml-2 text-xs font-normal text-ink-3">{pr.req_id}</span> : null}
              </td>
              <td className="px-4 py-[11px] text-ink-2">{pr.author ?? ''}</td>
              <td className="px-4 py-[11px]">
                <div className="flex flex-wrap items-center gap-1.5">
                  <Badges pr={pr} />
                </div>
              </td>
              <td className="px-4 py-[11px] text-xs text-ink-3">{when(pr, now)}</td>
              <td className="px-4 py-[11px]">
                <Ext pr={pr} />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </Panel>
  )
}

export function PRs() {
  const { prs, fetchedAt: now, loaded } = useApi()
  const desktop = useDesktop()
  const [project, setProject] = useState<string | null>(null)
  const [status, setStatus] = useState<PrFilter>('open')
  const [author, setAuthor] = useState('')

  const data = prs.env?.data
  const projects = data?.projects
  let body
  if (!loaded) {
    body = <p className="text-ink-3">加载中…</p>
  } else if (!projects) {
    body = <Empty role="alert">PR 数据暂时读不到，稍后会自动重试。</Empty>
  } else if (projects.length === 0 || allPrs(data).length === 0) {
    body = <Empty>还没有同步到任何 PR</Empty>
  } else {
    const all = allPrs(data)
    const authors = [...new Set(all.map((p) => p.author).filter((a): a is string => !!a))].sort()
    const inProject = all.filter((p) => project === null || p.project === project)
    const rows = inProject.filter((p) => p.state === status && (author === '' || p.author === author))
    const failed = syncFailed(data)
    body = (
      <>
        {failed.map((p) => (
          <p key={p.project} className="mb-3 rounded-lg border border-warn-dot bg-warn-bg px-3 py-2 text-[13px] text-warn">
            {syncNote(p, now)}
          </p>
        ))}
        <div className="flex gap-2 overflow-x-auto pb-1" role="group" aria-label="项目">
          <Pill pressed={project === null} onClick={() => setProject(null)}>
            全部项目 <span className="num text-xs opacity-80">{all.length}</span>
          </Pill>
          {projects.map((p) => (
            <Pill key={p.project} pressed={project === p.project} onClick={() => setProject(p.project)}>
              {p.project} <span className="num text-xs opacity-80">{p.prs?.length ?? 0}</span>
            </Pill>
          ))}
        </div>
        <div className="mt-2 mb-3 flex flex-wrap items-center gap-2" role="group" aria-label="筛选">
          {FILTERS.map((f) => (
            <Pill key={f.key} pressed={status === f.key} onClick={() => setStatus(f.key)}>
              {f.label} <span className="num text-xs opacity-80">{inProject.filter((p) => p.state === f.key).length}</span>
            </Pill>
          ))}
          <label className="ml-auto inline-flex max-w-full items-center gap-2 text-[13px] text-ink-2">
            作者
            <select value={author} onChange={(e) => setAuthor(e.target.value)} aria-label="作者" className="h-9 w-40 max-w-full rounded-lg border border-line-2 bg-surface px-2 text-[13px] text-ink">
              <option value="">全部</option>
              {authors.map((a) => (
                <option key={a} value={a}>
                  {a}
                </option>
              ))}
            </select>
          </label>
        </div>
        {rows.length === 0 ? <Empty>没有符合条件的 PR</Empty> : desktop ? <Table rows={rows} now={now} /> : <Cards rows={rows} now={now} />}
      </>
    )
  }
  return (
    <div>
      <PageHead title="项目 PR" sub={<SyncLine syncNow />} />
      <div className="mt-4">{body}</div>
    </div>
  )
}
