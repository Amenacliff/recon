import { describe, expect, it } from 'vitest'
import { amountToUnits, formatMoney, toUnits, unitsToString } from './money'

describe('formatMoney', () => {
  it('formats with the currency and a real minus sign', () => {
    expect(formatMoney(1204.5, 'GBP')).toBe('£1,204.50')
    expect(formatMoney(-30, 'GBP')).toBe('−£30.00')
    expect(formatMoney(900, 'USD', { signed: true })).toBe('+$900.00')
  })
  it('copes with no currency, an unknown one, and nothing at all', () => {
    expect(formatMoney(12, null)).toBe('12.00')
    expect(formatMoney(12, 'XX!')).toBe('12.00')
    expect(formatMoney(null, 'GBP')).toBe('—')
  })
})

describe('exact amounts', () => {
  it('parses what a person types into whole units, without floats', () => {
    expect(toUnits('12.5')).toBe(125000)
    expect(toUnits(' 0.1 ')).toBe(1000)
    expect(toUnits('0.0001')).toBe(1)
    expect(toUnits('1000000.99')).toBe(10000009900)
  })
  it('refuses anything the API would refuse', () => {
    for (const bad of ['', '-3', '1/3', '1e3', '0.00001', '12,50', 'abc', '.5']) expect(toUnits(bad)).toBeNull()
  })
  it('round-trips API numbers that floats get slightly wrong', () => {
    expect(amountToUnits(0.1 + 0.2)).toBe(3000)
    expect(amountToUnits(-1204.5)).toBe(-12045000)
    expect(unitsToString(3000)).toBe('0.30')
    expect(unitsToString(12045000)).toBe('1204.50')
    expect(unitsToString(12345)).toBe('1.2345')
    expect(unitsToString(-50000)).toBe('-5.00')
  })
})
