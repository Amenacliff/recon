import { useQuery } from '@tanstack/react-query'
import { Check, ExternalLink, FileWarning, X } from 'lucide-react'
import { api } from '@/api/client'
import { useDocument } from '@/api/queries'
import type { DocumentDetail } from '@/api/types'
import { DocStatusPill } from '@/components/chips'
import { Money } from '@/components/Money'
import { Button } from '@/components/ui/button'
import { Sheet } from '@/components/ui/dialog'
import { Skeleton } from '@/components/ui/misc'
import { DOC_TYPE_LABELS, formatBytes, formatDay, label } from '@/lib/format'

type Check = { name: string; passed: boolean; detail?: string }

function Preview({ doc }: { doc: DocumentDetail }) {
  const file = useQuery({
    queryKey: ['document-file', doc.id],
    queryFn: () => api.documentFile(doc.id),
    staleTime: 4 * 60_000, // links last 5 minutes
  })
  if (file.isLoading) return <Skeleton className="h-full min-h-[480px] rounded-xl" />
  if (!file.data)
    return (
      <div className="grid h-full min-h-[480px] place-items-center rounded-xl border border-dashed border-line text-sm text-ink-faint">
        <span className="flex items-center gap-2"><FileWarning className="size-4" /> Couldn't load the file</span>
      </div>
    )
  const { url } = file.data
  const browserCanShow = doc.content_type === 'application/pdf' || ['image/png', 'image/jpeg'].includes(doc.content_type)
  return (
    <div className="flex h-full min-h-[480px] flex-col gap-2">
      {browserCanShow ? (
        doc.content_type === 'application/pdf' ? (
          <iframe src={url} title={doc.filename} className="min-h-[560px] w-full flex-1 rounded-xl border border-line bg-raised" />
        ) : (
          <div className="flex-1 overflow-auto rounded-xl border border-line bg-raised p-3">
            <img src={url} alt={doc.filename} className="mx-auto max-w-full rounded-lg shadow-card" />
          </div>
        )
      ) : (
        <div className="grid flex-1 place-items-center rounded-xl border border-dashed border-line text-sm text-ink-faint">
          This file type can't be shown in the browser.
        </div>
      )}
      <Button asChild variant="ghost" size="sm" className="self-start">
        <a href={url} target="_blank" rel="noreferrer noopener"><ExternalLink /> Open the original</a>
      </Button>
    </div>
  )
}

function Fact({ k, children }: { k: string; children: React.ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-4 py-1.5">
      <dt className="text-sm text-ink-faint">{k}</dt>
      <dd className="text-right text-sm">{children}</dd>
    </div>
  )
}

function Details({ doc }: { doc: DocumentDetail }) {
  const x = doc.extraction
  const checks = (Array.isArray(x?.data?.checks) ? x!.data.checks : []) as Check[]
  const type = (x?.data?.doc_type as string | undefined) ?? doc.doc_type
  return (
    <div className="space-y-6">
      <div className="flex items-start gap-3">
        <div className="min-w-0">
          <p className="truncate text-lg font-medium">{doc.vendor ?? doc.filename}</p>
          <p className="text-sm text-ink-faint">{label(DOC_TYPE_LABELS, type)} · <span className="num">{formatBytes(doc.size_bytes)}</span></p>
        </div>
        <span className="ml-auto"><DocStatusPill status={doc.status} /></span>
      </div>

      {!x ? (
        <p className="rounded-lg bg-raised px-4 py-3 text-sm text-ink-soft">
          {doc.status === 'failed' ? "Recon couldn't read this document" : 'Recon is still reading this document'}
        </p>
      ) : (
        <>
          <dl className="divide-y divide-line rounded-xl border border-line px-4">
            <Fact k="Vendor">{doc.vendor ?? '—'}</Fact>
            <Fact k="Number"><span className="num">{doc.reference_no ?? '—'}</span></Fact>
            <Fact k="Date"><span className="num">{formatDay(doc.doc_date, true)}</span></Fact>
            <Fact k="Total"><Money amount={doc.total} currency={doc.currency} /></Fact>
            {doc.confidence != null && <Fact k="Read with confidence"><span className="num">{Math.round(doc.confidence * 100)}%</span></Fact>}
          </dl>

          {checks.length > 0 && (
            <div>
              <h3 className="mb-2 text-xs text-ink-faint">Checks</h3>
              <ul className="space-y-1.5">
                {checks.map((c) => (
                  <li key={c.name} className="flex gap-2 text-sm">
                    {c.passed ? <Check className="mt-0.5 size-4 shrink-0 text-ink-faint" /> : <X className="mt-0.5 size-4 shrink-0 text-flag" />}
                    <span>
                      <span>{c.name.replaceAll('_', ' ').replace(/^./, (ch) => ch.toUpperCase())}</span>
                      {c.detail && <span className="text-ink-faint"> — {c.detail}</span>}
                    </span>
                  </li>
                ))}
              </ul>
            </div>
          )}

          {x.line_items.length > 0 && (
            <div>
              <h3 className="mb-2 text-xs text-ink-faint">Line items</h3>
              <table className="w-full text-sm">
                <tbody className="divide-y divide-line">
                  {x.line_items.map((li) => (
                    <tr key={li.line_no}>
                      <td className="py-1.5 pr-3">{li.description ?? '—'}</td>
                      <td className="py-1.5 pr-3 text-right text-ink-faint num whitespace-nowrap">
                        {li.quantity != null && li.unit_price != null ? `${li.quantity} × ${li.unit_price}` : ''}
                      </td>
                      <td className="py-1.5 text-right"><Money amount={li.amount} currency={doc.currency} /></td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          {x.transactions.length > 0 && (
            <div>
              <h3 className="mb-2 text-xs text-ink-faint">
                Statement lines <span className="num">({x.transactions.length})</span>
              </h3>
              <table className="w-full text-sm">
                <tbody className="divide-y divide-line">
                  {x.transactions.map((t) => (
                    <tr key={t.id}>
                      <td className="py-1.5 pr-3 text-ink-faint num whitespace-nowrap">{formatDay(t.date)}</td>
                      <td className="max-w-0 truncate py-1.5 pr-3">{t.counterparty ?? t.narration}</td>
                      <td className="py-1.5 text-right"><Money amount={t.amount} currency={doc.currency} signed /></td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          <p className="text-xs text-ink-faint">
            Read by {x.model} · {x.prompt_version}
          </p>
        </>
      )}
    </div>
  )
}

/** A document's original next to what Recon read from it. */
export function DocumentSheet({ id, onClose }: { id: string | null; onClose: () => void }) {
  const { data: doc, isLoading } = useDocument(id)
  return (
    <Sheet open={!!id} onOpenChange={(o) => !o && onClose()} title={doc?.filename ?? 'Document'}>
      {isLoading || !doc ? (
        <div className="grid gap-6 p-6 md:grid-cols-[1.2fr_1fr]">
          <Skeleton className="h-[480px] rounded-xl" />
          <div className="space-y-3"><Skeleton className="h-10" /><Skeleton className="h-40" /></div>
        </div>
      ) : (
        <div className="grid gap-6 p-6 md:grid-cols-[1.2fr_1fr]">
          <Preview doc={doc} />
          <Details doc={doc} />
        </div>
      )}
    </Sheet>
  )
}
