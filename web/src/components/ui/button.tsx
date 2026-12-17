import { cva, type VariantProps } from 'class-variance-authority'
import type { ComponentProps } from 'react'
import { cn } from '@/lib/utils'

const buttonVariants = cva(
  'inline-flex min-h-9 items-center justify-center gap-1.5 rounded-[9px] text-[13.5px] font-[550] transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-run-dot disabled:opacity-50',
  {
    variants: {
      variant: {
        default: 'bg-brand text-on-brand hover:opacity-90',
        outline: 'border border-line-2 bg-surface text-ink hover:bg-surface-2',
        ghost: 'text-ink-2 hover:bg-surface-2',
      },
      size: { default: 'px-3.5', icon: 'w-9' },
    },
    defaultVariants: { variant: 'outline', size: 'default' },
  },
)

export function Button({ className, variant, size, type = 'button', ...props }: ComponentProps<'button'> & VariantProps<typeof buttonVariants>) {
  return <button data-slot="button" type={type} className={cn(buttonVariants({ variant, size }), className)} {...props} />
}
