import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Loader2, Search, Upload } from 'lucide-react'
import { useMemo, useRef, useState } from 'react'
import { toast } from 'sonner'
import { api } from '@/api/client'
import { useDocuments } from '@/api/queries'
import type { Document } from '@/api/types'
import { DocStatusPill } from '@/components/chips'
import { DocumentSheet } from '@/components/DocumentSheet'
import { Money } from '@/components/Money'
import { Card } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { EmptyState, Segmented, Skeleton } from '@/components/ui/misc'
import { cn } from '@/lib/cn'
import { DOC_TYPE_LABELS, formatDay, label, relativeTime } from '@/lib/format'

const ACCEPT = '.pdf,.png,.jpg,.jpeg,.heic,application/pdf,image/png,image/jpeg,image/heic'
const MAX_FILES = 10
const MAX_BYTES = 20 * 1024 * 1024

type TypeFilter = 'all' | 'bank_statement' | 'invoice' | 'receipt'

function useUpload() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (files: File[]) => {
      const results = []
      // The API takes up to 10 files per request.
      for (let i = 0; i < files.length; i += MAX_FILES) results.push(...(await api.upload(files.slice(i, i + MAX_FILES))))
      return results
    },
    onSuccess: (docs) => {
      const dupes = docs.filter((d) => d.duplicate).length
      const fresh = docs.length - dupes
      toast.success(fresh ? `${fresh} document${fresh === 1 ? '' : 's'} uploaded` : 'Already uploaded', {
        description: [fresh && 'Recon is reading them now.', dupes && `${dupes} ${dupes === 1 ? 'was' : 'were'} already here.`]
          .filter(Boolean)
          .join(' '),
      })
    },
    onError: (e) => toast.error(e instanceof Error ? e.message : 'Upload failed'),
    onSettled: () => qc.invalidateQueries({ queryKey: ['documents'] }),
  })
}

function DropZone() {
  const [over, setOver] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  const upload = useUpload()
  const take = (list: FileList | null) => {
    const files = [...(list ?? [])]
    const tooBig = files.filter((f) => f.size > MAX_BYTES)
    if (tooBig.length) toast.error(`${tooBig.map((f) => f.name).join(', ')}: larger than 20 MB`)
    const ok = files.filter((f) => f.size <= MAX_BYTES)
    if (ok.length) upload.mutate(ok)
  }
  return (
    <div
      onDragOver={(e) => {
        e.preventDefault()
        setOver(true)
      }}
      onDragLeave={() => setOver(false)}
      onDrop={(e) => {
        e.preventDefault()
        setOver(false)
        take(e.dataTransfer.files)
      }}
      onClick={() => input.current?.click()}
      className={cn(
        'flex cursor-pointer items-center gap-4 rounded-xl border border-dashed px-6 py-5 transition-colors',
        over ? 'border-accent bg-accent-soft' : 'border-ink/15 bg-surface hover:border-ink/30',
      )}
    >
      <input ref={input} type="file" multiple accept={ACCEPT} className="hidden" onChange={(e) => (take(e.target.files), (e.target.value = ''))} />
      {upload.isPending ? <Loader2 className="size-4 animate-spin text-ink-faint" /> : <Upload className="size-4 text-ink-faint" />}
      <div className="min-w-0 flex-1">
        <p className="text-sm font-medium">{upload.isPending ? 'Uploading' : 'Drop statements, invoices and receipts here'}</p>
        <p className="text-xs text-ink-faint">PDF, PNG, JPEG or HEIC, up to 20 MB each</p>
      </div>
      <span className="text-sm text-accent">Choose files</span>
    </div>
  )
}

function Row({ d, onOpen }: { d: Document; onOpen: () => void }) {
  return (
    <tr onClick={onOpen} className="cursor-pointer border-b border-line transition-colors last:border-0 hover:bg-raised">
      <td className="py-3 pr-3 pl-5">
        <p className="max-w-[320px] truncate text-sm font-medium">{d.vendor ?? d.filename}</p>
        <p className="max-w-[320px] truncate text-xs text-ink-faint">{d.vendor ? d.filename : `uploaded ${relativeTime(d.created_at)}`}</p>
      </td>
      <td className="px-3 text-sm text-ink-soft">{d.status === 'extracted' ? label(DOC_TYPE_LABELS, d.doc_type) : '—'}</td>
      <td className="px-3 text-sm text-ink-soft num">{d.reference_no ?? '—'}</td>
      <td className="px-3 text-sm text-ink-soft num whitespace-nowrap">{formatDay(d.doc_date, true)}</td>
      <td className="px-3 text-right text-sm">
        {d.doc_type === 'bank_statement' ? <span className="text-ink-faint">—</span> : <Money amount={d.total} currency={d.currency} />}
      </td>
      <td className="py-3 pr-5 pl-3 text-right"><DocStatusPill status={d.status} /></td>
    </tr>
  )
}

export function DocumentsPage() {
  const { data, isLoading } = useDocuments()
  const [open, setOpen] = useState<string | null>(null)
  const [type, setType] = useState<TypeFilter>('all')
  const [q, setQ] = useState('')
  const docs = useMemo(
    () =>
      (data ?? [])
        .filter((d) => type === 'all' || d.doc_type === type)
        .filter((d) => !q || [d.vendor, d.filename, d.reference_no].filter(Boolean).join(' ').toLowerCase().includes(q.toLowerCase())),
    [data, type, q],
  )
  const reading = (data ?? []).filter((d) => d.status === 'uploaded' || d.status === 'extracting').length

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div>
          <h1 className="text-title font-medium">Documents</h1>
          <p className="mt-1 text-sm text-ink-faint">
            {data ? <><span className="num">{data.length}</span> document{data.length === 1 ? '' : 's'}</> : ' '}
            {reading > 0 && <span className="text-accent"> · reading <span className="num">{reading}</span> now</span>}
          </p>
        </div>
      </div>

      <DropZone />

      <Card className="overflow-hidden">
        <div className="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
          <Segmented
            value={type}
            onChange={setType}
            options={[
              { value: 'all', label: 'All' },
              { value: 'bank_statement', label: 'Statements' },
              { value: 'invoice', label: 'Invoices' },
              { value: 'receipt', label: 'Receipts' },
            ]}
          />
          <div className="relative ml-auto w-56">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-ink-faint" />
            <Input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search" className="h-8 pl-8" />
          </div>
        </div>
        {isLoading ? (
          <div className="space-y-2 p-5">{[0, 1, 2, 3].map((i) => <Skeleton key={i} className="h-11" />)}</div>
        ) : docs.length === 0 ? (
          <EmptyState title={data?.length ? 'No documents match' : 'No documents yet'}>
            {data?.length ? 'Try another filter or search' : 'Drop some files above to get started'}
          </EmptyState>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full">
              <thead>
                <tr className="border-b border-line bg-canvas text-left text-xs text-ink-faint">
                  <th className="py-2 pr-3 pl-5 font-normal">Document</th>
                  <th className="px-3 font-normal">Type</th>
                  <th className="px-3 font-normal">Number</th>
                  <th className="px-3 font-normal">Date</th>
                  <th className="px-3 text-right font-normal">Total</th>
                  <th className="py-2 pr-5 pl-3 text-right font-normal">Status</th>
                </tr>
              </thead>
              <tbody>
                {docs.map((d) => <Row key={d.id} d={d} onOpen={() => setOpen(d.id)} />)}
              </tbody>
            </table>
          </div>
        )}
      </Card>
      <DocumentSheet id={open} onClose={() => setOpen(null)} />
    </div>
  )
}
