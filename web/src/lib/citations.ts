/** An answer's text, split around its citation marks ([d1], [q2]) so each can
 *  be shown as a numbered mark. Marks for sources the answer didn't receive
 *  stay as plain text. */
export type Piece = { text: string } | { ref: string; n: number }

export function splitCitations(text: string, known: string[]): Piece[] {
  const order = new Map<string, number>()
  const pieces: Piece[] = []
  let last = 0
  for (const m of text.matchAll(/\s?\[([dq]\d+)\]/g)) {
    const ref = m[1]
    if (!known.includes(ref)) continue
    if (m.index > last) pieces.push({ text: text.slice(last, m.index) })
    if (!order.has(ref)) order.set(ref, order.size + 1)
    pieces.push({ ref, n: order.get(ref)! })
    last = m.index + m[0].length
  }
  if (last < text.length) pieces.push({ text: text.slice(last) })
  return pieces
}

/** The citations in the order they're first cited, with their numbers. */
export function numbered<T extends { ref: string }>(text: string, citations: T[]): (T & { n: number })[] {
  const pieces = splitCitations(
    text,
    citations.map((c) => c.ref),
  )
  const seen = new Map<string, number>()
  for (const p of pieces) if ('ref' in p && !seen.has(p.ref)) seen.set(p.ref, p.n)
  return citations
    .filter((c) => seen.has(c.ref))
    .map((c) => ({ ...c, n: seen.get(c.ref)! }))
    .sort((a, b) => a.n - b.n)
}

/** Splits text on markdown **bold** markers. `bold` says whether the text
 *  starts inside a bold run, so a run can continue past a citation mark;
 *  the returned `bold` is the state at the end. */
export function boldRuns(text: string, bold = false): { runs: { text: string; bold: boolean }[]; bold: boolean } {
  const runs: { text: string; bold: boolean }[] = []
  text.split('**').forEach((part, i) => {
    if (i > 0) bold = !bold
    if (part) runs.push({ text: part, bold })
  })
  return { runs, bold }
}
