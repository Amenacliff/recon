import { useQueryClient, type QueryClient } from '@tanstack/react-query'
import { useEffect } from 'react'
import { tokenStore } from '@/api/client'
import type { LiveEvent } from '@/api/types'
import { parseSSE } from './sse'
import { live } from './store'

/** What each kind of change makes stale. */
const STALE: Record<string, string[][]> = {
  matches: [['recon']],
  document_flags: [['recon']],
  recon_runs: [['recon']],
  jobs: [['recon'], ['documents']],
  documents: [['documents'], ['document'], ['recon']],
}

/**
 * Keeps one stream of live events open while signed in. Changes refetch the
 * affected queries (batched, so a burst of agent writes is one refetch);
 * agent steps go to the live store for the activity feed.
 */
export function useLiveEvents(enabled: boolean) {
  const qc = useQueryClient()
  useEffect(() => {
    if (!enabled) return
    const ctrl = new AbortController()
    const pending = new Set<string>()
    let flushTimer: ReturnType<typeof setTimeout> | undefined
    const invalidate = (keys: string[][]) => {
      for (const k of keys) pending.add(JSON.stringify(k))
      clearTimeout(flushTimer)
      flushTimer = setTimeout(() => {
        for (const k of pending) qc.invalidateQueries({ queryKey: JSON.parse(k) })
        pending.clear()
      }, 300)
    }
    run(qc, ctrl.signal, invalidate)
    return () => {
      ctrl.abort()
      clearTimeout(flushTimer)
      live.setStatus('off')
    }
  }, [enabled, qc])
}

async function run(qc: QueryClient, signal: AbortSignal, invalidate: (keys: string[][]) => void) {
  let backoff = 1000
  while (!signal.aborted) {
    const token = tokenStore.get()
    if (!token) return
    live.setStatus(backoff === 1000 ? 'connecting' : 'retrying')
    try {
      const res = await fetch('/v1/events', { headers: { Authorization: `Bearer ${token}` }, signal })
      if (res.status === 401) return // the auth layer signs out
      if (!res.ok || !res.body) throw new Error(`events: ${res.status}`)
      const reader = res.body.pipeThrough(new TextDecoderStream()).getReader()
      let buffer = ''
      for (;;) {
        const { value, done } = await reader.read()
        if (done) break
        buffer += value
        const { messages, rest } = parseSSE(buffer)
        buffer = rest
        for (const m of messages) {
          if (m.event === 'ready') {
            live.setStatus('live')
            backoff = 1000
            qc.invalidateQueries() // we may have missed changes while away
            continue
          }
          handle(m.data, qc, invalidate)
        }
      }
    } catch {
      if (signal.aborted) return
    }
    live.setStatus('retrying')
    await sleep(backoff, signal)
    backoff = Math.min(backoff * 2, 15000)
  }
}

function handle(data: string, qc: QueryClient, invalidate: (keys: string[][]) => void) {
  let e: LiveEvent
  try {
    e = JSON.parse(data)
  } catch {
    return
  }
  if (e.type === 'resync') {
    qc.invalidateQueries()
  } else if (e.type === 'agent_step') {
    live.addStep({
      runId: e.run_id,
      tool: e.tool,
      summary: e.summary,
      lineId: e.line_id,
      documentIds: e.document_ids,
      error: e.error,
    })
  } else if (STALE[e.type]) {
    invalidate(STALE[e.type])
  }
}

const sleep = (ms: number, signal: AbortSignal) =>
  new Promise<void>((resolve) => {
    const t = setTimeout(resolve, ms)
    signal.addEventListener('abort', () => (clearTimeout(t), resolve()), { once: true })
  })
