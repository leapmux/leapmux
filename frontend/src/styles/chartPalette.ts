// Shared WCAG-contrast chart series tokens derived from each theme variant's
// Pele diagram palette (`--pele-*`), shared across live charts, Usage charts,
// and portable HTML exports.
//
// Keep this module free of `.css.ts` and `@tanstack/charts` imports so both
// Node tests and eagerly loaded components can import `chartSeriesColor`
// without pulling the lazy charting runtime into the main SPA chunk.

import type { ThemeVariant } from '~/styles/themes'
import { diagramVarsForVariant } from '~/styles/diagramPalette'

export const CHART_SERIES_VAR_NAMES = [
  '--chart-series-1',
  '--chart-series-2',
  '--chart-series-3',
  '--chart-series-4',
  '--chart-series-5',
  '--chart-series-6',
  '--chart-series-7',
  '--chart-series-8',
] as const

export const CHART_SERIES_VARS = [
  'var(--chart-series-1)',
  'var(--chart-series-2)',
  'var(--chart-series-3)',
  'var(--chart-series-4)',
  'var(--chart-series-5)',
  'var(--chart-series-6)',
  'var(--chart-series-7)',
  'var(--chart-series-8)',
] as const

/**
 * Return the CSS variable expression for a chart series at `index`, wrapping
 * safely across all eight slots for both non-negative and negative indices.
 */
export function chartSeriesColor(index: number): string {
  const count = CHART_SERIES_VARS.length
  return CHART_SERIES_VARS[((index % count) + count) % count]!
}

/**
 * Map a variant's contrast-checked `--pele-*` tokens to `--chart-series-1..8`.
 *
 * Each property key is written as an explicit quoted string literal so static
 * CSS-variable checks (`noUndefinedCssVars.test.ts`) register every token.
 */
export function chartSeriesVarsFromDiagramVars(
  diagramVars: Readonly<Record<string, string>>,
): Record<string, string> {
  return {
    '--chart-series-1': diagramVars['--pele-accent']!,
    '--chart-series-2': diagramVars['--pele-series-3']!,
    '--chart-series-3': diagramVars['--pele-series-2']!,
    '--chart-series-4': diagramVars['--pele-critical']!,
    '--chart-series-5': diagramVars['--pele-series-1']!,
    '--chart-series-6': diagramVars['--pele-series-5']!,
    '--chart-series-7': diagramVars['--pele-series-6']!,
    '--chart-series-8': diagramVars['--pele-series-8']!,
  }
}

/**
 * Palette-indirected Usage chart tokens repeated on every theme variant rule
 * so nested `[data-theme]` subtrees re-evaluate them against the local palette.
 */
export const USAGE_CHART_SERIES_VARS = {
  '--usage-series-input': 'var(--chart-series-1)',
  '--usage-series-cache-read': 'var(--muted-foreground)',
  '--usage-series-cache-write': 'var(--chart-series-2)',
  '--usage-series-output': 'var(--chart-series-5)',
  '--usage-series-reasoning': 'var(--chart-series-6)',
  '--usage-pace-tick': 'var(--foreground)',
} as const

/** Compute concrete per-variant `--chart-series-1..8` hex colors for one theme variant. */
export function chartVarsForVariant(variant: ThemeVariant): Record<string, string> {
  return chartSeriesVarsFromDiagramVars(diagramVarsForVariant(variant))
}
