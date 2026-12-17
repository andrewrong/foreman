import { cva, type VariantProps } from 'class-variance-authority'
import type { ComponentProps } from 'react'
import { cn } from '@/lib/utils'

// Status colours carry meaning only (never decoration): ok healthy, warn needs
// attention, fail down or failed, run running, wait waiting for the owner,
// mute queued or unknown.
const badgeVariants = cva('inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-xs font-medium whitespace-nowrap', {
  variants: {
    variant: {
      ok: 'border-transparent bg-ok-bg text-ok',
      warn: 'border-transparent bg-warn-bg text-warn',
      fail: 'border-transparent bg-fail-bg text-fail',
      run: 'border-transparent bg-run-bg text-run',
      wait: 'border-transparent bg-wait-bg text-wait',
      mute: 'border-transparent bg-mute-bg text-mute',
      outline: 'border-line text-ink-2',
    },
  },
  defaultVariants: { variant: 'outline' },
})

export function Badge({ className, variant, ...props }: ComponentProps<'span'> & VariantProps<typeof badgeVariants>) {
  return <span data-slot="badge" className={cn(badgeVariants({ variant }), className)} {...props} />
}
