import { X } from 'lucide-react'
import { Dialog as D } from 'radix-ui'
import { cn } from '@/lib/cn'

export function Dialog({
  open,
  onOpenChange,
  title,
  description,
  children,
  footer,
  className,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: React.ReactNode
  description?: React.ReactNode
  children: React.ReactNode
  footer?: React.ReactNode
  className?: string
}) {
  return (
    <D.Root open={open} onOpenChange={onOpenChange}>
      <D.Portal>
        <D.Overlay className="fixed inset-0 z-40 bg-ink/20 animate-fade-in" />
        <D.Content
          // Start in the first field rather than on the close button.
          onOpenAutoFocus={(e) => {
            const field = (e.currentTarget as HTMLElement).querySelector<HTMLElement>('textarea, input, select')
            if (field) {
              e.preventDefault()
              field.focus()
            }
          }}
          className={cn(
            'fixed top-[12vh] left-1/2 z-50 w-[min(560px,calc(100vw-2rem))] -translate-x-1/2 rounded-2xl border border-line bg-surface shadow-pop animate-slide-in focus:outline-none',
            className,
          )}
        >
          <div className="flex items-start justify-between gap-4 px-6 pt-5">
            <div>
              <D.Title className="text-lg font-medium text-ink">{title}</D.Title>
              {description ? (
                <D.Description className="mt-1 text-sm text-ink-soft">{description}</D.Description>
              ) : (
                <D.Description className="sr-only">{typeof title === 'string' ? title : 'Dialog'}</D.Description>
              )}
            </div>
            <D.Close className="-mr-2 rounded-md p-1.5 text-ink-faint hover:bg-raised hover:text-ink cursor-pointer" aria-label="Close">
              <X className="size-4" />
            </D.Close>
          </div>
          <div className="px-6 py-4">{children}</div>
          {footer && <div className="flex justify-end gap-2 border-t border-line px-6 py-3">{footer}</div>}
        </D.Content>
      </D.Portal>
    </D.Root>
  )
}

export function Sheet({
  open,
  onOpenChange,
  title,
  children,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: React.ReactNode
  children: React.ReactNode
}) {
  return (
    <D.Root open={open} onOpenChange={onOpenChange}>
      <D.Portal>
        <D.Overlay className="fixed inset-0 z-40 bg-ink/15 animate-fade-in" />
        <D.Content className="fixed inset-y-0 right-0 z-50 flex w-[min(880px,100vw)] flex-col border-l border-line bg-surface shadow-pop animate-slide-in focus:outline-none">
          <div className="flex items-center justify-between gap-4 border-b border-line px-6 py-4">
            <D.Title className="min-w-0 truncate text-base font-medium num">{title}</D.Title>
            <D.Description className="sr-only">Document details</D.Description>
            <D.Close className="rounded-md p-1.5 text-ink-faint hover:bg-ink/5 hover:text-ink cursor-pointer" aria-label="Close">
              <X className="size-4" />
            </D.Close>
          </div>
          <div className="min-h-0 flex-1 overflow-y-auto">{children}</div>
        </D.Content>
      </D.Portal>
    </D.Root>
  )
}
