import { LogOut } from 'lucide-react'
import { DropdownMenu } from 'radix-ui'
import { NavLink, Outlet } from 'react-router'
import { useRecon } from '@/api/queries'
import { useAuth } from '@/auth/context'
import { Tick } from '@/components/chips'
import { cn } from '@/lib/cn'
import { useLive } from '@/live/store'

export function Logo({ className }: { className?: string }) {
  return (
    <span className={cn('flex items-center gap-1 text-lg leading-none font-medium text-ink', className)}>
      Recon
      <Tick className="size-4.5 -translate-y-1 text-accent" />
    </span>
  )
}

function LiveIndicator() {
  const status = useLive((s) => s.status)
  const live = status === 'live'
  return (
    <span
      className="flex items-center gap-1.5 text-xs text-ink-faint"
      title={live ? 'Updates appear as they happen' : 'Reconnecting to live updates…'}
    >
      <span className={cn('size-1.5 rounded-full', live ? 'bg-ink/30' : 'bg-wait animate-pulse-dot')} />
      {live ? 'Live' : 'Connecting'}
    </span>
  )
}

function UserMenu() {
  const { user, logout } = useAuth()
  const name = user?.name || user?.email || ''
  const initials = name
    .split(/[\s@.]+/)
    .filter(Boolean)
    .slice(0, 2)
    .map((p) => p[0]!.toUpperCase())
    .join('')
  return (
    <DropdownMenu.Root>
      <DropdownMenu.Trigger
        className="grid size-8 place-items-center rounded-full bg-raised text-xs font-medium text-ink-soft ring-1 ring-line hover:text-ink cursor-pointer"
        aria-label="Account"
      >
        {initials || '·'}
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content
          align="end"
          sideOffset={8}
          className="z-50 min-w-56 rounded-xl border border-line bg-surface p-1 shadow-pop animate-fade-in"
        >
          <div className="px-3 py-2">
            <p className="truncate text-sm font-medium">{user?.name || 'Signed in'}</p>
            <p className="truncate text-xs text-ink-faint">{user?.email}</p>
          </div>
          <DropdownMenu.Separator className="my-1 h-px bg-line" />
          <DropdownMenu.Item
            onSelect={() => logout()}
            className="flex cursor-pointer items-center gap-2 rounded-lg px-3 py-2 text-sm text-ink-soft outline-none data-[highlighted]:bg-raised data-[highlighted]:text-ink"
          >
            <LogOut className="size-4" /> Sign out
          </DropdownMenu.Item>
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  )
}

function Tab({ to, children, count }: { to: string; children: React.ReactNode; count?: number }) {
  return (
    <NavLink
      to={to}
      end={to === '/'}
      className={({ isActive }) =>
        cn(
          'relative flex h-14 items-center gap-2 text-base transition-colors',
          isActive ? 'text-ink after:absolute after:inset-x-0 after:-bottom-px after:h-px after:bg-ink' : 'text-ink-faint hover:text-ink',
        )
      }
    >
      {children}
      {!!count && (
        <span className="text-xs text-ink-faint num">{count}</span>
      )}
    </NavLink>
  )
}

export function Layout() {
  const { data } = useRecon()
  const toReview = data ? data.summary.proposed + data.summary.unresolved : undefined
  return (
    <div className="min-h-dvh">
      <header className="sticky top-0 z-30 border-b border-line bg-surface">
        <div className="mx-auto flex max-w-[1440px] items-center gap-10 px-8">
          <Logo />
          <nav className="flex items-center gap-6">
            <Tab to="/">Overview</Tab>
            <Tab to="/review" count={toReview}>
              Review
            </Tab>
            <Tab to="/documents">Documents</Tab>
            <Tab to="/ask">Ask</Tab>
          </nav>
          <div className="ml-auto flex items-center gap-4">
            <LiveIndicator />
            <UserMenu />
          </div>
        </div>
      </header>
      <main className="mx-auto max-w-[1440px] px-8 pt-8 pb-16">
        <Outlet />
      </main>
    </div>
  )
}
