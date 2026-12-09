export type SSEMessage = { event: string; data: string }

/** Splits a Server-Sent Events buffer into whole messages and the leftover. */
export function parseSSE(buffer: string): { messages: SSEMessage[]; rest: string } {
  const messages: SSEMessage[] = []
  const blocks = buffer.replace(/\r\n/g, '\n').split('\n\n')
  const rest = blocks.pop() ?? ''
  for (const block of blocks) {
    let event = 'message'
    const data: string[] = []
    for (const line of block.split('\n')) {
      if (line.startsWith(':') || line === '') continue // comment / heartbeat
      const i = line.indexOf(':')
      const field = i === -1 ? line : line.slice(0, i)
      const value = i === -1 ? '' : line.slice(i + 1).replace(/^ /, '')
      if (field === 'event') event = value
      else if (field === 'data') data.push(value)
    }
    if (data.length) messages.push({ event, data: data.join('\n') })
  }
  return { messages, rest }
}
