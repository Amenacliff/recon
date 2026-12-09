import { AlertTriangle, ArrowRight, Upload } from 'lucide-react'
import { Link, useNavigate } from 'react-router'
import { useDocuments, useRecon } from '@/api/queries'
import type { Line, LineState, ReconView } from '@/api/types'
import { AgentPanel } from '@/components/AgentPanel'
import { DocStatusPill, StateMark, Tick } from '@/components/chips'
import { Money } from '@/components/Money'
import { Button } from '@/components/ui/button'
import { Card, CardHeader } from '@/components/ui/card'
import { EmptyState, Skeleton } from '@/components/ui/misc'
import { useNow } from '@/hooks/useNow'
import { cn } from '@/lib/cn'
import { DOC_TYPE_LABELS, FLAG_LABELS, formatDay, label, relativeTime } from '@/lib/format'
import { amountToUnits, formatMoney, SCALE } from '@/lib/money'

const monthFmt = new Intl.DateTimeFormat('en-GB', { month: 'long', year: 'numeric', timeZone: 'UTC' })

/** The month most of the statement lines fall in, like "March 2026". */
function period(lines: Line[]): string | null {
  const counts = new Map<string, number>()
  for (const l of lines) counts.set(l.date.slice(0, 7), (counts.get(l.date.slice(0, 7)) ?? 0) + 1)
  const [top] = [...counts.entries()].sort((a, b) => b[1] - a[1])
  if (!top) return null
  const [y, m] = top[0].split('-').map(Number)
  return monthFmt.format(new Date(Date.UTC(y!, m! - 1, 15)))
}

const units = (l: Line) => Math.abs(amountToUnits(l.amount))

function totals(lines: Line[]) {
  const by: Record<LineState, { n: number; u: number }> = {
    confirmed: { n: 0, u: 0 },
    proposed: { n: 0, u: 0 },
    unresolved: { n: 0, u: 0 },
  }
  for (const l of lines) {
    by[l.state].n++
    by[l.state].u += units(l)
  }
  return by
}

const SEGMENT = { confirmed: 'bg-accent', proposed: 'bg-wait/60', unresolved: 'bg-ink/10' } as const
const STATE_NAME = { confirmed: 'confirmed', proposed: 'to review', unresolved: 'unmatched' } as const

/** Every line of the month in date order, each as wide as its amount. */
function StatementStrip({ lines }: { lines: Line[] }) {
  const navigate = useNavigate()
  const sorted = [...lines].sort((a, b) => a.date.localeCompare(b.date))
  const total = sorted.reduce((s, l) => s + units(l), 0) || 1
  return (
    <div>
      <div className="flex h-12 gap-px overflow-hidden rounded-md bg-surface">
        {sorted.map((l) => {
          const share = units(l) / total
          return (
            <button
              key={l.transaction_id}
              onClick={() => navigate(`/review?line=${l.transaction_id}`)}
              title={`${formatDay(l.date)} · ${l.counterparty || l.description} · ${formatMoney(l.amount, l.currency, { signed: true })} · ${STATE_NAME[l.state]}`}
              style={{ flexGrow: Math.max(share, 0.004), flexBasis: 0 }}
              className={cn(
                'grid min-w-[3px] cursor-pointer place-items-center transition-opacity hover:opacity-80',
                SEGMENT[l.state],
              )}
            >
              {l.state === 'confirmed' && share > 0.03 && <Tick className="size-3.5 text-white" />}
            </button>
          )
        })}
      </div>
      <div className="mt-2 flex justify-between text-xs text-ink-faint num">
        <span>{formatDay(sorted[0]?.date)}</span>
        <span className="font-sans">Each block is one statement line, as wide as its amount</span>
        <span>{formatDay(sorted.at(-1)?.date)}</span>
      </div>
    </div>
  )
}

function StatRow({ mark, name, n, amount, currency, to }: {
  mark: React.ReactNode
  name: string
  n: number
  amount?: number
  currency?: string | null
  to?: string
}) {
  const body = (
    <>
      <span className="grid w-4 place-items-center">{mark}</span>
      <span className="flex-1 text-sm text-ink-soft">{name}</span>
      <span className="w-8 text-right text-sm text-ink-faint num">{n}</span>
      <span className="w-28 text-right text-sm num">{amount != null ? formatMoney(amount, currency) : ''}</span>
    </>
  )
  const cls = 'flex h-9 items-center gap-3 px-5'
  return to ? (
    <Link to={to} className={cn(cls, 'transition-colors hover:bg-raised')}>{body}</Link>
  ) : (
    <div className={cls}>{body}</div>
  )
}

