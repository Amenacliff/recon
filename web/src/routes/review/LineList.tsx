import { useEffect, useRef } from 'react'
import type { Line } from '@/api/types'
import { Confidence, StateMark } from '@/components/chips'
import { Money } from '@/components/Money'
import { Checkbox } from '@/components/ui/checkbox'
import { cn } from '@/lib/cn'
import { formatDay } from '@/lib/format'
import { useLive } from '@/live/store'

export function LineList({
  lines,
  selectedId,
  onSelect,
  picked,
  onPick,
  agentRunning,
}: {
  lines: Line[]
  selectedId: string | null
  onSelect: (id: string) => void
  picked: Set<string>
  onPick: (id: string, on: boolean) => void
  agentRunning: boolean
}) {
  const landed = useLive((s) => s.landed)
  const focus = useLive((s) => s.focusLineId)
  const groups = (['bank', 'card'] as const)
    .map((account) => ({ account, lines: lines.filter((l) => l.account === account) }))
    .filter((g) => g.lines.length)

  return (
    <div>
      {groups.map((g) => (
        <section key={g.account}>
          <h3 className="sticky top-0 z-10 flex h-8 items-center gap-2 border-b border-line bg-canvas px-4 text-xs text-ink-faint">
            {g.account === 'bank' ? 'Bank account' : 'Card'}
            <span className="num">{g.lines.length}</span>
          </h3>
          <ul>
            {g.lines.map((l) => (
              <Row
                key={l.transaction_id}
                line={l}
                selected={l.transaction_id === selectedId}
                picked={picked.has(l.transaction_id)}
                onSelect={onSelect}
                onPick={onPick}
                landedAt={landed[l.transaction_id]}
                agentHere={agentRunning && focus === l.transaction_id}
              />
            ))}
          </ul>
        </section>
      ))}
    </div>
  )
}

function Row({
  line: l,
  selected,
  picked,
  onSelect,
  onPick,
  landedAt,
  agentHere,
}: {
  line: Line
  selected: boolean
  picked: boolean
  onSelect: (id: string) => void
  onPick: (id: string, on: boolean) => void
  landedAt?: number
  agentHere: boolean
}) {
  const ref = useRef<HTMLLIElement>(null)
  useEffect(() => {
    if (selected) ref.current?.scrollIntoView({ block: 'nearest' })
  }, [selected])
  const top = l.matches[0]
  const meta = top?.document ? [top.document.vendor, top.document.number].filter(Boolean).join(' · ') : l.description
  return (
    <li ref={ref} className={cn('relative border-b border-line last:border-b-0', selected && 'bg-raised')}>
      {selected && <span className="absolute inset-y-0 left-0 w-0.5 bg-accent" />}
      <div
        // Re-keying restarts the highlight each time a proposal lands.
        key={landedAt ?? 0}
        role="button"
        tabIndex={-1}
        onClick={() => onSelect(l.transaction_id)}
        className={cn(
          'grid cursor-pointer grid-cols-[16px_16px_48px_minmax(0,1fr)_auto] items-center gap-3 px-4 py-2.5 transition-colors',
          !selected && 'hover:bg-canvas',
          landedAt && 'animate-land',
        )}
      >
        <Checkbox
          checked={picked}
          onCheckedChange={(v) => onPick(l.transaction_id, v)}
          aria-label="Select line"
          className={cn(l.state !== 'proposed' && 'invisible')}
        />
        <StateMark state={l.state} />
        <span className="text-xs text-ink-faint num">{formatDay(l.date)}</span>
        <div className="min-w-0">
          <p className="flex items-center gap-2 text-sm font-medium">
            <span className="truncate">{l.counterparty || l.description}</span>
            {agentHere && <span className="size-1.5 shrink-0 rounded-full bg-accent animate-pulse-dot" title="The agent is looking at this" />}
          </p>
          <p className="truncate text-xs text-ink-faint">{meta}</p>
        </div>
        <div className="flex flex-col items-end">
          <Money amount={l.amount} currency={l.currency} signed className="text-sm" />
          <span className="h-4">{l.state === 'proposed' && top && <Confidence value={top.confidence} />}</span>
        </div>
      </div>
    </li>
  )
}
