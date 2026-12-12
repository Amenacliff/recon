import { ArrowUp, Loader2 } from 'lucide-react'
import { useMemo, useRef, useState } from 'react'
import { type AskEvent, type Citation, type DocCitation, type QueryCitation, streamAsk } from '@/api/ask'
import { ApiError } from '@/api/client'
import { useDocuments, useRecon } from '@/api/queries'
import { DocumentSheet } from '@/components/DocumentSheet'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/cn'
import { boldRuns, numbered, type Piece, splitCitations } from '@/lib/citations'

type Turn = {
  id: number
  question: string
  steps: { at: number; summary: string }[]
  answer?: Extract<AskEvent, { type: 'answer' }>
  error?: string
}

const clock = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit', second: '2-digit' })

/** Example questions built from what the user actually has. */
function useExamples(): string[] {
  const { data: recon } = useRecon()
  const { data: docs } = useDocuments()
  return useMemo(() => {
    const out: string[] = []
    const owed = [...(recon?.open_invoices ?? [])].sort((a, b) => (b.open_balance ?? 0) - (a.open_balance ?? 0))[0]
    if (owed?.vendor) out.push(`How much do we still owe ${owed.vendor}?`)
    out.push('How much money went out of the bank account last month?')
    const inv = docs?.find((d) => d.doc_type === 'invoice' && d.vendor && d.reference_no)
    if (inv) out.push(`What's on ${inv.vendor} invoice ${inv.reference_no}?`)
    out.push('Which bills are due in the next 30 days?')
    return out.slice(0, 4)
  }, [recon, docs])
}

export function AskPage() {
  const [question, setQuestion] = useState('')
  const [turns, setTurns] = useState<Turn[]>([])
  const [busy, setBusy] = useState(false)
  const [openDoc, setOpenDoc] = useState<string | null>(null)
  const nextId = useRef(1)
  const examples = useExamples()

  const update = (id: number, f: (t: Turn) => Turn) => setTurns((ts) => ts.map((t) => (t.id === id ? f(t) : t)))

  async function ask(q: string) {
    const text = q.trim()
    if (!text || busy) return
    const id = nextId.current++
    setTurns((ts) => [{ id, question: text, steps: [] }, ...ts])
    setQuestion('')
    setBusy(true)
    try {
      await streamAsk(text, (e) => {
        if (e.type === 'step') update(id, (t) => ({ ...t, steps: [...t.steps, { at: Date.now(), summary: e.summary }] }))
        else if (e.type === 'answer') update(id, (t) => ({ ...t, answer: e }))
        else update(id, (t) => ({ ...t, error: e.message }))
      })
    } catch (err) {
      const message = err instanceof ApiError ? err.message : "Couldn't reach Recon. Try again."
      update(id, (t) => ({ ...t, error: message }))
    } finally {
      update(id, (t) => (t.answer || t.error ? t : { ...t, error: 'The answer was cut off. Try again.' }))
      setBusy(false)
    }
  }

  return (
    <div className="mx-auto max-w-[880px] py-10">
      <h1 className="text-title font-medium">Ask your books</h1>
      <p className="mt-1 text-sm text-ink-soft">
        Answers come from your documents and statements, with the sources they used.
      </p>

      <form
        className="mt-6 flex items-center gap-2 rounded-xl border border-line bg-surface p-2 focus-within:border-ink/25"
        onSubmit={(e) => {
          e.preventDefault()
          void ask(question)
        }}
      >
        <input
          autoFocus
          value={question}
          onChange={(e) => setQuestion(e.target.value)}
          maxLength={1000}
          placeholder="Ask about a bill, a vendor, or a total"
          aria-label="Your question"
          className="h-9 min-w-0 flex-1 bg-transparent px-2 text-base outline-none placeholder:text-ink-faint"
        />
        <Button type="submit" size="sm" disabled={!question.trim() || busy} aria-label="Ask">
          {busy ? <Loader2 className="size-4 animate-spin" /> : <ArrowUp className="size-4" />}
          Ask
        </Button>
      </form>

      {turns.length === 0 && (
        <ul className="mt-4 flex flex-wrap gap-2">
          {examples.map((q) => (
            <li key={q}>
              <button
                type="button"
                onClick={() => void ask(q)}
                className="rounded-md border border-line bg-surface px-3 py-1.5 text-sm text-ink-soft transition-colors hover:border-ink/20 hover:text-ink"
              >
                {q}
              </button>
            </li>
          ))}
        </ul>
      )}

      <div className="mt-8 space-y-6">
        {turns.map((t) => (
          <TurnView key={t.id} turn={t} onOpenDoc={setOpenDoc} />
        ))}
      </div>

      <DocumentSheet id={openDoc} onClose={() => setOpenDoc(null)} />
    </div>
  )
}

