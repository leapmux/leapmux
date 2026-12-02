// Framework-free `--pele-*` contrast palette derivation for Mermaid diagrams.
//
// Imported by both `frontend/src/styles/diagramPalette.ts` (app themes) and
// `scripts/prepare-site-diagrams.mjs` (documentation site CSS), so relative
// imports only and zero generated-contract or SolidJS dependencies.

import { contrast, mixOklab, paletteColorToHex } from './colorMath'

/** The eight ANSI palette slots mapped onto `--pele-series-1` through `--pele-series-8`. */
export const ANSI_SERIES_SLOTS = [
  'blue',
  'green',
  'yellow',
  'red',
  'magenta',
  'cyan',
  'brightBlue',
  'brightYellow',
] as const

export type AnsiSeriesSlot = (typeof ANSI_SERIES_SLOTS)[number]

export interface DiagramPaletteInput {
  palette: Readonly<Record<string, string>>
  terminal: Readonly<Record<AnsiSeriesSlot, string>>
  dangerTextForegroundMixPercent: number
}

export interface SiteThemeContract {
  light: Readonly<Record<string, string>>
  dark: Readonly<Record<string, string>>
  terminal: {
    light: Readonly<Record<string, string>>
    dark: Readonly<Record<string, string>>
  }
}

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
 * Compute concrete per-variant `--pele-*` hex colors from raw palette and
 * ANSI terminal maps.
 *
 * Every `--pele-*` key is written as an explicit quoted property so static
 * CSS-variable checks (`noUndefinedCssVars.test.ts`) register all of them.
 */
export function computeDiagramPaletteVars(input: DiagramPaletteInput): Record<string, string> {
  const { palette, terminal, dangerTextForegroundMixPercent } = input
  const bg = paletteColorToHex(palette['--background']!)
  const fg = paletteColorToHex(palette['--foreground']!)
  const card = paletteColorToHex(palette['--card']!)
  const mutedSurface = paletteColorToHex(palette['--muted']!)
  const mutedFg = paletteColorToHex(palette['--muted-foreground']!)
  const inputColor = paletteColorToHex(palette['--input']!)
  const primary = paletteColorToHex(palette['--primary']!)
  const danger = paletteColorToHex(palette['--danger']!)

  const muted = ensureContrast(mutedFg, fg, [bg, card], 4.5)
  const border = ensureContrast(inputColor, fg, [bg, card, mutedSurface], 3.0)
  const accent = ensureContrast(primary, fg, [bg, card], 4.5)
  const critical = ensureContrast(danger, fg, [bg, card], 4.5)
  const error = mixOklab(danger, fg, dangerTextForegroundMixPercent)

  const series = ANSI_SERIES_SLOTS.map(slot => ensureContrast(terminal[slot]!, fg, [bg, card], 4.5))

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

const SITE_DIAGRAM_ROOT_STATIC_VARS: readonly (readonly [string, string])[] = [
  ['--pele-bg', 'var(--lm-theme-background)'],
  ['--pele-fg', 'var(--lm-theme-foreground)'],
  ['--pele-surface', 'var(--lm-theme-card)'],
  ['--pele-surface-alt', 'var(--lm-theme-muted)'],
  ['--pele-font', 'var(--hx-font-sans)'],
  ['--pele-font-mono', 'var(--hx-font-mono)'],
  ['--pele-radius', 'var(--lm-radius-medium)'],
  ['--pele-fg-on-light', '#000000'],
  ['--pele-fg-on-dark', '#ffffff'],
]

/**
 * Emit the documentation site's `:root` and `.dark` `--pele-*` CSS rules from
 * `contracts/theme-default.json` and `contracts/design-tokens.json`.
 */
export function renderSiteDiagramPaletteCss(
  themeContract: SiteThemeContract,
  dangerTextForegroundMixPercent: number,
): string {
  const lightVars = computeDiagramPaletteVars({
    palette: themeContract.light,
    terminal: themeContract.terminal.light,
    dangerTextForegroundMixPercent,
  })
  const darkVars = computeDiagramPaletteVars({
    palette: themeContract.dark,
    terminal: themeContract.terminal.dark,
    dangerTextForegroundMixPercent,
  })

  const rootLines = [
    ...SITE_DIAGRAM_ROOT_STATIC_VARS.map(([key, value]) => `  ${key}: ${value};`),
    ...Object.entries(lightVars).map(([key, value]) => `  ${key}: ${value};`),
  ]
  const darkLines = Object.entries(darkVars).map(([key, value]) => `  ${key}: ${value};`)

  return [
    '/* Generated by scripts/prepare-site-diagrams.mjs from contracts/theme-default.json and contracts/design-tokens.json. */',
    ':root {',
    ...rootLines,
    '}',
    '',
    '.dark {',
    ...darkLines,
    '}',
    '',
  ].join('\n')
}
