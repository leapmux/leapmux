// Domain-agnostic numeric axis scaling and formatting helpers shared across
// live charts and static SVG exports.
//
// Keep this module free of `.css.ts`, DOM, and domain-specific (`usage/`)
// imports so Node tests and all chart builders can import it directly.

const NICE_STEPS = [1, 1.2, 1.5, 2, 3, 5, 6, 9, 10] as const

const COMPACT_UNITS = [
  { divisor: 1e12, suffix: 'T' },
  { divisor: 1e9, suffix: 'B' },
  { divisor: 1e6, suffix: 'M' },
  { divisor: 1e3, suffix: 'k' },
] as const

/**
 * Round a positive upper bound up to a readable axis ceiling on a 1/1.2/1.5/2/3/5/6/9/10
 * decade ladder. Returns `0` for non-positive or non-finite inputs so empty or
 * all-hidden scales render a single `0` tick instead of duplicate `0, 0, 1, 1` ticks.
 */
export function niceAxisCeil(maxValue: number): number {
  if (!Number.isFinite(maxValue) || maxValue <= 0)
    return 0
  const exp = 10 ** Math.floor(Math.log10(maxValue))
  if (exp === 0 || !Number.isFinite(exp))
    return maxValue
  const fraction = maxValue / exp
  if (!Number.isFinite(fraction))
    return maxValue
  for (const step of NICE_STEPS) {
    if (fraction <= step) {
      const candidate = step * exp
      return Number.isFinite(candidate) ? candidate : maxValue
    }
  }
  const fallback = 10 * exp
  return Number.isFinite(fallback) ? fallback : maxValue
}

function formatWithCompactUnits(value: number, compactDecimals: number, thresholdFactor: number): string | undefined {
  const magnitude = Math.abs(value)
  if (magnitude >= 1e15 * thresholdFactor)
    return value.toExponential(1)
  for (const { divisor, suffix } of COMPACT_UNITS) {
    if (magnitude >= divisor * thresholdFactor) {
      const scaled = Number((value / divisor).toFixed(compactDecimals))
      if (Math.abs(scaled) < 1000)
        return `${scaled}${suffix}`
    }
  }
  return undefined
}

/**
 * Format a numeric axis tick label compactly (`k`, `M`, `B`, `T`, or scientific
 * notation outside `[1e-3, 1e15)`), preserving up to 2 fractional decimals on
 * `[1, 1000)` and 3 decimals on `[0.001, 1)` so auto-generated linear ticks
 * stay distinct without emitting `1000k` or collapsing small values to `0`.
 */
export function formatCompactAxisNumber(value: number): string {
  if (!Number.isFinite(value))
    return ''
  if (value === 0)
    return '0'
  const magnitude = Math.abs(value)
  if (magnitude < 0.001)
    return value.toExponential(1)
  const compact = formatWithCompactUnits(value, 1, 0.99995)
  if (compact !== undefined)
    return compact
  const rounded = Number(value.toFixed(magnitude < 1 ? 3 : 2))
  return rounded === 0 ? '0' : String(rounded)
}

/**
 * Format a numeric value for chart tooltips with higher precision than axis
 * ticks so fractional measurements (e.g. `1.25`, `0.0012`) and large figures
 * remain accurate on hover or keyboard focus.
 */
export function formatChartTooltipNumber(value: number): string {
  if (!Number.isFinite(value))
    return ''
  if (value === 0)
    return '0'
  const magnitude = Math.abs(value)
  if (magnitude < 0.0001 || magnitude >= 1e15 * 0.999995)
    return value.toExponential(2)
  const compact = formatWithCompactUnits(value, 2, 0.999995)
  if (compact !== undefined)
    return compact
  const rounded = Number(value.toFixed(magnitude < 1 ? 4 : 3))
  return rounded === 0 ? '0' : String(rounded)
}
