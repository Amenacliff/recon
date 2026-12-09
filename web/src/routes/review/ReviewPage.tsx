import { Check, Loader2, Search, X } from 'lucide-react'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { useSearchParams } from 'react-router'
import { useConfirm, useRecon, useReset } from '@/api/queries'
import type { Line } from '@/api/types'
import { AgentBar } from '@/components/AgentPanel'
import { DocumentSheet } from '@/components/DocumentSheet'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { EmptyState, Kbd, Segmented, Skeleton } from '@/components/ui/misc'
import { cn } from '@/lib/cn'
import { MatchDialog, RejectDialog } from './dialogs'
import { FlagsPanel } from './FlagsPanel'
import { LineDetail } from './LineDetail'
import { LineList } from './LineList'

type Filter = 'review' | 'all' | 'confirmed'

const proposedIds = (l: Line) => l.matches.filter((m) => m.status === 'proposed').map((m) => m.id)

function matchesSearch(l: Line, q: string) {
  if (!q) return true
  const hay = [l.counterparty, l.description, String(Math.abs(l.amount)), ...l.matches.flatMap((m) => [m.document?.vendor, m.document?.number])]
    .filter(Boolean)
    .join(' ')
    .toLowerCase()
  return q.toLowerCase().split(/\s+/).every((w) => hay.includes(w))
}

const typing = (e: KeyboardEvent) => {
  const t = e.target as HTMLElement | null
  return !!t && (t.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(t.tagName) || !!t.closest('[role=dialog]'))
}

