// Build-time derived `--pele-*` contrast palette for Mermaid diagrams.
//
// Pele styles rendered SVGs entirely through `--pele-*` CSS custom properties,
// so emitting concrete per-variant hex values into `~/styles/global.css.ts`
// lets every diagram follow UI theme switches with zero re-renders while
// meeting WCAG contrast floors across all 31 theme variants.

import type { ThemeVariant } from '~/styles/themes'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { computeDiagramPaletteVars } from './diagramPaletteCore'

export { ANSI_SERIES_SLOTS } from './diagramPaletteCore'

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

/** Compute concrete per-variant `--pele-*` hex colors for one theme variant. */
export function diagramVarsForVariant(variant: ThemeVariant): Record<string, string> {
  return computeDiagramPaletteVars({
    palette: variant.palette,
    terminal: variant.terminal,
    dangerTextForegroundMixPercent: DESIGN_TOKENS.derivedColors.dangerTextForegroundMixPercent,
  })
}