function TurnView({ turn, onOpenDoc }: { turn: Turn; onOpenDoc: (id: string) => void }) {
  const [showWork, setShowWork] = useState(false)
  const a = turn.answer
  const cites = a ? numbered(a.text, a.citations) : []
  const docs = cites.filter((c): c is DocCitation & { n: number } => c.kind === 'document')
  const queries = cites.filter((c): c is QueryCitation & { n: number } => c.kind === 'query')
  const pending = !a && !turn.error

  return (
    <article className="rounded-xl border border-line bg-surface">
      <header className="px-5 pt-4">
        <p className="text-base font-medium">{turn.question}</p>
      </header>

      {(pending || (turn.steps.length > 0 && showWork)) && (
        <ol className="mx-5 mt-3 border-t border-line">
          {turn.steps.map((s, i) => (
            <li key={i} className="grid grid-cols-[64px_1fr] gap-3 border-t border-dashed border-line py-1.5 first:border-t-0 animate-slide-in">
              <span className="num text-xs text-ink-faint">{clock.format(s.at)}</span>
              <span className="text-sm text-ink-soft">{s.summary}</span>
            </li>
          ))}
          {pending && (
            <li className="flex items-center gap-2 py-2 text-sm text-ink-faint">
              <span className="size-1.5 rounded-full bg-accent animate-pulse-dot" />
              {turn.steps.length ? 'Working on it' : 'Reading your question'}
            </li>
          )}
        </ol>
      )}

      {turn.error && <p className="px-5 py-4 text-sm text-flag">{turn.error}</p>}

      {a && (
        <>
          <p className="px-5 py-4 text-base leading-7 text-ink">
            <AnswerText text={a.text} citations={a.citations} onOpenDoc={onOpenDoc} onShowWork={() => setShowWork(true)} />
          </p>

          {docs.length > 0 && (
            <ul className="border-t border-line px-5 py-2">
              {docs.map((d) => (
                <li key={d.ref}>
                  <button
                    type="button"
                    onClick={() => onOpenDoc(d.document_id)}
                    className="grid w-full grid-cols-[20px_1fr] gap-3 rounded-md py-2 text-left hover:bg-canvas"
                  >
                    <CiteMark n={d.n} />
                    <span className="min-w-0">
                      <span className="block truncate text-sm text-ink">
                        {[d.vendor, d.number].filter(Boolean).join(' · ') || d.filename}
                      </span>
                      <span className="block truncate text-xs text-ink-faint">
                        {d.filename} · {firstLine(d.content)}
                      </span>
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}

          {queries.length > 0 && (
            <div className="border-t border-line px-5 py-3">
              <button type="button" onClick={() => setShowWork((v) => !v)} className="text-sm text-ink-soft hover:text-ink">
                {showWork ? 'Hide how I got this' : 'How I got this'}
              </button>
              {showWork && queries.map((q) => <QueryView key={q.ref} q={q} />)}
            </div>
          )}

          <footer className="num flex gap-4 border-t border-line px-5 py-2.5 text-xs text-ink-faint">
            <span>{a.usage.calls} model calls</span>
            <span>{(a.usage.latency_ms / 1000).toFixed(1)}s</span>
            {a.usage.cost_usd && <span className="ml-auto">${Number(a.usage.cost_usd).toFixed(4)}</span>}
          </footer>
        </>
      )}
    </article>
  )
}

function AnswerText({
  text,
  citations,
  onOpenDoc,
  onShowWork,
}: {
  text: string
  citations: Citation[]
  onOpenDoc: (id: string) => void
  onShowWork: () => void
}) {
  const byRef = new Map(citations.map((c) => [c.ref, c]))
  const pieces = withBold(splitCitations(text, [...byRef.keys()]))
  return (
    <>
      {pieces.map((p, i) => {
        if ('runs' in p)
          return (
            <span key={i}>
              {p.runs.map((run, j) =>
                run.bold ? (
                  <strong key={j} className="font-medium">
                    {run.text}
                  </strong>
                ) : (
                  run.text
                ),
              )}
            </span>
          )
        const c = byRef.get(p.ref)!
        return (
          <button
            key={i}
            type="button"
            title={c.kind === 'document' ? c.filename : 'From your books (SQL)'}
            onClick={() => (c.kind === 'document' ? onOpenDoc(c.document_id) : onShowWork())}
            className="mx-0.5 align-[1px]"
          >
            <CiteMark n={p.n} />
          </button>
        )
      })}
    </>
  )
}

/** Text pieces become bold runs; a run can continue past a citation mark. */
function withBold(pieces: Piece[]) {
  let bold = false
  return pieces.map((p) => {
    if (!('text' in p)) return p
    const r = boldRuns(p.text, bold)
    bold = r.bold
    return { runs: r.runs }
  })
}

function CiteMark({ n }: { n: number }) {
  return (
    <span className="num inline-grid h-[18px] min-w-[18px] place-items-center rounded-[4px] border border-line bg-raised px-1 text-xs text-ink-soft">
      {n}
    </span>
  )
}

function QueryView({ q }: { q: QueryCitation & { n: number } }) {
  const shown = q.rows.slice(0, 10)
  return (
    <div className="mt-3">
      <div className="flex items-center gap-2 text-xs text-ink-faint">
        <CiteMark n={q.n} />
        <span>
          {q.row_count} row{q.row_count === 1 ? '' : 's'}
          {q.truncated && ' (first 200)'}
        </span>
      </div>
      <pre className="num mt-2 overflow-x-auto rounded-lg bg-canvas p-3 text-xs leading-5 whitespace-pre-wrap text-ink-soft">{q.sql}</pre>
      {shown.length > 0 && (
        <div className="mt-2 overflow-x-auto">
          <table className="w-full text-xs">
            <thead>
              <tr className="text-left text-ink-faint">
                {q.columns.map((c) => (
                  <th key={c} className="border-b border-line px-2 py-1.5 font-normal">
                    {c}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {shown.map((r, i) => (
                <tr key={i}>
                  {r.map((v, j) => (
                    <td key={j} className={cn('border-b border-line px-2 py-1.5 text-ink-soft', typeof v !== 'string' || /^-?\d/.test(v) ? 'num' : '')}>
                      {v === null ? '—' : String(v)}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
          {q.rows.length > shown.length && <p className="mt-1 text-xs text-ink-faint">and {q.rows.length - shown.length} more</p>}
        </div>
      )}
    </div>
  )
}

function firstLine(s: string) {
  const lines = s.split('\n')
  return (lines[1] ?? lines[0]).replace(/^- /, '')
}
