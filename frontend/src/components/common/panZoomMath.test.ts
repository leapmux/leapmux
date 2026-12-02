import { describe, expect, it } from 'vitest'
import {
  clampZoomScale,
  computeFitScale,
  zoomIn,
  zoomLabel,
  zoomOut,
} from '~/components/common/panZoomMath'

// Pin the intended numeric values of the production constants. If the
// constants change, both the production code AND these literals should
// be updated in lockstep.
//
// ZOOM_STEP = 0.25
// ZOOM_MIN  = 0.25
// ZOOM_MAX  = 5

describe('zoomLabel', () => {
  it('returns "Fit" for fit mode without fitScale', () => {
    expect(zoomLabel('fit')).toBe('Fit')
    expect(zoomLabel('fit', null)).toBe('Fit')
    expect(zoomLabel('fit', undefined)).toBe('Fit')
  })

  it('returns the formatted percentage for fit mode with fitScale', () => {
    expect(zoomLabel('fit', 0.123)).toBe('12.3%')
    expect(zoomLabel('fit', 0.5)).toBe('50%')
    expect(zoomLabel('fit', 1)).toBe('100%')
    expect(zoomLabel('fit', 0.456)).toBe('45.6%')
    expect(zoomLabel('fit', 2.5)).toBe('250%')
  })

  it('returns "100%" for actual mode', () => {
    expect(zoomLabel('actual')).toBe('100%')
  })

  it('returns integer percentage for numeric scale', () => {
    expect(zoomLabel(0.5)).toBe('50%')
    expect(zoomLabel(1)).toBe('100%')
    expect(zoomLabel(1.5)).toBe('150%')
    expect(zoomLabel(2)).toBe('200%')
    expect(zoomLabel(0.25)).toBe('25%')
    expect(zoomLabel(0.333)).toBe('33%')
    expect(zoomLabel(1.666)).toBe('167%')
  })

  it('ignores fitScale for non-fit modes', () => {
    expect(zoomLabel('actual', 0.5)).toBe('100%')
    expect(zoomLabel(1.5, 0.5)).toBe('150%')
  })
})

describe('zoomIn', () => {
  it('increases numeric scale by 0.25 and rounds binary float drift', () => {
    expect(zoomIn(1)).toBe(1.25)
    expect(zoomIn(0.5)).toBe(0.75)
    expect(zoomIn(2)).toBe(2.25)
    // 0.1 + 0.25 = 0.35000000000000003 without rounding.
    expect(zoomIn(0.1)).toBe(0.35)
  })

  it('uses fitScale when in fit mode and defaults to 1 without fitScale', () => {
    expect(zoomIn('fit')).toBe(1.25)
    expect(zoomIn('fit', 0.5)).toBe(0.75)
    expect(zoomIn('fit', 2)).toBe(2.25)
  })

  it('ignores fitScale for actual and numeric modes', () => {
    expect(zoomIn('actual')).toBe(1.25)
    expect(zoomIn('actual', 0.5)).toBe(1.25)
    expect(zoomIn(1.5, 0.5)).toBe(1.75)
  })

  it('caps at 5x and respects fitScale above 5x for numeric scales', () => {
    expect(zoomIn(5)).toBe(5)
    expect(zoomIn(4.9)).toBe(5)
    expect(zoomIn(6, 8)).toBe(6.25)
    expect(zoomIn(7.9, 8)).toBe(8)
  })
})

describe('zoomOut', () => {
  it('decreases numeric scale by 0.25', () => {
    expect(zoomOut(1)).toBe(0.75)
    expect(zoomOut(1.5)).toBe(1.25)
    expect(zoomOut(2)).toBe(1.75)
  })

  it('uses fitScale when in fit mode and defaults to 1 without fitScale', () => {
    expect(zoomOut('fit')).toBe(0.75)
    expect(zoomOut('fit', 0.5)).toBe(0.25)
    expect(zoomOut('fit', 2)).toBe(1.75)
  })

  it('ignores fitScale for actual and numeric modes', () => {
    expect(zoomOut('actual')).toBe(0.75)
    expect(zoomOut('actual', 0.5)).toBe(0.75)
    expect(zoomOut(1.5, 0.5)).toBe(1.25)
  })

  it('clamps at 0.25x for standard scales and never zooms in when fitScale is below 0.25', () => {
    expect(zoomOut(0.25)).toBe(0.25)
    expect(zoomOut(0.35)).toBe(0.25)
    expect(zoomOut('fit', 0.1)).toBe(0.1)
    expect(zoomOut(0.15, 0.1)).toBe(0.1)
  })
})

describe('computeFitScale', () => {
  it('returns null for missing, zero, or negative dimensions and exhausted padding', () => {
    expect(computeFitScale(null, { w: 800, h: 600 })).toBeNull()
    expect(computeFitScale({ w: 100, h: 100 }, null)).toBeNull()
    expect(computeFitScale({ w: 0, h: 100 }, { w: 800, h: 600 })).toBeNull()
    expect(computeFitScale({ w: 100, h: -1 }, { w: 800, h: 600 })).toBeNull()
    expect(computeFitScale({ w: 100, h: 100 }, { w: 0, h: 600 })).toBeNull()
    expect(computeFitScale({ w: 100, h: 100 }, { w: 30, h: 30 }, 16)).toBeNull()
  })

  it('computes the uniform fit scale including values below 0.25 for large images', () => {
    expect(computeFitScale({ w: 2000, h: 1000 }, { w: 432, h: 460 }, {
      top: 44,
      right: 16,
      bottom: 16,
      left: 16,
    }))
      .toBeCloseTo(0.2, 6)
    expect(computeFitScale({ w: 400, h: 800 }, { w: 400, h: 400 }, 0)).toBe(0.5)
  })
})

describe('clampZoomScale', () => {
  it('clamps finite values into the range and falls back to minScale for non-finite values', () => {
    expect(clampZoomScale(1.5)).toBe(1.5)
    expect(clampZoomScale(0.05)).toBe(0.25)
    expect(clampZoomScale(12)).toBe(5)
    expect(clampZoomScale(0.1, 0.1, 5)).toBe(0.1)
    expect(clampZoomScale(Number.NaN, 0.25, 5)).toBe(0.25)
    expect(clampZoomScale(Number.POSITIVE_INFINITY, 0.25, 5)).toBe(0.25)
  })
})
