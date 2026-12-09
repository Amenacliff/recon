import { describe, expect, it } from 'vitest'
import type { Run } from '@/api/types'
import { agentPhase } from './agent'

const run = (status: Run['status']): Run => ({
  id: 'r', status, started_at: '2026-12-01T10:00:00Z', finished_at: null, cost_usd: 0.01, summary: null, turns: 3, tool_calls: 9,
})

describe('agentPhase', () => {
  const now = Date.parse('2026-12-01T12:00:00Z')
  it('is running while a run is open, even with another queued', () => {
    expect(agentPhase(run('running'), '2026-12-01T12:01:00Z', now)).toBe('running')
  })
  it('counts down to a queued run', () => {
    expect(agentPhase(run('finished'), '2026-12-01T12:00:40Z', now)).toBe('scheduled')
  })
  it('treats a long-past start time as stale', () => {
    expect(agentPhase(run('finished'), '2026-12-01T11:00:00Z', now)).toBe('idle')
  })
  it('knows failures and first runs', () => {
    expect(agentPhase(run('gave_up'), null, now)).toBe('failed')
    expect(agentPhase(null, null, now)).toBe('never')
  })
})
