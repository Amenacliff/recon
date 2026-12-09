import { useSyncExternalStore } from 'react'

export type Step = {
  id: number
  at: number
  runId: string | null
  tool: string
  summary: string
  lineId?: string
  documentIds?: string[]
  error?: boolean
}

export type LiveState = {
  status: 'off' | 'connecting' | 'live' | 'retrying'
  steps: Step[] // newest first
  runId: string | null // the run the steps belong to
  focusLineId: string | null // the line the agent touched last
  landed: Record<string, number> // line id → when a proposal landed on it
}

const MAX_STEPS = 80
let state: LiveState = { status: 'off', steps: [], runId: null, focusLineId: null, landed: {} }
const listeners = new Set<() => void>()
let nextId = 1

function set(patch: Partial<LiveState>) {
  state = { ...state, ...patch }
  for (const l of listeners) l()
}

export const live = {
  get: () => state,
  setStatus: (status: LiveState['status']) => state.status !== status && set({ status }),
  addStep(s: Omit<Step, 'id' | 'at'>) {
    const step = { ...s, id: nextId++, at: Date.now() }
    const sameRun = s.runId === state.runId
    const landed = { ...state.landed }
    if (s.tool === 'record_match' && !s.error && s.lineId) {
      const id = s.lineId
      landed[id] = step.at
      setTimeout(() => {
        if (state.landed[id] !== step.at) return
        const rest = { ...state.landed }
        delete rest[id]
        set({ landed: rest })
      }, 2000)
    }
    set({
      runId: s.runId,
      steps: [step, ...(sameRun ? state.steps : [])].slice(0, MAX_STEPS),
      focusLineId: s.lineId ?? state.focusLineId,
      landed,
    })
  },
  clearFocus: () => set({ focusLineId: null }),
  reset: () => set({ status: 'off', steps: [], runId: null, focusLineId: null, landed: {} }),
  subscribe(fn: () => void) {
    listeners.add(fn)
    return () => listeners.delete(fn)
  },
}

export function useLive<T>(select: (s: LiveState) => T): T {
  return useSyncExternalStore(live.subscribe, () => select(live.get()))
}
