import { cva, type VariantProps } from 'class-variance-authority'
import type { ComponentProps } from 'react'
import { cn } from '@/lib/cn'

const badge = cva(
  'inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-xs font-medium whitespace-nowrap [&_svg]:size-3',
  {
    variants: {
      tone: {
        ok: 'bg-ok-soft text-ok',
        wait: 'bg-wait-soft text-wait-ink',
        open: 'bg-open-soft text-open',
        flag: 'bg-flag-soft text-flag',
        accent: 'bg-accent-soft text-accent-strong',
        plain: 'bg-ink/5 text-ink-soft',
      },
    },
    defaultVariants: { tone: 'plain' },
  },
)

export function Badge({ className, tone, ...props }: ComponentProps<'span'> & VariantProps<typeof badge>) {
  return <span className={cn(badge({ tone }), className)} {...props} />
}

export function Dot({ className }: { className?: string }) {
  return <span className={cn('inline-block size-1.5 rounded-full bg-current', className)} />
}
