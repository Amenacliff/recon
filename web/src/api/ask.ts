import { ApiError, tokenStore } from './client'

/** Events POST /v1/ask streams, one JSON object per line (ai/rag/ask.py). */
export type DocCitation = {
  ref: string
  kind: 'document'
  document_id: string
  filename: string
  doc_type: string | null
  vendor: string | null
  number: string | null
  content: string
}
export type QueryCitation = {
  ref: string
  kind: 'query'
  sql: string
  columns: string[]
  rows: unknown[][]
  row_count: number
  truncated: boolean
}
export type Citation = DocCitation | QueryCitation

export type AskEvent =
  | { type: 'step'; tool: string; summary: string }
  | {
      type: 'answer'
      text: string
      citations: Citation[]
      usage: { calls: number; cost_usd: string | null; latency_ms: number; model: string }
    }
  | { type: 'error'; message: string }

/** Splits an NDJSON buffer into whole events and the unfinished last line. */
export function parseNDJSON(buffer: string): { events: AskEvent[]; rest: string } {
  const lines = buffer.split('\n')
  const rest = lines.pop() ?? ''
  const events: AskEvent[] = []
  for (const line of lines) {
    if (!line.trim()) continue
    try {
      events.push(JSON.parse(line) as AskEvent)
    } catch {
      /* a malformed line is skipped, not fatal */
    }
  }
  return { events, rest }
}

/** Asks a question and calls onEvent for each event as it arrives. */
export async function streamAsk(question: string, onEvent: (e: AskEvent) => void, signal?: AbortSignal) {
  const token = tokenStore.get()
  const res = await fetch('/v1/ask', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', ...(token ? { Authorization: `Bearer ${token}` } : {}) },
    body: JSON.stringify({ question }),
    signal,
  })
  if (!res.ok || !res.body) {
    let message = `Couldn't ask (${res.status})`
    let code = 'http_error'
    try {
      const body = await res.json()
      if (body?.error) ({ code, message } = body.error)
    } catch {
      /* not JSON */
    }
    throw new ApiError(res.status, code, message)
  }
  const reader = res.body.pipeThrough(new TextDecoderStream()).getReader()
  let buffer = ''
  for (;;) {
    const { value, done } = await reader.read()
    if (done) break
    const { events, rest } = parseNDJSON(buffer + value)
    buffer = rest
    events.forEach(onEvent)
  }
  parseNDJSON(buffer + '\n').events.forEach(onEvent)
}
