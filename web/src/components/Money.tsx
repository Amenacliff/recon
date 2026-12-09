import { cn } from '@/lib/cn'
import { formatMoney } from '@/lib/money'

/** An amount, in tabular mono figures. Ledgers don't colour money in or out:
    the sign says it. (`tone` is kept for callers; it no longer colours.) */
export function Money({
  amount,
  currency,
  signed,
  className,
}: {
  amount: number | null | undefined
  currency?: string | null
  signed?: boolean
  tone?: boolean
  className?: string
}) {
  return <span className={cn('num whitespace-nowrap', className)}>{formatMoney(amount, currency, { signed })}</span>
}
