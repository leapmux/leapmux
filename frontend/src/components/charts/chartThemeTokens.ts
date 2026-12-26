// Pure Warm Precision chart theme tokens and easing curve.
//
// Keep this module free of `.css.ts`, DOM, motion, and tooltip imports so both
// Node unit tests and DOM-free static SVG export can import it safely.

import type { ChartMotionTweenTransition, ChartTheme } from '@tanstack/charts'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { CHART_SERIES_VARS } from '~/styles/chartPalette'

/** Warm Precision theme passed to every live and exported chart definition. */
export const WARM_PRECISION_CHART_THEME: ChartTheme = {
  foreground: 'var(--foreground)',
  muted: 'var(--muted-foreground)',
  grid: 'var(--border)',
  background: 'transparent',
  palette: CHART_SERIES_VARS,
}

// Cubic-bezier control points matching `DESIGN_TOKENS.motion.easingPanel`
// (`cubic-bezier(0.32, 0.72, 0, 1)`).
const P1X = 0.32
const P1Y = 0.72
const P2X = 0
const P2Y = 1

const CX = 3 * P1X
const BX = 3 * (P2X - P1X) - CX
const AX = 1 - CX - BX

const CY = 3 * P1Y
const BY = 3 * (P2Y - P1Y) - CY
const AY = 1 - CY - BY

function sampleCurveX(u: number): number {
  return ((AX * u + BX) * u + CX) * u
}

function sampleCurveY(u: number): number {
  return ((AY * u + BY) * u + CY) * u
}

function sampleCurveDerivativeX(u: number): number {
  return (3 * AX * u + 2 * BX) * u + CX
}

/**
 * Evaluate the Warm Precision panel cubic-bezier `(0.32, 0.72, 0, 1)` at
 * progress `t` in `[0, 1]`.
 */
export function warmPrecisionEasing(t: number): number {
  if (Number.isNaN(t) || t <= 0)
    return 0
  if (t >= 1)
    return 1

  let u = t
  for (let i = 0; i < 6; i++) {
    const err = sampleCurveX(u) - t
    if (Math.abs(err) < 1e-6)
      return sampleCurveY(u)
    const slope = sampleCurveDerivativeX(u)
    if (Math.abs(slope) < 1e-6)
      break
    const next = u - err / slope
    if (next < 0 || next > 1)
      break
    u = next
  }

  let lo = 0
  let hi = 1
  u = t
  for (let i = 0; i < 16; i++) {
    const x = sampleCurveX(u)
    if (Math.abs(x - t) < 1e-6)
      break
    if (t > x)
      lo = u
    else
      hi = u
    u = (lo + hi) * 0.5
  }
  return sampleCurveY(u)
}

/** Shared Warm Precision tween transition for keyed chart motion. */
export const WARM_PRECISION_MOTION_TRANSITION: ChartMotionTweenTransition = {
  type: 'tween',
  duration: DESIGN_TOKENS.motion.drawerMs,
  easing: warmPrecisionEasing,
}
