import type { Run } from '@/api/types'

export type AgentPhase = 'running' | 'scheduled' | 'idle' | 'failed' | 'never'

/** Where the agent is: working, waiting to start, done, or never run. */
export function agentPhase(run: Run | null, nextRunAt: string | null, now: number): AgentPhase {
  if (run?.status === 'running') return 'running'
  if (nextRunAt && new Date(nextRunAt).getTime() > now - 5000) return 'scheduled'
  if (!run) return 'never'
  return run.status === 'finished' ? 'idle' : 'failed'
}
