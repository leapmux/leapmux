import { describe, expect, it } from 'vitest'
import {
  WARM_PRECISION_CHART_THEME,
  WARM_PRECISION_MOTION_TRANSITION,
  warmPrecisionEasing,
} from './chartThemeTokens'

describe('chartThemeTokens', () => {
  it('evaluates warmPrecisionEasing monotonically and clamps out-of-range and NaN inputs', () => {
    expect(warmPrecisionEasing(Number.NaN)).toBe(0)
    expect(warmPrecisionEasing(Number.NEGATIVE_INFINITY)).toBe(0)
    expect(warmPrecisionEasing(-0.5)).toBe(0)
    expect(warmPrecisionEasing(0)).toBe(0)
    expect(warmPrecisionEasing(1)).toBe(1)
    expect(warmPrecisionEasing(1.5)).toBe(1)
    expect(warmPrecisionEasing(Number.POSITIVE_INFINITY)).toBe(1)

    let previous = 0
    for (let step = 1; step < 20; step++) {
      const t = step / 20
      const y = warmPrecisionEasing(t)
      expect(Number.isFinite(y)).toBe(true)
      expect(y).toBeGreaterThan(previous)
      expect(y).toBeLessThan(1)
      previous = y
    }

    // Panel ease-out curve (0.32, 0.72, 0, 1) leads above linear at the midpoint.
    expect(warmPrecisionEasing(0.5)).toBeGreaterThan(0.5)
  })

  it('exposes CSS-variable Warm Precision theme and tween motion defaults', () => {
    expect(WARM_PRECISION_CHART_THEME.foreground).toBe('var(--foreground)')
    expect(WARM_PRECISION_CHART_THEME.muted).toBe('var(--muted-foreground)')
    expect(WARM_PRECISION_CHART_THEME.grid).toBe('var(--border)')
    expect(WARM_PRECISION_CHART_THEME.background).toBe('transparent')
    expect(WARM_PRECISION_CHART_THEME.palette).toHaveLength(8)

    expect(WARM_PRECISION_MOTION_TRANSITION.type).toBe('tween')
    expect(WARM_PRECISION_MOTION_TRANSITION.duration).toBeGreaterThan(0)
    expect(WARM_PRECISION_MOTION_TRANSITION.easing).toBe(warmPrecisionEasing)
  })
})
