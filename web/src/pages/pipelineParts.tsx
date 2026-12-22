import { useEffect, useState, type ReactNode } from 'react'
import { useLocation } from 'react-router'
import { Panel } from '@/components/parts'
import type { Tone } from '@/lib/overview'
import { prHref } from '@/lib/pipeline'
import type { Req } from '@/lib/types'
import { cn } from '@/lib/utils'

export const TONE_BORDER: Record<Tone, string> = {
  ok: 'border-l-ok-dot',
  warn: 'border-l-warn-dot',
  fail: 'border-l-fail-dot',
  run: 'border-l-run-dot',
  wait: 'border-l-wait-dot',
  mute: 'border-l-mute-dot',
}

// useTarget tells whether the URL hash names this section; the section is then
// scrolled into view once and highlighted, so a link from the overview lands on
// the thing it names (D-504). Spread anchor(id, on) on the element and pass
// setEl as its ref callback.
export function useTarget(id: string) {
  const { hash } = useLocation()
  const [el, setEl] = useState<HTMLElement | null>(null) // the section may mount after the data loads
  const on = hash === `#${id}`
  useEffect(() => {
    if (on) el?.scrollIntoView?.({ block: 'start' })
  }, [on, el])
  return { setEl, on }
}

export function anchor(id: string, on: boolean) {
  return { id, 'data-target': on ? 'true' : 'false' }
}

export function Section({ name, id, aside, children }: { name: string; id: string; aside?: ReactNode; children: ReactNode }) {
  const { setEl, on } = useTarget(id)
  return (
    <Panel className={on ? 'ring-2 ring-wait-dot' : undefined}>
      <section aria-label={name} ref={setEl} {...anchor(id, on)}>
        <div className="flex items-center justify-between gap-2 px-3.5 pt-3">
          <h2 className="text-[13px] font-[650] text-ink-2">{name}</h2>
          {aside}
        </div>
        <div className="px-3.5 pb-3 pt-2">{children}</div>
      </section>
    </Panel>
  )
}

export function NoData({ children }: { children: ReactNode }) {
  return <p className="py-2 text-sm text-ink-3">{children}</p>
}

// PRLink is a link only for an https url; anything else stays plain text.
export function PRLink({ r }: { r: Req }) {
  if (!r.pr) return null
  const text = `PR #${r.pr.number}`
  const href = prHref(r)
  return href ? (
    <a href={href} target="_blank" rel="noopener noreferrer" className="text-xs text-run underline">
      {text}
    </a>
  ) : (
    <span className="text-xs text-ink-3">{text}</span>
  )
}

const CHAIN: { key: string; label: string }[] = [
  { key: 'proposed', label: '提出' },
  { key: 'dev', label: '开发' },
  { key: 'merged', label: '合并' },
  { key: 'live', label: '上线' },
]

// Chain is where a requirement is in 提出 → 开发 → 合并 → 上线 (D-572). The
// daemon decides the step; 上线 only means the running service contains the
// merge, so a merged requirement says it is not live yet. Nothing for a
// requirement outside the chain (dropped) or from an older daemon.
export function Chain({ r, detail }: { r: Req; detail?: boolean }) {
  const at = CHAIN.findIndex((c) => c.key === r.chain)
  if (at < 0) return null
  const sha = r.merge_sha ? r.merge_sha.slice(0, 7) : ''
  return (
    <div role="group" aria-label="进度链" className="flex flex-wrap items-center gap-x-1.5 gap-y-1 text-[11px]">
      {CHAIN.map((c, i) => (
        <span key={c.key} className="flex items-center gap-1.5">
          {i > 0 ? <span aria-hidden className="text-ink-2">→</span> : null}
          <span aria-current={i === at ? 'step' : undefined} className={cn('rounded px-1.5 py-0.5', i === at ? 'bg-run-bg font-[650] text-run' : 'bg-surface-2 text-ink-2')}>
            {c.label}
          </span>
        </span>
      ))}
      {detail && r.chain === 'merged' ? <span className="text-warn">已合并{sha ? `（${sha}）` : ''}，线上服务还没有包含这次合并</span> : null}
      {detail && r.chain === 'live' && sha ? <span className="text-ink-3">合并 {sha} 已在线上服务中</span> : null}
    </div>
  )
}
