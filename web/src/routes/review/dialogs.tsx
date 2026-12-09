import { Loader2, Plus, Trash2 } from 'lucide-react'
import { useMemo, useState } from 'react'
import { ApiError } from '@/api/client'
import { useDocuments, useManualMatch, useReject } from '@/api/queries'
import { DOC_KINDS, NO_DOC_KINDS, type Line, type MatchKind, type ReconView } from '@/api/types'
import { Money } from '@/components/Money'
import { Button } from '@/components/ui/button'
import { Dialog } from '@/components/ui/dialog'
import { Field, Input, Select, Textarea } from '@/components/ui/input'
import { cn } from '@/lib/cn'
import { formatDay, KIND_LABELS } from '@/lib/format'
import { formatMoney, SCALE } from '@/lib/money'
import { checkDraft, needsDocuments, toManualMatch, transferCandidates, type Draft, type Payable } from './match-logic'

export function RejectDialog({ line, onClose }: { line: Line | null; onClose: () => void }) {
  const [note, setNote] = useState('')
  const reject = useReject()
  const submit = () =>
    line &&
    reject.mutate(
      { lineId: line.transaction_id, note },
      {
        onSuccess: () => {
          setNote('')
          onClose()
        },
      },
    )
  return (
    <Dialog
      open={!!line}
      onOpenChange={(o) => !o && onClose()}
      title="Reject the agent's proposal"
      description="Tell the agent what's wrong. It reads your note on its next run, about a minute from now, and won't propose the same thing again."
      footer={
        <>
          <Button onClick={onClose}>Cancel</Button>
          <Button variant="danger" onClick={submit} disabled={reject.isPending}>
            {reject.isPending && <Loader2 className="animate-spin" />} Reject
          </Button>
        </>
      }
    >
      <Field label="Note for the agent (optional)" hint="For example: “This is the March invoice, not February's.”">
        <Textarea
          autoFocus
          value={note}
          maxLength={2000}
          onChange={(e) => setNote(e.target.value)}
          onKeyDown={(e) => e.key === 'Enter' && (e.metaKey || e.ctrlKey) && submit()}
        />
      </Field>
    </Dialog>
  )
}

const emptyDraft = (): Draft => ({ kind: '', rows: [{ documentId: '', amount: '' }], relatedId: '', note: '' })

export function MatchDialog({ line, view, onClose }: { line: Line | null; view: ReconView; onClose: () => void }) {
  return (
    <Dialog
      open={!!line}
      onOpenChange={(o) => !o && onClose()}
      title="Match by hand"
      description={
        line && (
          <span className="num">
            {formatDay(line.date)} · {line.counterparty || line.description} ·{' '}
            {formatMoney(line.amount, line.currency, { signed: true })}
          </span>
        )
      }
      className="w-[min(640px,calc(100vw-2rem))]"
    >
      {line && <MatchForm key={line.transaction_id} line={line} view={view} onDone={onClose} />}
    </Dialog>
  )
}

