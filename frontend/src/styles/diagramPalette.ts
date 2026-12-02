// Build-time derived `--pele-*` contrast palette for Mermaid diagrams.
//
// Pele styles rendered SVGs entirely through `--pele-*` CSS custom properties,
// so emitting concrete per-variant hex values into `global.css.ts` lets every
// diagram follow UI theme switches with zero re-renders while meeting WCAG
// contrast floors across all 31 theme variants.

import type { AnsiPalette, ThemeVariant } from '~/styles/themes'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { contrast, mixOklab } from '~/styles/colorMath'
import { paletteColorToHex } from '~/styles/themes'

/** The eight terminal ANSI slots mapped onto `--pele-series-1` through `--pele-series-8`. */
export const ANSI_SERIES_SLOTS: readonly (keyof AnsiPalette)[] = [
  'blue',
  'green',
  'yellow',
  'red',
  'magenta',
  'cyan',
  'brightBlue',
  'brightYellow',
] as const

/**
 * Palette-indirected Pele surface and foreground tokens repeated on every
 * theme variant rule so nested `[data-theme]` subtrees re-evaluate them
 * against the local subtree palette.
 */
export const DIAGRAM_SURFACE_VARS = {
  '--pele-bg': 'var(--background)',
  '--pele-fg': 'var(--foreground)',
  '--pele-surface': 'var(--card)',
  '--pele-surface-alt': 'var(--muted)',
} as const

/**
 * Variant-independent Pele CSS custom properties referring to root LeapMux
 * tokens, emitted once on `html`.
 */
export const DIAGRAM_ROOT_STATIC_VARS = {
  '--pele-font': 'var(--font-sans)',
  '--pele-font-mono': 'var(--font-mono)',
  '--pele-radius': 'var(--radius-medium)',
  '--pele-fg-on-light': '#000000',
  '--pele-fg-on-dark': '#ffffff',
} as const

/**
 * Mix `base` toward `target` in OKLab in 2% steps until the result meets
 * `minContrast` against every surface in `surfaces`. Always returns `#rrggbb`.
 */
function ensureContrast(
  base: string,
  target: string,
  surfaces: readonly string[],
  minContrast: number,
): string {
  const baseHex = paletteColorToHex(base)
  const targetHex = paletteColorToHex(target)
  const passes = (color: string) =>
    surfaces.every(surface => contrast(color, surface) >= minContrast)

  if (passes(baseHex))
    return baseHex

  for (let pct = 2; pct <= 100; pct += 2) {
    const mixed = mixOklab(baseHex, targetHex, pct)
    if (passes(mixed))
      return mixed
  }
  return targetHex
}

/**
 * Compute concrete per-variant `--pele-*` hex colors for one theme variant.
 *
 * Every `--pele-*` key is written as an explicit quoted property so static
 * CSS-variable checks (`noUndefinedCssVars.test.ts`) register all of them.
 */
export function diagramVarsForVariant(variant: ThemeVariant): Record<string, string> {
  const { palette, terminal } = variant
  const bg = paletteColorToHex(palette['--background']!)
  const fg = paletteColorToHex(palette['--foreground']!)
  const card = paletteColorToHex(palette['--card']!)
  const mutedSurface = paletteColorToHex(palette['--muted']!)
  const mutedFg = paletteColorToHex(palette['--muted-foreground']!)
  const input = paletteColorToHex(palette['--input']!)
  const primary = paletteColorToHex(palette['--primary']!)
  const danger = paletteColorToHex(palette['--danger']!)

  const muted = ensureContrast(mutedFg, fg, [bg, card], 4.5)
  const border = ensureContrast(input, fg, [bg, card, mutedSurface], 3.0)
  const accent = ensureContrast(primary, fg, [bg, card], 4.5)
  const critical = ensureContrast(danger, fg, [bg, card], 4.5)
  const error = mixOklab(danger, fg, DESIGN_TOKENS.derivedColors.dangerTextForegroundMixPercent)

  const series = ANSI_SERIES_SLOTS.map(slot => ensureContrast(terminal[slot], fg, [bg, card], 4.5))

  return {
    '--pele-muted': muted,
    '--pele-line': muted,
    '--pele-border': border,
    '--pele-accent': accent,
    '--pele-critical': critical,
    '--pele-error': error,
    '--pele-series-1': series[0]!,
    '--pele-series-2': series[1]!,
    '--pele-series-3': series[2]!,
    '--pele-series-4': series[3]!,
    '--pele-series-5': series[4]!,
    '--pele-series-6': series[5]!,
    '--pele-series-7': series[6]!,
    '--pele-series-8': series[7]!,
  }
}
