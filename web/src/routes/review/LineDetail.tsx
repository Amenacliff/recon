import { ArrowLeftRight, Check, CornerDownRight, FileText, Hand, RotateCcw, Undo2, X } from 'lucide-react'
import type { Line, Match, ReconView } from '@/api/types'
import { Confidence, StateChip } from '@/components/chips'
import { Money } from '@/components/Money'
import { Button } from '@/components/ui/button'
import { Kbd } from '@/components/ui/misc'
import { DOC_TYPE_LABELS, formatDay, KIND_LABELS, label } from '@/lib/format'

type Actions = {
  confirm: () => void
  reject: () => void
  match: () => void
  undo: () => void
  openDocument: (id: string) => void
  selectLine: (id: string) => void
  busy: boolean
}

export function LineDetail({ line, view, actions }: { line: Line; view: ReconView; actions: Actions }) {
  const byId = new Map(view.lines.map((l) => [l.transaction_id, l]))
  const docName = (id: string | null) => {
    if (!id) return null
    for (const l of view.lines) for (const m of l.matches) if (m.document?.id === id) return [m.document.vendor, m.document.number].filter(Boolean).join(' ')
    const inv = view.open_invoices.find((i) => i.id === id)
    return inv ? [inv.vendor, inv.number].filter(Boolean).join(' ') : 'an invoice'
  }
  const top = line.matches[0]
  const confirmed = line.state === 'confirmed'
  const manual = line.matches.some((m) => m.method === 'manual')

  return (
    <div className="flex h-full flex-col">
      <div className="border-b border-line px-6 py-5">
        <div className="flex items-start justify-between gap-4">
          <div className="min-w-0">
            <p className="text-xs text-ink-faint">
              <span className="num">{formatDay(line.date, true)}</span> · {line.account === 'bank' ? 'Bank account' : 'Card'}
            </p>
            <h2 className="mt-1 truncate text-lg font-medium">{line.counterparty || line.description}</h2>
            {line.counterparty && line.description && line.description !== line.counterparty && (
              <p className="truncate text-sm text-ink-faint">{line.description}</p>
            )}
          </div>
          <div className="text-right">
            <Money amount={line.amount} currency={line.currency} signed className="text-2xl font-medium" />
            <div className="mt-1 flex justify-end"><StateChip state={line.state} /></div>
          </div>
        </div>
        <button onClick={() => actions.openDocument(line.statement_document_id)} className="mt-3 text-sm text-accent hover:text-accent-strong cursor-pointer">
          View on the statement
        </button>
      </div>

      <div className="min-h-0 flex-1 space-y-5 overflow-y-auto px-6 py-5">
        {line.matches.length === 0 ? (
          <div className="rounded-lg border border-dashed border-ink/15 px-5 py-6 text-center">
            <p className="font-medium">Nothing matched yet</p>
            <p className="mt-1 text-sm text-ink-soft">
              The agent hasn't placed this line. Match it by hand, or wait for its next run.
            </p>
          </div>
        ) : (
          <section>
            <div className="mb-2 flex items-center justify-between">
              <h3 className="text-xs text-ink-faint">
                {manual ? 'Matched by you' : confirmed ? 'Proposed by the agent, confirmed by you' : 'Proposed by the agent'}
              </h3>
              {!confirmed && top && <Confidence value={top.confidence} />}
            </div>
            <div className="rounded-xl border border-line">
              <div className="flex items-baseline gap-2 px-4 pt-4">
                <p className="text-base font-medium">{KIND_LABELS[top!.kind] ?? top!.kind}</p>
                {line.matches.length > 1 && <span className="text-xs text-ink-faint num">{line.matches.length} parts</span>}
              </div>
              {top!.reason && <p className="px-4 pt-1 pb-3 text-sm text-ink-soft">{top!.reason}</p>}
              <ul className="space-y-2 px-4 pb-4 empty:hidden">
                {line.matches.map((m) => (
                  <MatchPart key={m.id} m={m} line={line} byId={byId} docName={docName} actions={actions} />
                ))}
              </ul>
              {top!.note && <p className="border-t border-line px-4 py-2.5 text-sm text-ink-soft">Note: {top!.note}</p>}
            </div>
          </section>
        )}

        {line.rejected.length > 0 && (
          <section>
            <h3 className="mb-2 text-xs text-ink-faint">You turned down</h3>
            <ul className="space-y-2">
              {line.rejected.map((m) => (
                <li key={m.id} className="rounded-lg bg-raised px-3 py-2 text-sm">
                  <span className="text-ink-soft line-through decoration-ink/30">
                    {KIND_LABELS[m.kind] ?? m.kind}
                    {m.document && ` — ${[m.document.vendor, m.document.number].filter(Boolean).join(' ')}`}
                  </span>
                  {m.note && <p className="mt-0.5 text-ink-soft">“{m.note}”</p>}
                </li>
              ))}
            </ul>
          </section>
        )}
      </div>

      <div className="flex flex-wrap items-center gap-2 border-t border-line px-6 py-3">
        {line.state === 'proposed' && (
          <>
            <Button variant="primary" onClick={actions.confirm} disabled={actions.busy}><Check /> Confirm <Kbd>C</Kbd></Button>
            <Button variant="danger" onClick={actions.reject} disabled={actions.busy}><X /> Reject <Kbd>R</Kbd></Button>
          </>
        )}
        {!confirmed && <Button onClick={actions.match} disabled={actions.busy}><Hand /> Match by hand <Kbd>M</Kbd></Button>}
        {(confirmed || line.rejected.length > 0) && (
          <Button variant="ghost" onClick={actions.undo} disabled={actions.busy} className="ml-auto">
            {confirmed ? <Undo2 /> : <RotateCcw />} {confirmed ? 'Undo' : 'Clear rejections'} <Kbd>U</Kbd>
          </Button>
        )}
      </div>
    </div>
  )
}