function MatchForm({ line, view, onDone }: { line: Line; view: ReconView; onDone: () => void }) {
  const [d, setD] = useState<Draft>(emptyDraft)
  const [serverError, setServerError] = useState<string | null>(null)
  const [tried, setTried] = useState(false)
  const match = useManualMatch()
  const { data: documents } = useDocuments()

  const payables = useMemo(() => {
    const m = new Map<string, Payable>()
    for (const i of view.open_invoices)
      m.set(i.id, {
        id: i.id,
        label: [i.vendor, i.number].filter(Boolean).join(' ') || 'Invoice',
        currency: i.currency,
        openBalance: i.open_balance,
      })
    for (const doc of documents ?? [])
      if (doc.doc_type === 'receipt' && doc.status === 'extracted' && !m.has(doc.id))
        m.set(doc.id, { id: doc.id, label: `Receipt · ${doc.vendor ?? doc.filename}`, currency: doc.currency, openBalance: null })
    return m
  }, [view.open_invoices, documents])

  const check = checkDraft(d, line, payables)
  const partners = transferCandidates(line, view.lines)
  const set = (patch: Partial<Draft>) => {
    setD((x) => ({ ...x, ...patch }))
    setServerError(null)
  }
  const setRow = (i: number, patch: Partial<Draft['rows'][number]>) =>
    set({ rows: d.rows.map((r, j) => (j === i ? { ...r, ...patch } : r)) })

  const submit = () => {
    setTried(true)
    if (!check.ok) return
    match.mutate(
      { lineId: line.transaction_id, match: toManualMatch(d) },
      {
        onSuccess: onDone,
        onError: (e) => setServerError(e instanceof ApiError && e.code === 'invalid_request' ? e.message : null),
      },
    )
  }

  const kinds = line.amount < 0 ? [...DOC_KINDS, ...NO_DOC_KINDS] : NO_DOC_KINDS
  return (
    <form
      className="space-y-4"
      onSubmit={(e) => {
        e.preventDefault()
        submit()
      }}
    >
      <Field label="What is this line?">
        <div className="flex flex-wrap gap-1.5">
          {kinds.map((k) => (
            <button
              type="button"
              key={k}
              onClick={() => set({ kind: k as MatchKind })}
              className={cn(
                'h-8 rounded-md border px-3 text-sm transition-colors cursor-pointer',
                d.kind === k ? 'border-accent bg-accent-soft font-medium text-accent-strong' : 'border-line text-ink-soft hover:border-ink/20',
              )}
            >
              {KIND_LABELS[k]}
            </button>
          ))}
        </div>
      </Field>

      {needsDocuments(d.kind) && (
        <Field label="What it pays">
          <div className="space-y-2">
            {d.rows.map((r, i) => {
              const p = payables.get(r.documentId)
              return (
                <div key={i} className="flex gap-2">
                  <Select value={r.documentId} onChange={(e) => setRow(i, { documentId: e.target.value })} className="flex-1" aria-label="Document">
                    <option value="">Choose an invoice or receipt…</option>
                    {[...payables.values()].map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.label}
                        {p.openBalance !== null ? ` — ${formatMoney(p.openBalance, p.currency)} owing` : ''}
                      </option>
                    ))}
                  </Select>
                  <Input
                    inputMode="decimal"
                    placeholder={p?.openBalance != null ? String(p.openBalance) : '0.00'}
                    value={r.amount}
                    onChange={(e) => setRow(i, { amount: e.target.value })}
                    className="w-32 text-right num"
                    aria-label="Amount"
                  />
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    aria-label="Remove"
                    disabled={d.rows.length === 1}
                    onClick={() => set({ rows: d.rows.filter((_, j) => j !== i) })}
                  >
                    <Trash2 />
                  </Button>
                </div>
              )
            })}
            <div className="flex items-center justify-between">
              <Button type="button" variant="ghost" size="sm" onClick={() => set({ rows: [...d.rows, { documentId: '', amount: '' }] })}>
                <Plus /> Another document
              </Button>
              {!check.foreign && (
                <span className={cn('text-sm num', check.remainingUnits === 0 ? 'text-ok' : 'text-ink-soft')}>
                  {check.remainingUnits === 0 ? 'Balances ✓' : <>Left to allocate <Money amount={check.remainingUnits / SCALE} currency={line.currency} /></>}
                </span>
              )}
            </div>
          </div>
        </Field>
      )}

      {d.kind === 'transfer' && (
        <Field label="The matching line on your other account">
          <Select value={d.relatedId} onChange={(e) => set({ relatedId: e.target.value })}>
            <option value="">Choose a line…</option>
            {partners.map((l) => (
              <option key={l.transaction_id} value={l.transaction_id}>
                {formatDay(l.date)} · {l.counterparty || l.description} · {formatMoney(l.amount, l.currency, { signed: true })}
              </option>
            ))}
          </Select>
        </Field>
      )}

      <Field label="Note (optional)">
        <Input value={d.note} onChange={(e) => set({ note: e.target.value })} placeholder="Why, for whoever looks next" />
      </Field>

      {(tried && check.errors.length > 0) || serverError ? (
        <ul role="alert" className="space-y-1 rounded-lg bg-flag-soft px-3 py-2 text-sm text-flag">
          {serverError ? <li>{serverError}</li> : check.errors.map((e) => <li key={e}>{e}</li>)}
        </ul>
      ) : null}

      <div className="flex justify-end gap-2 border-t border-line pt-4">
        <Button type="button" onClick={onDone}>Cancel</Button>
        <Button variant="primary" disabled={match.isPending}>
          {match.isPending && <Loader2 className="animate-spin" />} Save match
        </Button>
      </div>
    </form>
  )
}
