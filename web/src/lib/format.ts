const dayFmt = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short' })
const fullFmt = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric' })

/** "2026-03-12" → "12 Mar" (or "12 Mar 2026" with year). Dates are calendar days, no time zone. */
export function formatDay(iso: string | null | undefined, withYear = false): string {
  if (!iso) return '—'
  const [y, m, d] = iso.slice(0, 10).split('-').map(Number)
  if (!y || !m || !d) return iso
  return (withYear ? fullFmt : dayFmt).format(new Date(Date.UTC(y, m - 1, d, 12)))
}

const rtf = new Intl.RelativeTimeFormat('en', { numeric: 'auto' })

/** "3 minutes ago", "in 42 seconds". */
export function relativeTime(iso: string, now = Date.now()): string {
  const diff = (new Date(iso).getTime() - now) / 1000
  const abs = Math.abs(diff)
  if (abs < 45) return diff < 0 ? 'just now' : 'in a moment'
  if (abs < 3600) return rtf.format(Math.round(diff / 60), 'minute')
  if (abs < 86400) return rtf.format(Math.round(diff / 3600), 'hour')
  return rtf.format(Math.round(diff / 86400), 'day')
}

/** "0:42" for a countdown. */
export function countdown(ms: number): string {
  const s = Math.max(0, Math.ceil(ms / 1000))
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`
}

export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(0)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}

export const KIND_LABELS: Record<string, string> = {
  payment: 'Payment',
  partial_payment: 'Part payment',
  duplicate_payment: 'Duplicate payment',
  credit_applied: 'Credit note',
  income: 'Income',
  bank_fee: 'Bank fee',
  payroll: 'Payroll',
  transfer: 'Transfer',
  missing_document: 'Missing document',
}

export const FLAG_LABELS: Record<string, string> = {
  duplicate_document: 'Duplicate document',
  paid_twice: 'Paid twice',
  total_mismatch: 'Total mismatch',
  fx: 'Foreign currency',
  tip_included: 'Tip included',
  not_a_financial_document: 'Not a financial document',
  prompt_injection: 'Suspicious instructions',
  credit_note_unapplied: 'Credit note not applied',
  other: 'Other',
}

export const DOC_TYPE_LABELS: Record<string, string> = {
  invoice: 'Invoice',
  receipt: 'Receipt',
  bank_statement: 'Statement',
  credit_note: 'Credit note',
  unknown: 'Other',
}

export const label = (map: Record<string, string>, key: string) =>
  map[key] ?? key.replaceAll('_', ' ').replace(/^./, (c) => c.toUpperCase())
