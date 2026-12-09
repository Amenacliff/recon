import { AlertTriangle, Loader2 } from 'lucide-react'
import type { DocStatus, LineState } from '@/api/types'
import { cn } from '@/lib/cn'

/** The bookkeeper's tick: Recon's one signature mark. It appears in the logo,
    beside confirmed lines and on confirmed parts of the statement strip. */
export function Tick({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 16 16" className={cn('size-4 shrink-0', className)} aria-hidden>
      <path
        d="M2.6 8.9c1.1.7 2.2 1.9 3.1 3.4C7.6 8.4 10.3 4.9 13.6 2.8"
        fill="none"
        stroke="currentColor"
        strokeWidth="1.8"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  )
}

/** A line's state as a small mark in its own column. */
export function StateMark({ state, className }: { state: LineState; className?: string }) {
  if (state === 'confirmed') return <Tick className={cn('text-accent', className)} />
  return (
    <span className={cn('grid size-4 shrink-0 place-items-center', className)} aria-hidden>
      {state === 'proposed' ? (
        <span className="size-2 rounded-full border-[1.5px] border-wait" />
      ) : (
        <span className="h-px w-2 bg-ink/30" />
      )}
    </span>
  )
}

const STATE_WORDS: Record<LineState, string> = { confirmed: 'Confirmed', proposed: 'To review', unresolved: 'Unmatched' }

/** The state as a mark and a word, for headers. */
export function StateChip({ state }: { state: LineState }) {
  return (
    <span
      className={cn(
        'inline-flex items-center gap-1.5 text-xs',
        state === 'confirmed' ? 'text-accent' : state === 'proposed' ? 'text-wait-ink' : 'text-ink-faint',
      )}
    >
      <StateMark state={state} />
      {STATE_WORDS[state]}
    </span>
  )
}

export function DocStatusPill({ status }: { status: DocStatus }) {
  switch (status) {
    case 'extracted':
      return <span className="text-xs text-ink-faint">Read</span>
    case 'extracting':
      return (
        <span className="inline-flex items-center gap-1.5 text-xs text-accent">
          <Loader2 className="size-3 animate-spin" /> Reading
        </span>
      )
    case 'uploaded':
      return <span className="text-xs text-ink-faint">Queued</span>
    case 'failed':
      return <span className="text-xs text-flag">Couldn't read</span>
  }
}

/** The agent's confidence, as a quiet figure. */
export function Confidence({ value }: { value: number | null }) {
  if (value == null) return null
  const pct = Math.round(value * 100)
  return (
    <span className={cn('text-xs num', pct < 70 ? 'text-wait-ink' : 'text-ink-faint')} title={`Agent confidence ${pct}%`}>
      {pct}%
    </span>
  )
}

export function FlagIcon({ className }: { className?: string }) {
  return <AlertTriangle className={cn('size-4 text-flag', className)} />
}
