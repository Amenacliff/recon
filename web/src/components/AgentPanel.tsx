import type { Run } from '@/api/types'
import { useNow } from '@/hooks/useNow'
import { agentPhase, type AgentPhase } from '@/lib/agent'
import { cn } from '@/lib/cn'
import { countdown, relativeTime } from '@/lib/format'
import { formatMoney } from '@/lib/money'
import { useLive, type Step } from '@/live/store'

function useAgent(run: Run | null, nextRunAt: string | null) {
  const steps = useLive((s) => s.steps)
  const stepRun = useLive((s) => s.runId)
  const now = useNow(1000, true)
  const phase = agentPhase(run, nextRunAt, now)
  const runSteps = run && stepRun === run.id ? steps : phase === 'running' ? steps : []
  return { phase, now, steps: runSteps }
}

/** Only a running agent gets a moving dot. */
function StatusDot({ phase }: { phase: AgentPhase }) {
  return (
    <span
      className={cn(
        'inline-block size-2 shrink-0 rounded-full',
        phase === 'running' && 'bg-accent animate-pulse-dot',
        phase === 'scheduled' && 'bg-wait',
        phase === 'idle' && 'bg-ink/25',
        phase === 'failed' && 'bg-flag',
        phase === 'never' && 'bg-ink/15',
      )}
    />
  )
}

function headline(phase: AgentPhase, run: Run | null, nextRunAt: string | null, now: number) {
  switch (phase) {
    case 'running':
      return { title: 'Working through your lines', sub: run ? `Started ${relativeTime(run.started_at, now)}` : '' }
    case 'scheduled':
      return {
        title: `Next run in ${countdown(new Date(nextRunAt!).getTime() - now)}`,
        sub: 'Waits a minute for uploads and your changes to settle',
      }
    case 'idle':
      return { title: 'Up to date', sub: `Last run finished ${relativeTime(run!.finished_at ?? run!.started_at, now)}` }
    case 'failed':
      return { title: run!.status === 'gave_up' ? 'Stopped early' : 'Last run failed', sub: run!.summary ?? '' }
    case 'never':
      return { title: "Hasn't run yet", sub: 'Starts about a minute after your first statement is read' }
  }
}

const clock = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit', second: '2-digit' })

function StepRow({ step, fresh }: { step: Step; fresh: boolean }) {
  return (
    <li className={cn('grid grid-cols-[64px_1fr] gap-3 border-t border-dashed border-line py-2 first:border-t-0', fresh && 'animate-slide-in')}>
      <span className="text-xs text-ink-faint num">{clock.format(step.at)}</span>
      <span className={cn('text-sm', step.error ? 'text-flag' : step.tool === 'record_match' ? 'text-ink' : 'text-ink-soft')}>
        {step.summary}
      </span>
    </li>
  )
}

/** The agent's state and, while it runs, its steps as a running tape. */
export function AgentPanel({ run, nextRunAt }: { run: Run | null; nextRunAt: string | null }) {
  const { phase, now, steps } = useAgent(run, nextRunAt)
  const { title, sub } = headline(phase, run, nextRunAt, now)
  return (
    <section className="rounded-xl border border-line bg-surface">
      <header className="px-5 pt-4 pb-3">
        <p className="text-xs text-ink-faint">Matching agent</p>
        <div className="mt-1 flex items-center gap-2">
          <StatusDot phase={phase} />
          <h2 className="text-base font-medium">{title}</h2>
        </div>
        {sub && <p className="mt-0.5 line-clamp-2 text-sm text-ink-faint">{sub}</p>}
      </header>

      {steps.length > 0 && (
        <ol className="max-h-80 overflow-y-auto border-t border-line px-5 py-1">
          {steps.map((s) => (
            <StepRow key={s.id} step={s} fresh={now - s.at < 1500} />
          ))}
        </ol>
      )}
      {phase === 'running' && steps.length === 0 && (
        <p className="border-t border-line px-5 py-3 text-sm text-ink-faint">Waiting for its next step</p>
      )}
      {phase === 'idle' && run?.summary && steps.length === 0 && (
        <div className="border-t border-line px-5 py-3">
          <p className="line-clamp-5 text-sm text-ink-soft" title={run.summary}>{run.summary}</p>
        </div>
      )}
      {(phase === 'idle' || (phase !== 'running' && steps.length > 0)) && run && (
        <footer className="flex gap-4 border-t border-line px-5 py-2.5 text-xs text-ink-faint num">
          <span>{run.turns} turns</span>
          <span>{run.tool_calls} tool calls</span>
          <span className="ml-auto">{formatMoney(run.cost_usd, 'USD')}</span>
        </footer>
      )}
    </section>
  )
}

/** A one-line version for the top of the review screen. */
export function AgentBar({ run, nextRunAt }: { run: Run | null; nextRunAt: string | null }) {
  const { phase, now, steps } = useAgent(run, nextRunAt)
  const { title } = headline(phase, run, nextRunAt, now)
  const latest = phase === 'running' ? steps[0] : undefined
  if (phase === 'idle' || phase === 'never') return null
  return (
    <div className="flex h-10 items-center gap-3 rounded-lg border border-line bg-surface px-4 text-sm">
      <StatusDot phase={phase} />
      <span className="shrink-0 text-ink">Agent · {title}</span>
      {latest && (
        <span key={latest.id} className="min-w-0 truncate text-ink-faint animate-fade-in">
          {latest.summary}
        </span>
      )}
      {phase === 'failed' && run?.summary && <span className="min-w-0 truncate text-ink-faint">{run.summary}</span>}
    </div>
  )
}
