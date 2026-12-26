import { describe, expect, it } from 'vitest'
import { formatCompactAxisNumber, niceAxisCeil } from './chartFormatters'

describe('chartFormatters', () => {
  describe('niceAxisCeil', () => {
    it('returns 0 for zero, negative, and non-finite inputs', () => {
      expect(niceAxisCeil(0)).toBe(0)
      expect(niceAxisCeil(-5)).toBe(0)
      expect(niceAxisCeil(Number.NaN)).toBe(0)
      expect(niceAxisCeil(Number.POSITIVE_INFINITY)).toBe(0)
      expect(niceAxisCeil(Number.NEGATIVE_INFINITY)).toBe(0)
    })

    it('rounds positive values up along the readable decade ladder', () => {
      expect(niceAxisCeil(0.005)).toBeCloseTo(0.005, 10)
      expect(niceAxisCeil(0.5)).toBe(0.5)
      expect(niceAxisCeil(1)).toBe(1)
      expect(niceAxisCeil(1.1)).toBeCloseTo(1.2, 10)
      expect(niceAxisCeil(1.4)).toBeCloseTo(1.5, 10)
      expect(niceAxisCeil(1.8)).toBe(2)
      expect(niceAxisCeil(2.5)).toBe(3)
      expect(niceAxisCeil(4.2)).toBe(5)
      expect(niceAxisCeil(5.5)).toBe(6)
      expect(niceAxisCeil(8.1)).toBe(9)
      expect(niceAxisCeil(9.5)).toBe(10)
      expect(niceAxisCeil(999)).toBe(1000)
      expect(niceAxisCeil(1000)).toBe(1000)
      expect(niceAxisCeil(58_200_000)).toBe(60_000_000)
      expect(niceAxisCeil(1_500_000_000)).toBe(1_500_000_000)
    })
  })

  describe('formatCompactAxisNumber', () => {
    it('formats zero, sub-unit decimals, plain integers, suffixes, and negatives cleanly', () => {
      expect(formatCompactAxisNumber(0)).toBe('0')
      expect(formatCompactAxisNumber(-0)).toBe('0')
      expect(formatCompactAxisNumber(-0.0001)).toBe('0')
      expect(formatCompactAxisNumber(Number.NaN)).toBe('')
      expect(formatCompactAxisNumber(Number.POSITIVE_INFINITY)).toBe('')
      expect(formatCompactAxisNumber(0.005)).toBe('0.01')
      expect(formatCompactAxisNumber(0.5)).toBe('0.5')
      expect(formatCompactAxisNumber(1)).toBe('1')
      expect(formatCompactAxisNumber(-5)).toBe('-5')
      expect(formatCompactAxisNumber(999)).toBe('999')
      expect(formatCompactAxisNumber(1000)).toBe('1k')
      expect(formatCompactAxisNumber(-2500)).toBe('-2.5k')
      expect(formatCompactAxisNumber(58_200_000)).toBe('58.2M')
      expect(formatCompactAxisNumber(1_500_000_000)).toBe('1.5B')
      expect(formatCompactAxisNumber(1e150)).toBe('1.0e+150')
    })
  })
})