export function ReviewPage() {
  const { data: v, isLoading } = useRecon()
  const [params, setParams] = useSearchParams()
  const tab = params.get('tab') === 'flags' ? 'flags' : 'lines'
  const [filter, setFilter] = useState<Filter>(() => (params.get('filter') === 'confirmed' ? 'confirmed' : 'review'))
  const [q, setQ] = useState('')
  const [pickedRaw, setPicked] = useState<Set<string>>(new Set())
  const [rejecting, setRejecting] = useState<Line | null>(null)
  const [matching, setMatching] = useState<Line | null>(null)
  const [docId, setDocId] = useState<string | null>(null)
  const confirm = useConfirm()
  const reset = useReset()

  const selectedId = params.get('line')
  const select = useCallback(
    (id: string | null) =>
      setParams(
        (p) => {
          const n = new URLSearchParams(p)
          if (id) n.set('line', id)
          else n.delete('line')
          n.delete('tab')
          return n
        },
        { replace: true },
      ),
    [setParams],
  )

  const visible = useMemo(() => {
    if (!v) return []
    return v.lines
      .filter((l) => (filter === 'all' ? true : filter === 'confirmed' ? l.state === 'confirmed' : l.state !== 'confirmed' || l.transaction_id === selectedId))
      .filter((l) => matchesSearch(l, q))
      .sort((a, b) => (a.account === b.account ? 0 : a.account === 'bank' ? -1 : 1))
  }, [v, filter, q, selectedId])

  const selected = v?.lines.find((l) => l.transaction_id === selectedId) ?? null
  // Only lines still waiting count as picked (one may have been confirmed
  // elsewhere, or re-proposed by the agent, since it was ticked).
  const picked = useMemo(
    () => new Set([...pickedRaw].filter((id) => v?.lines.find((l) => l.transaction_id === id)?.state === 'proposed')),
    [pickedRaw, v],
  )

  // Pick the first line to show when nothing (or something gone) is selected.
  useEffect(() => {
    if (tab === 'lines' && v && !selected && visible.length) select(visible[0]!.transaction_id)
  }, [tab, v, selected, visible, select])


  const confirmLines = useCallback(
    (lines: Line[]) => {
      const ids = lines.flatMap(proposedIds)
      if (!ids.length) return
      confirm.mutate({ matchIds: ids, lines: lines.length }, { onSuccess: () => setPicked(new Set()) })
    },
    [confirm],
  )

  const move = useCallback(
    (dir: 1 | -1) => {
      if (!visible.length) return
      const i = visible.findIndex((l) => l.transaction_id === selectedId)
      const next = visible[Math.min(visible.length - 1, Math.max(0, i + dir))]
      if (next) select(next.transaction_id)
    },
    [visible, selectedId, select],
  )

  useEffect(() => {
    if (tab !== 'lines') return
    const onKey = (e: KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey || typing(e) || docId) return
      const l = selected
      switch (e.key.toLowerCase()) {
        case 'j':
        case 'arrowdown':
          move(1)
          break
        case 'k':
        case 'arrowup':
          move(-1)
          break
        case 'c':
          if (l?.state === 'proposed') confirmLines([l])
          break
        case 'r':
          if (l?.state === 'proposed') setRejecting(l)
          break
        case 'm':
          if (l && l.state !== 'confirmed') setMatching(l)
          break
        case 'u':
          if (l && (l.state === 'confirmed' || l.rejected.length)) reset.mutate(l.transaction_id)
          break
        case 'x':
          if (l?.state === 'proposed')
            setPicked((p) => {
              const n = new Set(p)
              if (n.has(l.transaction_id)) n.delete(l.transaction_id)
              else n.add(l.transaction_id)
              return n
            })
          break
        default:
          return
      }
      e.preventDefault()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [tab, selected, move, confirmLines, reset, docId])

  if (isLoading || !v)
    return (
      <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.1fr)]">
        <Skeleton className="h-[70vh] rounded-xl" />
        <Skeleton className="h-[70vh] rounded-xl" />
      </div>
    )

  const proposedVisible = visible.filter((l) => l.state === 'proposed')
  const pickedLines = v.lines.filter((l) => picked.has(l.transaction_id))
  const counts = {
    review: v.summary.proposed + v.summary.unresolved,
    all: v.summary.lines,
    confirmed: v.summary.confirmed,
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-title font-medium">Review</h1>
          <p className="mt-1 flex flex-wrap items-center gap-x-4 gap-y-1 text-sm text-ink-faint">
            <span>
              {counts.review ? <><span className="num">{counts.review}</span> line{counts.review === 1 ? '' : 's'} waiting for you</> : 'Every line is confirmed'}
            </span>
            <span className="hidden items-center gap-1 md:flex">
              <Kbd>J</Kbd><Kbd>K</Kbd> move <span className="w-2" /> <Kbd>C</Kbd> confirm <span className="w-2" /> <Kbd>R</Kbd> reject <span className="w-2" /> <Kbd>X</Kbd> select
            </span>
          </p>
        </div>
        <Segmented
          value={tab}
          onChange={(t) => setParams(t === 'flags' ? { tab: 'flags' } : {}, { replace: true })}
          options={[
            { value: 'lines', label: 'Statement lines' },
            { value: 'flags', label: <>Flags {v.summary.open_flags > 0 && <span className="ml-1 text-xs text-flag num">{v.summary.open_flags}</span>}</> },
          ]}
        />
      </div>

      <AgentBar run={v.last_run} nextRunAt={v.next_run_at} />

      {tab === 'flags' ? (
        <Card className="overflow-hidden">
          <FlagsPanel flags={v.flags} openDocument={setDocId} />
        </Card>
      ) : v.lines.length === 0 ? (
        <Card>
          <EmptyState title="No statement lines yet">
            Upload a bank or card statement on the Documents page. Its lines show up here once Recon has read it.
          </EmptyState>
        </Card>
      ) : (
        <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.1fr)]">
          <Card className="flex max-h-[calc(100dvh-14rem)] min-h-[60vh] flex-col overflow-hidden">
            <div className="flex flex-wrap items-center gap-2 border-b border-line px-4 py-3">
              <Segmented
                value={filter}
                onChange={setFilter}
                options={[
                  { value: 'review', label: <>To review <span className="text-ink-faint num">{counts.review}</span></> },
                  { value: 'all', label: <>All <span className="text-ink-faint num">{counts.all}</span></> },
                  { value: 'confirmed', label: <>Confirmed <span className="text-ink-faint num">{counts.confirmed}</span></> },
                ]}
              />
              <div className="relative ml-auto w-44">
                <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-ink-faint" />
                <Input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search" className="h-8 pl-8" />
              </div>
            </div>
            {proposedVisible.length > 0 && (
              <div className={cn('flex h-11 items-center gap-3 border-b border-line px-4 text-sm', picked.size > 0 && 'bg-raised')}>
                {picked.size > 0 ? (
                  <>
                    <span className="font-medium num">{picked.size} selected</span>
                    <Button size="sm" variant="ok" onClick={() => confirmLines(pickedLines)} disabled={confirm.isPending}>
                      {confirm.isPending ? <Loader2 className="animate-spin" /> : <Check />} Confirm {picked.size}
                    </Button>
                    <Button size="sm" variant="ghost" onClick={() => setPicked(new Set())}><X /> Clear</Button>
                  </>
                ) : (
                  <button
                    className="text-ink-faint transition-colors hover:text-ink cursor-pointer"
                    onClick={() => setPicked(new Set(proposedVisible.map((l) => l.transaction_id)))}
                  >
                    Select all {proposedVisible.length} proposals
                  </button>
                )}
              </div>
            )}
            <div className="min-h-0 flex-1 overflow-y-auto">
              {visible.length ? (
                <LineList
                  lines={visible}
                  selectedId={selectedId}
                  onSelect={select}
                  picked={picked}
                  onPick={(id, on) =>
                    setPicked((p) => {
                      const n = new Set(p)
                      if (on) n.add(id)
                      else n.delete(id)
                      return n
                    })
                  }
                  agentRunning={v.last_run?.status === 'running'}
                />
              ) : (
                <EmptyState title={filter === 'review' && !q ? 'Every line is confirmed' : 'No lines match'} />
              )}
            </div>
          </Card>
          <Card className="max-h-[calc(100dvh-14rem)] min-h-[60vh] overflow-hidden">
            {selected ? (
              <LineDetail
                key={selected.transaction_id}
                line={selected}
                view={v}
                actions={{
                  confirm: () => confirmLines([selected]),
                  reject: () => setRejecting(selected),
                  match: () => setMatching(selected),
                  undo: () => reset.mutate(selected.transaction_id),
                  openDocument: setDocId,
                  selectLine: select,
                  busy: confirm.isPending || reset.isPending,
                }}
              />
            ) : (
              <EmptyState title="Pick a line" className="h-full" />
            )}
          </Card>
        </div>
      )}

      <RejectDialog line={rejecting} onClose={() => setRejecting(null)} />
      <MatchDialog line={matching} view={v} onClose={() => setMatching(null)} />
      <DocumentSheet id={docId} onClose={() => setDocId(null)} />
    </div>
  )
}
