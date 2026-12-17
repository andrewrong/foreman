import { Link } from 'react-router'
import { Chip } from '@/components/parts'
import { Badge } from '@/components/ui/badge'
import { ago, type Tone } from '@/lib/overview'
import { prHref, projectOf, stageSequence } from '@/lib/pipeline'
import { ciLabel, safeHref, type PrIndex } from '@/lib/prs'
import type { Req } from '@/lib/types'
import { cn } from '@/lib/utils'

// PrChips shows the PR number and its CI state. The PR comes from the
// requirement's own record, the CI state only from the PR mirror; a missing
// mirror row simply shows no CI chip.
export function PrChips({ r, idx }: { r: Req; idx: PrIndex | null }) {
  const mirror = idx?.byReq.get(r.id) ?? (r.pr ? idx?.byNum.get(`${projectOf(r.id)}#${r.pr.number}`) : undefined)
  const number = r.pr?.number ?? mirror?.number
  if (number === undefined) return null
  const href = prHref(r) ?? safeHref(mirror?.url)
  const ci = ciLabel(mirror?.ci)
  const text = `PR #${number}`
  return (
    <>
      {href ? (
        <a href={href} target="_blank" rel="noopener noreferrer" className="inline-flex">
          <Chip className="text-run underline">{text}</Chip>
        </a>
      ) : (
        <Chip>{text}</Chip>
      )}
      {ci ? <Chip tone={ci.tone}>{ci.text}</Chip> : null}
    </>
  )
}

const NEEDS: Tone[] = ['wait']

// Card is one requirement: id and age on top, a clamped title, chips below.
export function Card({ r, tone, status, kind, extra, children }: { r: Req; tone: Tone; status: string; kind: string; extra?: string; children?: React.ReactNode }) {
  return (
    <li data-status={kind} className={cn('rounded-xl border bg-surface p-3', NEEDS.includes(tone) ? 'border-wait-dot bg-wait-bg' : 'border-line')}>
      <div className="flex items-center justify-between gap-2 text-xs">
        <Link to={`/pipeline/${encodeURIComponent(r.id)}`} className="mono font-[600] hover:underline">
          {r.id}
        </Link>
        <span className="text-ink-3">{extra}</span>
      </div>
      <p className="mt-1 line-clamp-2 text-[13.5px] font-[550]">{r.title}</p>
      <div className="mt-2 flex flex-wrap items-center gap-1.5">
        <Badge variant={tone}>{status}</Badge>
        {children}
      </div>
    </li>
  )
}

export function Stepper({ r }: { r: Req }) {
  return (
    <ol aria-label="阶段" className="flex flex-wrap gap-1 text-[11px]">
      {stageSequence(r).map((s) => (
        <li key={s.key} aria-current={s.current ? 'step' : undefined} className={cn('rounded px-1.5 py-0.5', s.current ? 'bg-run-bg font-[650] text-run' : 'bg-surface-2 text-ink-2')}>
          {s.label}
        </li>
      ))}
    </ol>
  )
}

export function age(at: string | undefined, now: number): string {
  return ago(at, now)
}
