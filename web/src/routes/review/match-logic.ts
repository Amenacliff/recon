// The "match by hand" form's rules, mirroring the API's checks
// (platform/internal/reconciliation: service.go Match and checkAllocations)
// so most mistakes show up while typing. The server still has the last word.

import { DOC_KINDS, type Line, type ManualMatch, type MatchKind } from '@/api/types'
import { amountToUnits, CENT_UNITS, toUnits, unitsToString } from '@/lib/money'

export type DraftRow = { documentId: string; amount: string }
export type Draft = { kind: MatchKind | ''; rows: DraftRow[]; relatedId: string; note: string }

/** What can be paid: open invoices, plus receipts. */
export type Payable = {
  id: string
  label: string
  currency: string | null
  openBalance: number | null // null when there's no balance to check against (receipts)
}

export type Check = {
  errors: string[]
  paidUnits: number // what the rows add up to, in the line's currency
  remainingUnits: number // line amount minus that (0 when it balances)
  foreign: boolean // some rows are in another currency, so the total isn't checked
  ok: boolean
}

export const needsDocuments = (k: MatchKind | '') => (DOC_KINDS as readonly string[]).includes(k)

export function checkDraft(d: Draft, line: Line, payables: Map<string, Payable>): Check {
  const errors: string[] = []
  const lineUnits = Math.abs(amountToUnits(line.amount))
  let paid = 0
  let foreign = false

  if (!d.kind) errors.push('Choose what this line is.')
  if (d.note.length > 2000) errors.push('The note is too long (2,000 characters at most).')

  if (needsDocuments(d.kind)) {
    if (line.amount >= 0) errors.push("Money coming in can't pay a bill. Payments are money going out.")
    const rows = d.rows.filter((r) => r.documentId || r.amount)
    if (!rows.length) errors.push('Pick at least one invoice or receipt it pays.')
    const seen = new Set<string>()
    for (const r of rows) {
      const p = payables.get(r.documentId)
      if (!p) {
        errors.push('Pick a document for every amount.')
        continue
      }
      if (seen.has(r.documentId)) errors.push(`${p.label} is listed twice.`)
      seen.add(r.documentId)
      const u = toUnits(r.amount)
      if (u === null || u === 0) {
        errors.push(`Enter a positive amount for ${p.label} (up to 4 decimal places).`)
        continue
      }
      if (d.kind !== 'duplicate_payment' && p.openBalance !== null && u > amountToUnits(p.openBalance) + CENT_UNITS) {
        errors.push(`${p.label} has only ${unitsToString(amountToUnits(p.openBalance))} owing.`)
      }
      if (p.currency && line.currency && p.currency.trim() !== line.currency.trim()) foreign = true
      else paid += u
    }
    if (rows.length && !foreign && Math.abs(paid - lineUnits) > CENT_UNITS && errors.length === 0) {
      errors.push(`The amounts add up to ${unitsToString(paid)} but the line is ${unitsToString(lineUnits)}.`)
    }
  } else if (d.kind === 'transfer') {
    if (!d.relatedId) errors.push('Pick the matching line on your other account.')
  }

  return {
    errors,
    paidUnits: paid,
    remainingUnits: needsDocuments(d.kind) && !foreign ? lineUnits - paid : 0,
    foreign,
    ok: errors.length === 0,
  }
}

/** The request body for a valid draft. */
export function toManualMatch(d: Draft): ManualMatch {
  const docs = needsDocuments(d.kind)
  return {
    kind: d.kind as MatchKind,
    allocations: docs
      ? d.rows
          .filter((r) => r.documentId)
          .map((r) => ({ document_id: r.documentId, amount: r.amount.trim(), applies_to_invoice_id: null }))
      : [],
    related_transaction_id: d.kind === 'transfer' ? d.relatedId : null,
    note: d.note.trim(),
  }
}

/** Lines a transfer could pair with: the other account, opposite direction, unconfirmed. */
export function transferCandidates(line: Line, all: Line[]): Line[] {
  const want = Math.abs(amountToUnits(line.amount))
  return all
    .filter((l) => l.account !== line.account && Math.sign(l.amount) === -Math.sign(line.amount) && l.state !== 'confirmed')
    .sort((a, b) => Math.abs(Math.abs(amountToUnits(a.amount)) - want) - Math.abs(Math.abs(amountToUnits(b.amount)) - want))
}
