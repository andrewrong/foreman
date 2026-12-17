import type { ReactNode } from 'react'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import type { Tone } from '@/lib/overview'
import { prHref } from '@/lib/pipeline'
import type { Req } from '@/lib/types'

export const TONE_BORDER: Record<Tone, string> = {
  ok: 'border-l-ok-dot',
  warn: 'border-l-warn-dot',
  fail: 'border-l-fail-dot',
  run: 'border-l-run-dot',
  wait: 'border-l-wait-dot',
  mute: 'border-l-mute-dot',
}

export function Section({ name, aside, children }: { name: string; aside?: ReactNode; children: ReactNode }) {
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
