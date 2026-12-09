import { AlertTriangle, Loader2, RotateCcw } from 'lucide-react'
import { useState } from 'react'
import { useDismissFlag, useReopenFlag } from '@/api/queries'
import type { Flag } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Dialog } from '@/components/ui/dialog'
import { Field, Textarea } from '@/components/ui/input'
import { EmptyState } from '@/components/ui/misc'
import { cn } from '@/lib/cn'
import { FLAG_LABELS, label } from '@/lib/format'

export function FlagsPanel({ flags, openDocument }: { flags: Flag[]; openDocument: (id: string) => void }) {
  const [dismissing, setDismissing] = useState<Flag | null>(null)
  const [note, setNote] = useState('')
  const dismiss = useDismissFlag()
  const reopen = useReopenFlag()
  const open = flags.filter((f) => f.status === 'open')
  const dismissed = flags.filter((f) => f.status === 'dismissed')

  if (!flags.length)
    return (
      <EmptyState title="No flags">
        When the agent spots something odd — a duplicate, a total that doesn't add up, instructions hidden in a
        document — it shows up here.
      </EmptyState>
    )

  const item = (f: Flag) => (
    <li key={f.id} className={cn('flex gap-4 px-6 py-4', f.status === 'dismissed' && 'opacity-60')}>
      <AlertTriangle className={cn('mt-1 size-4 shrink-0', f.status === 'open' ? 'text-flag' : 'text-ink-faint')} />
      <div className="min-w-0 flex-1">
        <p className="font-medium">{label(FLAG_LABELS, f.kind)}</p>
        <p className="mt-0.5 text-sm leading-relaxed text-ink-soft">{f.detail}</p>
        {f.note && <p className="mt-1 text-sm text-ink-faint">Your note: “{f.note}”</p>}
        <div className="mt-2 flex gap-3 text-sm">
          <button className="text-accent hover:text-accent-strong cursor-pointer" onClick={() => openDocument(f.document_id)}>Open document</button>
          {f.related_document_id && (
            <button className="text-accent hover:text-accent-strong cursor-pointer" onClick={() => openDocument(f.related_document_id!)}>
              Open the related one
            </button>
          )}
        </div>
      </div>
      <div className="shrink-0">
        {f.status === 'open' ? (
          <Button size="sm" onClick={() => (setDismissing(f), setNote(''))}>Dismiss</Button>
        ) : (
          <Button size="sm" variant="ghost" onClick={() => reopen.mutate(f.id)} disabled={reopen.isPending}><RotateCcw /> Reopen</Button>
        )}
      </div>
    </li>
  )

  return (
    <>
      <ul className="divide-y divide-line">{open.map(item)}</ul>
      {dismissed.length > 0 && (
        <>
          <p className="border-y border-line bg-canvas px-6 py-2 text-xs text-ink-faint">Dismissed</p>
          <ul className="divide-y divide-line">{dismissed.map(item)}</ul>
        </>
      )}
      <Dialog
        open={!!dismissing}
        onOpenChange={(o) => !o && setDismissing(null)}
        title="Dismiss this flag"
        description="The agent won't raise it again for this document."
        footer={
          <>
            <Button onClick={() => setDismissing(null)}>Cancel</Button>
            <Button
              variant="primary"
              disabled={dismiss.isPending}
              onClick={() => dismissing && dismiss.mutate({ flagId: dismissing.id, note }, { onSuccess: () => setDismissing(null) })}
            >
              {dismiss.isPending && <Loader2 className="animate-spin" />} Dismiss
            </Button>
          </>
        }
      >
        <Field label="Why (optional)">
          <Textarea autoFocus value={note} maxLength={2000} onChange={(e) => setNote(e.target.value)} placeholder="For example: “The tip was agreed with the client.”" />
        </Field>
      </Dialog>
    </>
  )
}
