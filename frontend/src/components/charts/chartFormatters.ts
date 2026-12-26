// Domain-agnostic numeric axis scaling and formatting helpers shared across
// live charts and static SVG exports.
//
// Keep this module free of `.css.ts`, DOM, and domain-specific (`usage/`)
// imports so Node tests and all chart builders can import it directly.

const NICE_STEPS = [1, 1.2, 1.5, 2, 3, 5, 6, 9, 10] as const

/**
 * Round a positive upper bound up to a readable axis ceiling on a 1/1.2/1.5/2/3/5/6/9/10
 * decade ladder. Returns `0` for non-positive or non-finite inputs so empty or
 * all-hidden scales render a single `0` tick instead of duplicate `0, 0, 1, 1` ticks.
 */
export function niceAxisCeil(maxValue: number): number {
  if (!Number.isFinite(maxValue) || maxValue <= 0)
    return 0
  const exp = 10 ** Math.floor(Math.log10(maxValue))
  const fraction = maxValue / exp
  for (const step of NICE_STEPS) {
    if (fraction <= step)
      return step * exp
  }
  return 10 * exp
}

/**
 * Format a numeric value into a compact axis or tooltip label (`k`, `M`, `B`),
 * keeping two decimal places for sub-unit magnitudes and zero decimals otherwise.
 */
export function formatCompactAxisNumber(value: number): string {
  if (!Number.isFinite(value))
    return ''
  if (value === 0)
    return '0'
  const magnitude = Math.abs(value)
  if (magnitude >= 1e15)
    return value.toExponential(1)
  if (magnitude >= 1_000_000_000)
    return `${Number((value / 1_000_000_000).toFixed(1))}B`
  if (magnitude >= 1_000_000)
    return `${Number((value / 1_000_000).toFixed(1))}M`
  if (magnitude >= 1000)
    return `${Number((value / 1000).toFixed(1))}k`
  const rounded = Number(value.toFixed(magnitude < 1 ? 2 : 0))
  return rounded === 0 ? '0' : String(rounded)
}