function outstanding(v: ReconView) {
  const by = new Map<string, number>()
  for (const inv of v.open_invoices) {
    const c = inv.currency ?? ''
    by.set(c, (by.get(c) ?? 0) + amountToUnits(inv.open_balance ?? 0))
  }
  const [top] = [...by.entries()].sort((a, b) => b[1] - a[1])
  return { currency: top?.[0] ?? null, amount: top ? top[1] / SCALE : 0 }
}

function Position({ v }: { v: ReconView }) {
  const t = totals(v.lines)
  const currency = v.lines[0]?.currency ?? null
  const all = t.confirmed.u + t.proposed.u + t.unresolved.u
  const open = (t.proposed.u + t.unresolved.u) / SCALE
  const o = outstanding(v)
  return (
    <Card className="grid lg:grid-cols-[minmax(0,1fr)_400px]">
      <div className="flex flex-col justify-between gap-8 p-6">
        <div>
          <p className="text-sm text-ink-soft">Not yet confirmed</p>
          <p className="mt-2 text-figure font-medium num">{formatMoney(open, currency)}</p>
          <p className="mt-2 text-sm text-ink-faint">
            of <span className="num">{formatMoney(all / SCALE, currency)}</span> through the account in{' '}
            <span className="num">{v.summary.lines}</span> lines
          </p>
        </div>
        <StatementStrip lines={v.lines} />
      </div>
      <div className="border-t border-line py-3 lg:border-t-0 lg:border-l">
        <StatRow mark={<Tick className="text-accent" />} name="Confirmed" n={t.confirmed.n} amount={t.confirmed.u / SCALE} currency={currency} to="/review?filter=confirmed" />
        <StatRow mark={<StateMark state="proposed" />} name="Proposed by the agent" n={t.proposed.n} amount={t.proposed.u / SCALE} currency={currency} to="/review" />
        <StatRow mark={<StateMark state="unresolved" />} name="Unmatched" n={t.unresolved.n} amount={t.unresolved.u / SCALE} currency={currency} to="/review" />
        <div className="mx-5 my-2 border-t border-line" />
        <StatRow
          mark={<span className="size-1.5 rounded-full bg-ink/25" />}
          name="Unpaid invoices"
          n={v.summary.open_invoices}
          amount={o.amount}
          currency={o.currency}
        />
        <StatRow
          mark={<span className={cn('size-1.5 rounded-full', v.summary.open_flags ? 'bg-flag' : 'bg-ink/25')} />}
          name="Open flags"
          n={v.summary.open_flags}
          to="/review?tab=flags"
        />
      </div>
    </Card>
  )
}

function NeedsAttention({ v }: { v: ReconView }) {
  const lines = v.lines
    .filter((l) => l.state !== 'confirmed')
    .sort((a, b) => (a.state === b.state ? b.date.localeCompare(a.date) : a.state === 'proposed' ? -1 : 1))
    .slice(0, 6)
  const flags = v.flags.filter((f) => f.status === 'open').slice(0, 3)
  if (!lines.length && !flags.length)
    return <EmptyState title="Nothing needs you">Every line is confirmed and no flags are open</EmptyState>
  return (
    <ul className="border-t border-line">
      {flags.map((f) => (
        <li key={f.id} className="border-b border-line last:border-b-0">
          <Link to="/review?tab=flags" className="grid grid-cols-[16px_56px_minmax(0,1fr)_auto] items-center gap-3 px-5 py-3 transition-colors hover:bg-raised">
            <AlertTriangle className="size-4 text-flag" />
            <span className="text-xs text-flag">Flag</span>
            <div className="min-w-0">
              <p className="text-sm font-medium">{label(FLAG_LABELS, f.kind)}</p>
              <p className="truncate text-sm text-ink-faint">{f.detail}</p>
            </div>
            <ArrowRight className="size-4 text-ink-faint" />
          </Link>
        </li>
      ))}
      {lines.map((l) => (
        <AttentionLine key={l.transaction_id} l={l} />
      ))}
    </ul>
  )
}

function AttentionLine({ l }: { l: Line }) {
  const m = l.matches[0]
  return (
    <li className="border-b border-line last:border-b-0">
      <Link
        to={`/review?line=${l.transaction_id}`}
        className="grid grid-cols-[16px_56px_minmax(0,1fr)_auto] items-center gap-3 px-5 py-3 transition-colors hover:bg-raised"
      >
        <StateMark state={l.state} />
        <span className="text-xs text-ink-faint num">{formatDay(l.date)}</span>
        <div className="min-w-0">
          <p className="truncate text-sm font-medium">{l.counterparty || l.description}</p>
          <p className="truncate text-sm text-ink-faint">{m ? m.reason : 'Nothing matched yet'}</p>
        </div>
        <Money amount={l.amount} currency={l.currency} signed className="text-sm" />
      </Link>
    </li>
  )
}

