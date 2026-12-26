// Shared WCAG-contrast chart series tokens derived from each theme variant's
// Pele diagram palette (`--pele-*`), shared across live charts, Usage charts,
// and portable HTML exports.
//
// Keep this module free of `.css.ts` and `@tanstack/charts` imports so both
// Node tests and eagerly loaded components can import `chartSeriesColor`
// without pulling the lazy charting runtime into the main SPA chunk.

import type { ThemeVariant } from '~/styles/themes'
import { mixOklab, paletteColorToHex } from '~/styles/colorMath'
import { ensureContrast } from '~/styles/contrastPalette'

const CHART_SERIES_VAR_NAMES = [
  '--chart-series-1',
  '--chart-series-2',
  '--chart-series-3',
  '--chart-series-4',
  '--chart-series-5',
  '--chart-series-6',
  '--chart-series-7',
  '--chart-series-8',
] as const

export const CHART_SERIES_VARS: readonly string[] = CHART_SERIES_VAR_NAMES.map(name => `var(${name})`)

/**
 * Return the CSS variable expression for a chart series at `index`, wrapping
 * safely across all eight slots for both non-negative and negative indices.
 */
export function chartSeriesColor(index: number): string {
  const count = CHART_SERIES_VARS.length
  return CHART_SERIES_VARS[((index % count) + count) % count]!
}

const PREFERRED_PELE_SLOTS = [
  '--pele-accent',
  '--pele-series-3',
  '--pele-series-2',
  '--pele-critical',
  '--pele-series-1',
  '--pele-series-5',
  '--pele-series-6',
  '--pele-series-8',
] as const

const FALLBACK_PELE_SLOTS = [
  '--pele-series-7',
  '--pele-series-6',
  '--pele-series-2',
  '--pele-series-5',
  '--pele-series-1',
  '--pele-series-8',
  '--pele-series-3',
  '--pele-series-4',
  '--pele-critical',
  '--pele-accent',
] as const

const FALLBACK_MIX_PERCENTS = [38, 55, 25, 70] as const

function pickDistinctColor(
  preferred: string,
  used: ReadonlySet<string>,
  diagramVars: Readonly<Record<string, string>>,
  variant?: ThemeVariant,
): string {
  if (!used.has(preferred.toLowerCase()))
    return preferred

  for (const key of FALLBACK_PELE_SLOTS) {
    const candidate = diagramVars[key]
    if (candidate && !used.has(candidate.toLowerCase()))
      return candidate
  }

  if (variant) {
    const bg = paletteColorToHex(variant.palette['--background']!)
    const fg = paletteColorToHex(variant.palette['--foreground']!)
    const card = paletteColorToHex(variant.palette['--card']!)
    const anchors = [
      diagramVars['--pele-series-5'],
      diagramVars['--pele-series-6'],
      diagramVars['--pele-series-2'],
      diagramVars['--pele-critical'],
      diagramVars['--pele-series-3'],
      diagramVars['--pele-accent'],
      fg,
    ].filter((hex): hex is string => Boolean(hex))

    for (const pct of FALLBACK_MIX_PERCENTS) {
      for (const anchor of anchors) {
        if (anchor.toLowerCase() === preferred.toLowerCase())
          continue
        const candidate = ensureContrast(mixOklab(preferred, anchor, pct), fg, [bg, card], 4.5)
        if (!used.has(candidate.toLowerCase()))
          return candidate
      }
    }
  }

  return preferred
}

/**
 * Map a variant's contrast-checked `--pele-*` tokens to eight distinct
 * `--chart-series-1..8` colors, falling back to unused Pele slots or
 * contrast-verified OKLab mixes when a theme's primary/ANSI slots collide.
 *
 * Each property key is written as an explicit quoted string literal so static
 * CSS-variable checks (`noUndefinedCssVars.test.ts`) register every token.
 */
export function chartSeriesVarsFromDiagramVars(
  diagramVars: Readonly<Record<string, string>>,
  variant?: ThemeVariant,
): Record<string, string> {
  const used = new Set<string>()
  const resolved: string[] = []
  for (const key of PREFERRED_PELE_SLOTS) {
    const chosen = pickDistinctColor(diagramVars[key]!, used, diagramVars, variant)
    used.add(chosen.toLowerCase())
    resolved.push(chosen)
  }
  return {
    '--chart-series-1': resolved[0]!,
    '--chart-series-2': resolved[1]!,
    '--chart-series-3': resolved[2]!,
    '--chart-series-4': resolved[3]!,
    '--chart-series-5': resolved[4]!,
    '--chart-series-6': resolved[5]!,
    '--chart-series-7': resolved[6]!,
    '--chart-series-8': resolved[7]!,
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
