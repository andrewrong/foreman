import { cva, type VariantProps } from 'class-variance-authority'
import type { ComponentProps } from 'react'
import { cn } from '@/lib/utils'

// Status colours carry meaning only (never decoration): ok healthy, warn needs
// attention, fail down or failed, run running, wait waiting for the owner,
// mute queued or unknown. A badge is a pill: tinted fill plus a status dot.
const badgeVariants = cva('inline-flex h-[22px] items-center gap-1.5 rounded-full px-2.5 text-xs font-[550] whitespace-nowrap', {
  variants: {
    variant: {
      ok: 'bg-ok-bg text-ok',
      warn: 'bg-warn-bg text-warn',
      fail: 'bg-fail-bg text-fail',
      run: 'bg-run-bg text-run',
      wait: 'bg-wait-bg text-wait',
      mute: 'bg-mute-bg text-mute',
      outline: 'border border-line-2 text-ink-2',
    },
  },
  defaultVariants: { variant: 'outline' },
})

const DOT: Record<string, string> = {
  ok: 'bg-ok-dot',
  warn: 'bg-warn-dot',
  fail: 'bg-fail-dot',
  run: 'bg-run-dot pulse',
  wait: 'bg-wait-dot',
  mute: 'bg-mute-dot',
}

export function Badge({ className, variant, children, ...props }: ComponentProps<'span'> & VariantProps<typeof badgeVariants>) {
  const dot = variant ? DOT[variant] : undefined
  return (
    <span data-slot="badge" className={cn(badgeVariants({ variant }), className)} {...props}>
      {dot ? <span aria-hidden className={cn('size-[7px] shrink-0 rounded-full', dot)} /> : null}
      {children}
    </span>
  )
}
