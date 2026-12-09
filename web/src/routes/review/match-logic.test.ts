import { describe, expect, it } from 'vitest'
import type { Line } from '@/api/types'
import { checkDraft, toManualMatch, transferCandidates, type Draft, type Payable } from './match-logic'

const line = (over: Partial<Line> = {}): Line => ({
  transaction_id: 't1', statement_document_id: 's', account: 'bank', date: '2026-03-10', amount: -100,
  currency: 'USD', description: 'ACME', counterparty: 'ACME', state: 'unresolved', matches: [], rejected: [], ...over,
})
const payables = new Map<string, Payable>([
  ['inv1', { id: 'inv1', label: 'Acme A-1', currency: 'USD', openBalance: 70 }],
  ['inv2', { id: 'inv2', label: 'Acme A-2', currency: 'USD', openBalance: 30.5 }],
  ['eur', { id: 'eur', label: 'Euro Co E-1', currency: 'EUR', openBalance: 95 }],
  ['rcpt', { id: 'rcpt', label: 'Receipt', currency: 'USD', openBalance: null }],
])
const draft = (over: Partial<Draft>): Draft => ({ kind: 'payment', rows: [], relatedId: '', note: '', ...over })

describe('checkDraft', () => {
  it('accepts payments that add up to the line', () => {
    const c = checkDraft(draft({ rows: [{ documentId: 'inv1', amount: '70' }, { documentId: 'inv2', amount: '30' }] }), line(), payables)
    expect(c.errors).toEqual([])
    expect(c.remainingUnits).toBe(0)
  })
  it('allows a cent of rounding, no more', () => {
    expect(checkDraft(draft({ rows: [{ documentId: 'rcpt', amount: '100.01' }] }), line(), payables).ok).toBe(true)
    const c = checkDraft(draft({ rows: [{ documentId: 'inv1', amount: '60' }] }), line(), payables)
    expect(c.errors).toEqual(['The amounts add up to 60.00 but the line is 100.00.'])
    expect(c.remainingUnits).toBe(400000)
  })
  it("won't pay more than an invoice owes, except as a duplicate payment", () => {
    const rows = [{ documentId: 'inv2', amount: '100' }]
    expect(checkDraft(draft({ rows }), line(), payables).errors).toContain('Acme A-2 has only 30.50 owing.')
    expect(checkDraft(draft({ kind: 'duplicate_payment', rows }), line(), payables).errors).not.toContain('Acme A-2 has only 30.50 owing.')
  })
  it('skips the total check when a document is in another currency', () => {
    const c = checkDraft(draft({ rows: [{ documentId: 'eur', amount: '91' }] }), line(), payables)
    expect(c.ok).toBe(true)
    expect(c.foreign).toBe(true)
  })
  it('explains the usual mistakes', () => {
    expect(checkDraft(draft({ kind: '' }), line(), payables).errors).toContain('Choose what this line is.')
    expect(checkDraft(draft({}), line(), payables).errors).toContain('Pick at least one invoice or receipt it pays.')
    expect(checkDraft(draft({ rows: [{ documentId: 'inv1', amount: '1/3' }] }), line(), payables).errors[0]).toMatch(/positive amount/)
    expect(checkDraft(draft({ rows: [{ documentId: 'inv1', amount: '50' }, { documentId: 'inv1', amount: '50' }] }), line(), payables).errors).toContain(
      'Acme A-1 is listed twice.',
    )
    expect(checkDraft(draft({ rows: [{ documentId: 'inv1', amount: '1' }] }), line({ amount: 100 }), payables).errors[0]).toMatch(/Money coming in/)
    expect(checkDraft(draft({ kind: 'transfer' }), line(), payables).errors).toEqual(['Pick the matching line on your other account.'])
  })
  it('needs nothing more for a bank fee', () => {
    expect(checkDraft(draft({ kind: 'bank_fee' }), line(), payables).ok).toBe(true)
  })
})

describe('toManualMatch', () => {
  it('sends only what the kind takes, with amounts as typed', () => {
    expect(toManualMatch(draft({ rows: [{ documentId: 'inv1', amount: ' 70.5 ' }], note: '  hi ' }))).toEqual({
      kind: 'payment', allocations: [{ document_id: 'inv1', amount: '70.5', applies_to_invoice_id: null }], related_transaction_id: null, note: 'hi',
    })
    expect(toManualMatch(draft({ kind: 'transfer', rows: [{ documentId: 'inv1', amount: '1' }], relatedId: 'c1' }))).toMatchObject({
      allocations: [], related_transaction_id: 'c1',
    })
  })
})

describe('transferCandidates', () => {
  it('offers the other account, opposite direction, closest amount first', () => {
    const lines = [
      line({ transaction_id: 'c1', account: 'card', amount: 40 }),
      line({ transaction_id: 'c2', account: 'card', amount: 100 }),
      line({ transaction_id: 'c3', account: 'card', amount: -100 }),
      line({ transaction_id: 'b2', account: 'bank', amount: 100 }),
      line({ transaction_id: 'c4', account: 'card', amount: 100, state: 'confirmed' }),
    ]
    expect(transferCandidates(line(), lines).map((l) => l.transaction_id)).toEqual(['c2', 'c1'])
  })
})
