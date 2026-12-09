// Money on screen. The API sends exact decimals; we only format them, and
// sums the user types are done in whole units of 0.0001 (the API's scale),
// never in floating point.

const formatters = new Map<string, Intl.NumberFormat>()

function formatter(currency: string | null | undefined): Intl.NumberFormat {
  const key = currency?.trim().toUpperCase() || ''
  let f = formatters.get(key)
  if (!f) {
    try {
      f = key
        ? new Intl.NumberFormat('en-GB', { style: 'currency', currency: key, currencyDisplay: 'narrowSymbol' })
        : new Intl.NumberFormat('en-GB', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
    } catch {
      f = new Intl.NumberFormat('en-GB', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
    }
    formatters.set(key, f)
  }
  return f
}

/** "£1,204.50", "−£30.00", or "+£900.00" with signed. */
export function formatMoney(
  amount: number | string | null | undefined,
  currency?: string | null,
  { signed = false }: { signed?: boolean } = {},
): string {
  if (amount === null || amount === undefined || amount === '') return '—'
  const n = typeof amount === 'string' ? Number(amount) : amount
  if (!Number.isFinite(n)) return '—'
  const body = formatter(currency).format(Math.abs(n))
  if (n < 0) return `−${body}`
  return signed && n > 0 ? `+${body}` : body
}

export const SCALE = 10_000 // the API keeps 4 decimal places

const DECIMAL = /^\d{1,15}(\.\d{1,4})?$/

/** "12.5" → 125000 units of 0.0001; null if it isn't a plain positive decimal. */
export function toUnits(s: string): number | null {
  const t = s.trim()
  if (!DECIMAL.test(t)) return null
  const [whole, frac = ''] = t.split('.')
  return Number(whole) * SCALE + Number(frac.padEnd(4, '0'))
}

/** A number from the API (e.g. -1204.5) → units, exactly. */
export function amountToUnits(n: number): number {
  return Math.round(n * SCALE)
}

export function unitsToString(u: number): string {
  const sign = u < 0 ? '-' : ''
  const a = Math.abs(u)
  const whole = Math.floor(a / SCALE)
  const frac = String(a % SCALE).padStart(4, '0').replace(/0+$/, '').padEnd(2, '0')
  return `${sign}${whole}.${frac}`
}

export const CENT_UNITS = SCALE / 100