function OpenInvoices({ v }: { v: ReconView }) {
  const now = useNow(60_000)
  const today = new Date(now).toISOString().slice(0, 10)
  const invoices = [...v.open_invoices].sort((a, b) => (a.due ?? '9').localeCompare(b.due ?? '9')).slice(0, 6)
  if (!invoices.length) return <p className="px-5 pb-4 text-sm text-ink-faint">Every invoice is paid</p>
  return (
    <ul className="border-t border-line">
      {invoices.map((i) => {
        const overdue = i.due != null && i.due < today
        return (
          <li key={i.id} className="flex items-center gap-3 border-b border-line px-5 py-3 last:border-b-0">
            <div className="min-w-0 flex-1">
              <p className="truncate text-sm font-medium">{i.vendor ?? 'Unknown vendor'}</p>
              <p className="text-xs text-ink-faint num">
                {i.number ?? 'No number'} ·{' '}
                <span className={cn(overdue && 'text-flag')}>
                  {i.due ? `${overdue ? 'overdue since' : 'due'} ${formatDay(i.due)}` : 'no due date'}
                </span>
              </p>
            </div>
            <Money amount={i.open_balance} currency={i.currency} className="text-sm" />
          </li>
        )
      })}
    </ul>
  )
}

function RecentDocuments() {
  const { data } = useDocuments()
  if (!data) return <Skeleton className="mx-5 mb-5 h-24" />
  if (!data.length)
    return (
      <EmptyState title="No documents yet">
        <Link to="/documents" className="text-accent">Upload some</Link> to get started.
      </EmptyState>
    )
  return (
    <ul className="border-t border-line">
      {data.slice(0, 5).map((d) => (
        <li key={d.id} className="flex items-center gap-3 border-b border-line px-5 py-3 last:border-b-0">
          <div className="min-w-0 flex-1">
            <p className="truncate text-sm font-medium">{d.vendor ?? d.filename}</p>
            <p className="truncate text-xs text-ink-faint">
              {d.status === 'extracted' ? `${label(DOC_TYPE_LABELS, d.doc_type)} · ` : ''}uploaded {relativeTime(d.created_at)}
            </p>
          </div>
          <DocStatusPill status={d.status} />
        </li>
      ))}
    </ul>
  )
}

export function OverviewPage() {
  const { data: v, isLoading } = useRecon()
  const empty = v && v.summary.lines === 0 && v.open_invoices.length === 0
  const accounts = v ? [...new Set(v.lines.map((l) => l.account))] : []

  return (
    <div className="space-y-8">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div>
          <h1 className="text-title font-medium">{(v && period(v.lines)) ?? 'Overview'}</h1>
          {v && !empty && (
            <p className="mt-1 text-sm text-ink-faint">
              {accounts.length > 1 ? 'Bank account and card' : accounts[0] === 'card' ? 'Card' : 'Bank account'} ·{' '}
              <span className="num">{v.summary.lines}</span> statement lines
            </p>
          )}
        </div>
        <div className="flex gap-2">
          <Button asChild><Link to="/documents"><Upload /> Upload</Link></Button>
          <Button asChild variant="primary"><Link to="/review">Review lines <ArrowRight /></Link></Button>
        </div>
      </div>

      {isLoading || !v ? (
        <Skeleton className="h-64 rounded-xl" />
      ) : empty ? (
        <Card>
          <EmptyState title="Start with a statement">
            Upload a bank or card statement and the invoices and receipts that go with it. Recon reads them, and the
            agent starts matching about a minute later.
            <div className="mt-5"><Button asChild variant="primary"><Link to="/documents"><Upload /> Upload documents</Link></Button></div>
          </EmptyState>
        </Card>
      ) : (
        <>
          <Position v={v} />
          <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_400px]">
            <div className="space-y-6">
              <Card>
                <CardHeader
                  title="Needs you"
                  description="Proposals waiting for a yes, and lines the agent couldn't place"
                  action={<Link to="/review" className="text-sm text-accent hover:text-accent-strong">All lines</Link>}
                />
                <NeedsAttention v={v} />
              </Card>
              <Card>
                <CardHeader title="Recent documents" action={<Link to="/documents" className="text-sm text-accent hover:text-accent-strong">All documents</Link>} />
                <RecentDocuments />
              </Card>
            </div>
            <div className="space-y-6">
              <AgentPanel run={v.last_run} nextRunAt={v.next_run_at} />
              <Card>
                <CardHeader title="Unpaid invoices" description="Soonest due first" />
                <OpenInvoices v={v} />
              </Card>
            </div>
          </div>
        </>
      )}
      {empty && (v.last_run || v.next_run_at) && <AgentPanel run={v.last_run} nextRunAt={v.next_run_at} />}
      {!v && !isLoading && <EmptyState title="Couldn't load your books">Try refreshing the page</EmptyState>}
    </div>
  )
}
