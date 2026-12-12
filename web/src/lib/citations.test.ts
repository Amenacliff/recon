import { describe, expect, it } from 'vitest'
import { parseNDJSON } from '@/api/ask'
import { boldRuns, numbered, splitCitations } from './citations'

describe('splitCitations', () => {
  it('numbers sources in the order they are first cited', () => {
    const text = 'Cream was $65.00 [d2] and milk $153 [d1], both on PD-3317 [d2].'
    expect(splitCitations(text, ['d1', 'd2'])).toEqual([
      { text: 'Cream was $65.00' },
      { ref: 'd2', n: 1 },
      { text: ' and milk $153' },
      { ref: 'd1', n: 2 },
      { text: ', both on PD-3317' },
      { ref: 'd2', n: 1 },
      { text: '.' },
    ])
  })

  it('leaves marks for unknown sources as text', () => {
    expect(splitCitations('Total $50 [q9].', ['q1'])).toEqual([{ text: 'Total $50 [q9].' }])
  })

  it('lists cited sources once, numbered, dropping uncited ones', () => {
    const cites = [{ ref: 'd1' }, { ref: 'q1' }, { ref: 'd2' }]
    expect(numbered('A [q1] B [d2] C [q1]', cites)).toEqual([
      { ref: 'q1', n: 1 },
      { ref: 'd2', n: 2 },
    ])
  })
})

describe('parseNDJSON', () => {
  it('returns whole lines and keeps the partial one', () => {
    const { events, rest } = parseNDJSON('{"type":"step","tool":"x","summary":"a"}\n{"type":"ans')
    expect(events).toEqual([{ type: 'step', tool: 'x', summary: 'a' }])
    expect(rest).toBe('{"type":"ans')
  })

  it('skips blank and malformed lines', () => {
    const { events } = parseNDJSON('\nnot json\n{"type":"error","message":"m"}\n')
    expect(events).toEqual([{ type: 'error', message: 'm' }])
  })
})

describe('boldRuns', () => {
  it('turns **text** into bold runs without the markers', () => {
    expect(boldRuns('You spent **$201.50 USD** on cream.')).toEqual({
      runs: [
        { text: 'You spent ', bold: false },
        { text: '$201.50 USD', bold: true },
        { text: ' on cream.', bold: false },
      ],
      bold: false,
    })
  })

  it('carries a bold run across a citation mark', () => {
    const first = boldRuns('Total **$65')
    expect(first.bold).toBe(true)
    expect(boldRuns(' USD** due.', first.bold).runs).toEqual([
      { text: ' USD', bold: true },
      { text: ' due.', bold: false },
    ])
  })
})
