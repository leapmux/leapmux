import { describe, expect, it } from 'vitest'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { contrast, mixOklab } from '~/styles/colorMath'
import { ANSI_SERIES_SLOTS, DIAGRAM_ROOT_STATIC_VARS, DIAGRAM_SURFACE_VARS, diagramVarsForVariant } from '~/styles/diagramPalette'
import { computeDiagramPaletteVars, renderSiteDiagramPaletteCss } from '~/styles/diagramPaletteCore'
import { ALL_VARIANTS, DEFAULT_THEME_ID, paletteColorToHex, resolveVariant, themeById } from '~/styles/themes'
import rawDesignTokens from '../../../contracts/design-tokens.json'
import rawThemeDefault from '../../../contracts/theme-default.json'

const HEX_COLOR_RE = /^#[0-9a-f]{6}$/i

const REQUIRED_SURFACE_KEYS = [
  '--pele-bg',
  '--pele-fg',
  '--pele-surface',
  '--pele-surface-alt',
] as const

const REQUIRED_ROOT_STATIC_KEYS = [
  '--pele-font',
  '--pele-font-mono',
  '--pele-radius',
  '--pele-fg-on-light',
  '--pele-fg-on-dark',
] as const

const REQUIRED_DERIVED_KEYS = [
  '--pele-muted',
  '--pele-line',
  '--pele-border',
  '--pele-accent',
  '--pele-critical',
  '--pele-error',
  '--pele-series-1',
  '--pele-series-2',
  '--pele-series-3',
  '--pele-series-4',
  '--pele-series-5',
  '--pele-series-6',
  '--pele-series-7',
  '--pele-series-8',
] as const

describe('diagramPalette', () => {
  it('declares every static Pele token and eight ANSI series slots', () => {
    expect(ANSI_SERIES_SLOTS).toHaveLength(8)
    for (const key of REQUIRED_SURFACE_KEYS)
      expect(DIAGRAM_SURFACE_VARS[key], `missing surface token ${key}`).toBeTruthy()
    for (const key of REQUIRED_ROOT_STATIC_KEYS)
      expect(DIAGRAM_ROOT_STATIC_VARS[key], `missing root static token ${key}`).toBeTruthy()
  })

  it('meets contrast floors and emits concrete hex values across all 31 variants', () => {
    expect(ALL_VARIANTS.length).toBe(31)

    for (const variant of ALL_VARIANTS) {
      const vars = diagramVarsForVariant(variant)
      const bg = paletteColorToHex(variant.palette['--background']!)
      const fg = paletteColorToHex(variant.palette['--foreground']!)
      const card = paletteColorToHex(variant.palette['--card']!)
      const mutedSurface = paletteColorToHex(variant.palette['--muted']!)
      const danger = paletteColorToHex(variant.palette['--danger']!)

      for (const key of REQUIRED_DERIVED_KEYS) {
        expect(vars[key], `${variant.id}: ${key} must be a 6-digit hex color`).toMatch(HEX_COLOR_RE)
      }

      for (const token of ['--pele-muted', '--pele-line'] as const) {
        expect(contrast(vars[token]!, bg), `${variant.id}: ${token} on --background`).toBeGreaterThanOrEqual(4.5)
        expect(contrast(vars[token]!, card), `${variant.id}: ${token} on --card`).toBeGreaterThanOrEqual(4.5)
      }

      for (const [surfaceName, surface] of [
        ['--background', bg],
        ['--card', card],
        ['--muted', mutedSurface],
      ] as const) {
        expect(contrast(vars['--pele-border']!, surface), `${variant.id}: --pele-border on ${surfaceName}`).toBeGreaterThanOrEqual(3.0)
      }

      expect(contrast(vars['--pele-accent']!, bg), `${variant.id}: --pele-accent on --background`).toBeGreaterThanOrEqual(4.5)
      expect(contrast(vars['--pele-accent']!, card), `${variant.id}: --pele-accent on --card`).toBeGreaterThanOrEqual(4.5)
      expect(contrast(vars['--pele-critical']!, bg), `${variant.id}: --pele-critical on --background`).toBeGreaterThanOrEqual(4.5)
      expect(contrast(vars['--pele-critical']!, card), `${variant.id}: --pele-critical on --card`).toBeGreaterThanOrEqual(4.5)

      const expectedError = mixOklab(danger, fg, DESIGN_TOKENS.derivedColors.dangerTextForegroundMixPercent)
      expect(vars['--pele-error'], `${variant.id}: --pele-error`).toBe(expectedError)

      for (let i = 1; i <= 8; i++) {
        const key = `--pele-series-${i}`
        expect(contrast(vars[key]!, bg), `${variant.id}: ${key} on --background`).toBeGreaterThanOrEqual(4.5)
        expect(contrast(vars[key]!, card), `${variant.id}: ${key} on --card`).toBeGreaterThanOrEqual(4.5)
      }
    }
  })

  it('matches default theme variants and emits valid light and dark site CSS from raw JSON contracts', () => {
    const dangerMix = rawDesignTokens.derivedColors.dangerTextForegroundMixPercent
    const lightVars = computeDiagramPaletteVars({
      palette: rawThemeDefault.light,
      terminal: rawThemeDefault.terminal.light,
      dangerTextForegroundMixPercent: dangerMix,
    })
    const darkVars = computeDiagramPaletteVars({
      palette: rawThemeDefault.dark,
      terminal: rawThemeDefault.terminal.dark,
      dangerTextForegroundMixPercent: dangerMix,
    })

    const defaultTheme = themeById(DEFAULT_THEME_ID)
    expect(lightVars).toEqual(diagramVarsForVariant(resolveVariant(defaultTheme, undefined, 'light')))
    expect(darkVars).toEqual(diagramVarsForVariant(resolveVariant(defaultTheme, undefined, 'dark')))

    const css = renderSiteDiagramPaletteCss(rawThemeDefault, dangerMix)
    const rootBlock = /:root\s*\{([^}]*)\}/.exec(css)?.[1]
    const darkBlock = /\.dark\s*\{([^}]*)\}/.exec(css)?.[1]
    expect(rootBlock, 'expected :root block').toBeDefined()
    expect(darkBlock, 'expected .dark block').toBeDefined()

    for (const staticLine of [
      '--pele-bg: var(--lm-theme-background);',
      '--pele-fg: var(--lm-theme-foreground);',
      '--pele-surface: var(--lm-theme-card);',
      '--pele-surface-alt: var(--lm-theme-muted);',
      '--pele-font: var(--hx-font-sans);',
      '--pele-font-mono: var(--hx-font-mono);',
      '--pele-radius: var(--lm-radius-medium);',
      '--pele-fg-on-light: #000000;',
      '--pele-fg-on-dark: #ffffff;',
    ]) {
      expect(rootBlock).toContain(staticLine)
    }

    for (const key of REQUIRED_DERIVED_KEYS) {
      expect(rootBlock).toContain(`${key}: ${lightVars[key]};`)
      expect(darkBlock).toContain(`${key}: ${darkVars[key]};`)
    }
  })
})