function MatchPart({
  m,
  line,
  byId,
  docName,
  actions,
}: {
  m: Match
  line: Line
  byId: Map<string, Line>
  docName: (id: string | null) => string | null
  actions: Actions
}) {
  if (m.kind === 'transfer' && m.related_transaction_id) {
    const other = byId.get(m.related_transaction_id)
    return (
      <li>
        <button
          onClick={() => other && actions.selectLine(other.transaction_id)}
          className="flex w-full items-center gap-3 rounded-lg border border-line px-3 py-2.5 text-left hover:bg-raised cursor-pointer"
        >
          <ArrowLeftRight className="size-4 text-ink-faint" />
          <div className="min-w-0 flex-1">
            <p className="truncate text-sm font-medium">{other ? other.counterparty || other.description : 'The other side'}</p>
            <p className="text-xs text-ink-faint">{other ? `${other.account === 'bank' ? 'Bank account' : 'Card'} · ${formatDay(other.date)}` : ''}</p>
          </div>
          {other && <Money amount={other.amount} currency={other.currency} signed className="text-sm" />}
        </button>
      </li>
    )
  }
  if (!m.document) return null
  const d = m.document
  return (
    <li>
      <button
        onClick={() => actions.openDocument(d.id)}
        className="flex w-full items-center gap-3 rounded-lg border border-line px-3 py-2.5 text-left hover:bg-raised cursor-pointer"
      >
        {m.kind === 'credit_applied' ? <CornerDownRight className="size-4 text-ink-faint" /> : <FileText className="size-4 text-ink-faint" />}
        <div className="min-w-0 flex-1">
          <p className="truncate text-sm font-medium">
            {label(DOC_TYPE_LABELS, d.type)} {d.number ?? ''} {d.vendor ? `· ${d.vendor}` : ''}
          </p>
          <p className="truncate text-xs text-ink-faint">
            {m.kind === 'credit_applied'
              ? `Reduces ${docName(m.applies_to_document_id)}`
              : `${formatDay(d.date, true)} · total ${d.total != null ? '' : '—'}`}
            {m.kind !== 'credit_applied' && d.total != null && <Money amount={d.total} currency={d.currency} />}
          </p>
        </div>
        <div className="text-right">
          <Money amount={m.amount} currency={d.currency ?? line.currency} className="text-sm font-medium" />
          <p className="text-xs text-ink-faint">{m.kind === 'credit_applied' ? 'credit' : 'allocated'}</p>
        </div>
      </button>
    </li>
  )
}
