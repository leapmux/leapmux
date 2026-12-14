import { describe, expect, it } from 'vitest'
import {
  clampPanCoords,
  clampZoomScale,
  computeFitScale,
  effectiveZoomRange,
  normalizeWheelDelta,
  readDevicePixelRatio,
  wheelZoomScale,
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

  it('falls back safely when fitScale or numeric mode is non-finite or non-positive', () => {
    expect(zoomLabel('fit', Number.NaN)).toBe('Fit')
    expect(zoomLabel('fit', Number.POSITIVE_INFINITY)).toBe('Fit')
    expect(zoomLabel('fit', 0)).toBe('Fit')
    expect(zoomLabel('fit', -0.5)).toBe('Fit')
    expect(zoomLabel(Number.NaN)).toBe('Fit')
    expect(zoomLabel(Number.POSITIVE_INFINITY)).toBe('Fit')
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

  it('guards non-finite or non-positive fitScale and non-finite numeric scales', () => {
    expect(zoomIn('fit', 0)).toBe(1.25)
    expect(zoomIn('fit', -0.5)).toBe(1.25)
    expect(zoomIn('fit', Number.NaN)).toBe(1.25)
    expect(zoomIn('fit', Number.POSITIVE_INFINITY)).toBe(1.25)
    expect(zoomIn(Number.NaN)).toBe(1.25)
    expect(zoomOut('fit', Number.NaN)).toBe(0.75)
    expect(zoomOut(Number.NaN)).toBe(0.75)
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
    expect(computeFitScale({ w: Number.NaN, h: 100 }, { w: 400, h: 300 })).toBeNull()
    expect(computeFitScale({ w: Number.POSITIVE_INFINITY, h: Number.POSITIVE_INFINITY }, { w: 400, h: 300 })).toBeNull()
    expect(computeFitScale({ w: 100, h: 100 }, { w: Number.NaN, h: 300 })).toBeNull()
    expect(computeFitScale({ w: 100, h: 100 }, { w: Number.POSITIVE_INFINITY, h: 300 })).toBeNull()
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

  it('treats non-finite numeric or per-axis padding edges as zero on the affected axis', () => {
    for (const badPadding of [
      Number.NaN,
      Number.POSITIVE_INFINITY,
      Number.NEGATIVE_INFINITY,
    ])
      expect(computeFitScale({ w: 200, h: 100 }, { w: 400, h: 200 }, badPadding)).toBe(2)

    // Non-finite right edge zeros padX (availW = 400) while keeping finite padY = 20 (availH = 180).
    expect(computeFitScale({ w: 200, h: 100 }, { w: 400, h: 200 }, {
      top: 10,
      right: Number.NaN,
      bottom: 10,
      left: 10,
    })).toBeCloseTo(1.8, 6)

    // Non-finite top edge zeros padY (availH = 200) while keeping finite padX = 32 (availW = 368).
    expect(computeFitScale({ w: 200, h: 100 }, { w: 400, h: 200 }, {
      top: Number.POSITIVE_INFINITY,
      right: 16,
      bottom: 16,
      left: 16,
    })).toBeCloseTo(1.84, 6)
  })

  it('returns null when scale division overflows to Infinity or underflows to zero', () => {
    expect(computeFitScale({ w: 1e-308, h: 1e-308 }, { w: 1e308, h: 1e308 })).toBeNull()
    expect(computeFitScale({ w: 1e308, h: 1e308 }, { w: 1e-308, h: 1e-308 })).toBeNull()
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

describe('effectiveZoomRange', () => {
  it('returns default [0.25, 5] when fitScale is absent, non-positive, or non-finite', () => {
    for (const bad of [
      undefined,
      null,
      0,
      -0.5,
      Number.NaN,
      Number.POSITIVE_INFINITY,
    ])
      expect(effectiveZoomRange(bad)).toEqual({ min: 0.25, max: 5 })
  })

  it('widens min or max to include valid out-of-range fitScale values', () => {
    expect(effectiveZoomRange(1)).toEqual({ min: 0.25, max: 5 })
    expect(effectiveZoomRange(0.08)).toEqual({ min: 0.08, max: 5 })
    expect(effectiveZoomRange(8)).toEqual({ min: 0.25, max: 8 })
  })

  it('caps max scale for large images on high-DPI displays so the scaled backing store stays capped', () => {
    // 2880x1800 Retina screenshot on a 3x iOS display: 5x would exceed 43,000x27,000 device px (~4.6 GB).
    const iosRetina = effectiveZoomRange(0.12, { w: 2880, h: 1800 }, 3)
    expect(iosRetina.min).toBeCloseTo(0.12, 4)
    expect(iosRetina.max).toBeLessThan(1)
    expect(iosRetina.max).toBeGreaterThan(0.5)
    expect(2880 * iosRetina.max * 3).toBeLessThanOrEqual(8192 + 1)
    expect((2880 * iosRetina.max * 3) * (1800 * iosRetina.max * 3)).toBeLessThanOrEqual(25_000_000 + 1)

    // Small images keep full 5x zoom even on 3x displays.
    expect(effectiveZoomRange(0.5, { w: 300, h: 200 }, 3)).toEqual({ min: 0.25, max: 5 })

    // fitScale always stays reachable even if an image already exceeds the backing-store budget.
    const huge = effectiveZoomRange(0.05, { w: 8192, h: 8192 }, 3)
    expect(huge.min).toBeCloseTo(0.05, 4)
    expect(huge.max).toBeGreaterThanOrEqual(0.05)
    expect(huge.max).toBeLessThan(0.35)

    // Invalid contentSize or sub-1/non-finite DPR falls back safely.
    expect(effectiveZoomRange(0.5, { w: 0, h: 100 }, 3)).toEqual({ min: 0.25, max: 5 })
    expect(effectiveZoomRange(0.5, { w: -10, h: 200 }, 3)).toEqual({ min: 0.25, max: 5 })
    expect(effectiveZoomRange(0.5, { w: Number.NaN, h: 100 }, 3)).toEqual({ min: 0.25, max: 5 })
    expect(effectiveZoomRange(0.12, { w: 2880, h: 1800 }, 0)).toEqual(effectiveZoomRange(0.12, { w: 2880, h: 1800 }, 1))
    expect(effectiveZoomRange(0.12, { w: 2880, h: 1800 }, Number.NaN)).toEqual(effectiveZoomRange(0.12, { w: 2880, h: 1800 }, 1))

    // Extreme dimensions whose w*h*dpr*dpr overflows float64 must still cap max to floor rather than returning ZOOM_MAX (5).
    const overflow = effectiveZoomRange(0.1, { w: 1e160, h: 1e160 }, 2)
    expect(overflow).toEqual({ min: 0.1, max: 0.1 })

    // Dual-layer stages (such as swipe/overlay compare) split the pixel budget across both stacked layers.
    const single = effectiveZoomRange(0.12, { w: 2000, h: 1500 }, 3, 1)
    const dual = effectiveZoomRange(0.12, { w: 2000, h: 1500 }, 3, 2)
    expect(dual.max).toBeLessThan(single.max)
    expect(2 * (2000 * dual.max * 3) * (1500 * dual.max * 3)).toBeLessThanOrEqual(25_000_000 + 1)
    expect(effectiveZoomRange(0.12, { w: 2000, h: 1500 }, 3, 0)).toEqual(single)
    expect(effectiveZoomRange(0.12, { w: 2000, h: 1500 }, 3, Number.NaN)).toEqual(single)
  })

  it('caps zoomIn and zoomOut to the high-DPI backing-store max and clamps readDevicePixelRatio', () => {
    const range = effectiveZoomRange(0.12, { w: 2880, h: 1800 }, 3)
    const { max } = range
    expect(zoomIn(0.6, 0.12, { w: 2880, h: 1800 }, 3)).toBeCloseTo(max, 4)
    expect(zoomOut(max, 0.12, { w: 2880, h: 1800 }, 3)).toBeLessThan(max)
    // Zooming out from 'actual' when max < 1 must step down below max on the very first click.
    const outFromActual = zoomOut('actual', 0.12, { w: 2880, h: 1800 }, 3)
    expect(typeof outFromActual).toBe('number')
    expect(outFromActual as number).toBeLessThan(max - 0.1)
    // Label for 'actual' reflects the capped scale when zoomRange.max < 1.
    expect(zoomLabel('actual', 0.12, range)).toBe(`${Math.round(max * 100)}%`)

    const originalDpr = globalThis.window?.devicePixelRatio
    const hadWindow = 'window' in globalThis
    if (!hadWindow) {
      expect(readDevicePixelRatio()).toBe(1)
    }
    else {
      try {
        Object.defineProperty(window, 'devicePixelRatio', { configurable: true, value: 3 })
        expect(readDevicePixelRatio()).toBe(3)
        Object.defineProperty(window, 'devicePixelRatio', { configurable: true, value: 0.5 })
        expect(readDevicePixelRatio()).toBe(1)
        Object.defineProperty(window, 'devicePixelRatio', { configurable: true, value: Number.NaN })
        expect(readDevicePixelRatio()).toBe(1)
      }
      finally {
        Object.defineProperty(window, 'devicePixelRatio', { configurable: true, value: originalDpr })
      }
    }
  })
})

describe('normalizeWheelDelta', () => {
  it('normalizes pixel, line, and page wheel modes and guards non-finite deltas', () => {
    expect(normalizeWheelDelta(100, 0)).toBe(100)
    expect(normalizeWheelDelta(3, 1)).toBe(48)
    expect(normalizeWheelDelta(1, 2)).toBe(400)
    expect(normalizeWheelDelta(1, 2, 600)).toBe(600)
    expect(normalizeWheelDelta(1, 2, 0)).toBe(400)
    expect(normalizeWheelDelta(1, 2, -50)).toBe(400)
    expect(normalizeWheelDelta(Number.NaN, 0)).toBe(0)
    expect(normalizeWheelDelta(Number.POSITIVE_INFINITY, 1)).toBe(0)
    expect(normalizeWheelDelta(1, 2, Number.POSITIVE_INFINITY)).toBe(400)
    expect(normalizeWheelDelta(1, 2, Number.NaN)).toBe(400)
  })
})

describe('wheelZoomScale', () => {
  it('scales symmetrically on discrete mouse-wheel notches, caps extreme deltas, and clamps limits', () => {
    const down = wheelZoomScale(1, 120, 0)
    const up = wheelZoomScale(1, -120, 0)
    expect(down).toBeCloseTo(Math.exp(-120 * 0.0025), 6)
    expect(down * up).toBeCloseTo(1, 6)
    expect(down).toBeGreaterThan(0.5)

    // Extreme deltaY caps at 240px per event instead of collapsing straight to minScale.
    expect(wheelZoomScale(1, 5000, 0)).toBeCloseTo(wheelZoomScale(1, 240, 0), 6)
    // Line-mode wheel notch (`deltaMode = 1`) scales via line height.
    expect(wheelZoomScale(1, 3, 1)).toBeCloseTo(wheelZoomScale(1, 48, 0), 6)
    // Clamps to supplied [minScale, maxScale].
    expect(wheelZoomScale(0.26, 240, 0, 0.25, 5)).toBe(0.25)
    expect(wheelZoomScale(4.9, -240, 0, 0.25, 5)).toBe(5)
  })
})

describe('clampPanCoords', () => {
  it('leaves pan untouched for unmeasured viewports, invalid scale, or exhausted padding', () => {
    const pan = { x: 9999, y: -9999 }
    expect(clampPanCoords(pan, 1, { w: 400, h: 200 }, null)).toBe(pan)
    expect(clampPanCoords(pan, 1, { w: 400, h: 200 }, { w: 0, h: 300 })).toBe(pan)
    expect(clampPanCoords(pan, 0, { w: 400, h: 200 }, { w: 400, h: 300 })).toBe(pan)
    expect(clampPanCoords(pan, -1, { w: 400, h: 200 }, { w: 400, h: 300 })).toBe(pan)
    expect(clampPanCoords(pan, Number.NaN, { w: 400, h: 200 }, { w: 400, h: 300 })).toBe(pan)
    expect(clampPanCoords(pan, Number.POSITIVE_INFINITY, { w: 400, h: 200 }, { w: 400, h: 300 })).toBe(pan)
    expect(clampPanCoords(pan, 1, { w: 400, h: 200 }, { w: 30, h: 30 }, 16)).toBe(pan)
  })

  it('clamps extreme positive and negative pans while keeping content reachable across scales and padding', () => {
    // Stage is 400x400 after asymmetric padding (432-32, 460-60); content 200x100 at scale 2 -> 400x200.
    // keepX = min(48, 200, 200) = 48 -> maxPanX = ((400 + 400) / 2 - 48) / 2 = 176.
    // keepY = min(48, 100, 200) = 48 -> maxPanY = ((400 + 200) / 2 - 48) / 2 = 126.
    const padding = {
      top: 44,
      right: 16,
      bottom: 16,
      left: 16,
    }
    expect(clampPanCoords({ x: 5000, y: -5000 }, 2, { w: 200, h: 100 }, { w: 432, h: 460 }, padding)).toEqual({
      x: 176,
      y: -126,
    })

    // Null contentSize falls back to stage dimensions; tiny stage clamps keepX/keepY to half dimension.
    expect(clampPanCoords({ x: 500, y: -500 }, 1, null, { w: 40, h: 40 }, 0)).toEqual({
      x: 20,
      y: -20,
    })

    // Non-finite pan coordinates recover to 0 (NaN) or clamp to limits (Infinity), and non-finite viewport leaves pan untouched.
    expect(clampPanCoords({ x: Number.NaN, y: Number.POSITIVE_INFINITY }, 1, { w: 200, h: 100 }, { w: 400, h: 400 }, 0)).toEqual({
      x: 0,
      y: 202,
    })
    expect(clampPanCoords({ x: Number.NEGATIVE_INFINITY, y: Number.NaN }, 1, { w: 200, h: 100 }, { w: 400, h: 400 }, 0)).toEqual({
      x: -252,
      y: 0,
    })
    const finitePan = { x: 50, y: -50 }
    expect(clampPanCoords(finitePan, 1, { w: 200, h: 100 }, { w: Number.NaN, h: 400 }, 0)).toBe(finitePan)
  })

  it('handles non-finite padding and per-axis invalid content sizes safely', () => {
    for (const badPadding of [
      Number.NaN,
      Number.POSITIVE_INFINITY,
      Number.NEGATIVE_INFINITY,
    ]) {
      expect(clampPanCoords({ x: 5000, y: -5000 }, 1, { w: 200, h: 100 }, { w: 400, h: 400 }, badPadding)).toEqual({
        x: 252,
        y: -202,
      })
    }

    expect(clampPanCoords({ x: 5000, y: -5000 }, 1, { w: 200, h: 100 }, { w: 400, h: 400 }, {
      top: 10,
      right: Number.NaN,
      bottom: 10,
      left: 10,
    })).toEqual({
      x: 252,
      y: -192,
    })

    expect(clampPanCoords({ x: 5000, y: -5000 }, 1, { w: 200, h: 100 }, { w: 400, h: 400 }, {
      top: Number.POSITIVE_INFINITY,
      right: 16,
      bottom: 16,
      left: 16,
    })).toEqual({
      x: 236,
      y: -202,
    })

    // Per-axis non-finite or non-positive contentSize falls back to stage dimension on the invalid axis only.
    expect(clampPanCoords({ x: 5000, y: -5000 }, 1, { w: Number.NaN, h: 100 }, { w: 400, h: 400 }, 0)).toEqual({
      x: 352,
      y: -202,
    })
    expect(clampPanCoords({ x: 5000, y: -5000 }, 1, { w: 0, h: -10 }, { w: 400, h: 400 }, 0)).toEqual({
      x: 352,
      y: -352,
    })
    expect(clampPanCoords({ x: 5000, y: -5000 }, 1, { w: Number.POSITIVE_INFINITY, h: 100 }, { w: 400, h: 400 }, 0)).toEqual({
      x: 352,
      y: -202,
    })
  })
})
