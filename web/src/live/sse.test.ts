import { describe, expect, it } from 'vitest'
import { parseSSE } from './sse'

describe('parseSSE', () => {
  it('splits whole messages and keeps the partial tail', () => {
    const { messages, rest } = parseSSE('retry: 3000\nevent: ready\ndata: {}\n\n: ping\n\ndata: {"type":"matches"}\n\ndata: {"ty')
    expect(messages).toEqual([
      { event: 'ready', data: '{}' },
      { event: 'message', data: '{"type":"matches"}' },
    ])
    expect(rest).toBe('data: {"ty')
  })
  it('handles CRLF and multi-line data', () => {
    expect(parseSSE('data: a\r\ndata: b\r\n\r\n').messages).toEqual([{ event: 'message', data: 'a\nb' }])
  })
})
