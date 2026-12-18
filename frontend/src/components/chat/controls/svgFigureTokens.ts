import type { ThemeVariant } from '~/styles/themes'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { uint8ArrayToBase64 } from '~/lib/base64'
import { mixOklab, paletteColorToHex } from '~/styles/colorMath'
import { diagramVarsForVariant } from '~/styles/diagramPalette'

/**
 * The figure tokens of an SVG picture: the colours that Oh My Pi tells a model to draw an SVG with
 * (`var(--fg)` and the others), which its own form replaces with the theme's colours before it draws the picture
 * (`figurePalette` and `prepareSvg` in omp's `ui/transcript/figures/svg.ts`, 19.6.0). An `<img>` draws the SVG
 * without the page's style sheet, so a token left in place resolves to nothing: a stroke vanishes and a fill turns
 * black. The form replaces each token with the LeapMux colour of the same role:
 *
 * | Token | omp's colour | LeapMux colour |
 * |---|---|---|
 * | `fg` | text | `--foreground` |
 * | `muted` | muted text | `--pele-muted`: `--muted-foreground`, made legible on the background |
 * | `border` | muted border | `--pele-border`: `--input`, made visible on the background |
 * | `accent` | accent | `--pele-accent`: `--primary`, made legible on the background |
 * | `success` | success | `--success-text` |
 * | `warning` | warning | `--warning-text` |
 * | `error` | error | `--pele-error`, which is `--danger-text` |
 * | `surface` | selected background | `--muted`, the muted surface |
 * | `c1`…`c6` | series colours | `--pele-series-1`…`--pele-series-6`: the theme's ANSI blue, green, yellow, red, magenta and cyan |
 *
 * The `--pele-*` colours are the ones that the chat's Mermaid diagrams draw with (`~/styles/diagramPalette`).
 */
export const SVG_FIGURE_TOKENS = [
  'fg',
  'muted',
  'border',
  'accent',
  'success',
  'warning',
  'error',
  'surface',
  'c1',
  'c2',
  'c3',
  'c4',
  'c5',
  'c6',
] as const

export type SvgFigureToken = (typeof SVG_FIGURE_TOKENS)[number]

/** The colour of each figure token in one theme variant, as hex. */
export type SvgFigureColors = Readonly<Record<SvgFigureToken, string>>

const colorsByVariant = new WeakMap<ThemeVariant, SvgFigureColors>()

/** The colour of each figure token in `variant`. A variant computes its colours once. */
export function svgFigureColors(variant: ThemeVariant): SvgFigureColors {
  let colors = colorsByVariant.get(variant)
  if (colors === undefined) {
    colors = computeSvgFigureColors(variant)
    colorsByVariant.set(variant, colors)
  }
  return colors
}

function computeSvgFigureColors(variant: ThemeVariant): SvgFigureColors {
  const palette = variant.palette
  const diagram = diagramVarsForVariant(variant)
  const fg = paletteColorToHex(palette['--foreground']!)
  const derived = DESIGN_TOKENS.derivedColors
  return {
    fg,
    muted: diagram['--pele-muted']!,
    border: diagram['--pele-border']!,
    accent: diagram['--pele-accent']!,
    // The same mixes as `--success-text` and `--warning-text`, which a style sheet states as color-mix().
    success: mixOklab(paletteColorToHex(palette['--success']!), fg, derived.successTextForegroundMixPercent),
    warning: mixOklab(paletteColorToHex(palette['--warning']!), fg, derived.warningTextForegroundMixPercent),
    error: diagram['--pele-error']!,
    surface: paletteColorToHex(palette['--muted']!),
    c1: diagram['--pele-series-1']!,
    c2: diagram['--pele-series-2']!,
    c3: diagram['--pele-series-3']!,
    c4: diagram['--pele-series-4']!,
    c5: diagram['--pele-series-5']!,
    c6: diagram['--pele-series-6']!,
  }
}

/**
 * A `var(--name)` or `var(--name, fallback)` reference, as omp's prepareSvg reads it. omp skips the spaces after the
 * comma, which a trimmed fallback leaves out anyway, so the pattern takes them into the fallback and cannot backtrack.
 */
const VAR_REFERENCE = /var\(\s*--([\w-]+)\s*(?:,([^)]*))?\)/g
/** The first svg tag, which is the root of the picture. */
const ROOT_TAG = /<svg\b[^>]*>/i
const COLOR_ATTRIBUTE = /\scolor\s*=/
const FONT_FAMILY_ATTRIBUTE = /\sfont-family\s*=/

/**
 * The markup of an SVG picture as omp's prepareSvg prepares it for a host that draws it as it is:
 *
 * - Each `var(--token)` reference takes the colour of its token in `colors`. A reference to a name that is no figure
 *   token takes its fallback, else the foreground.
 * - The root takes the foreground as its `color` unless it states one, so `currentColor` draws in the foreground.
 * - The root takes `font-family="sans-serif"` unless it states a font-family attribute. An `<img>` draws text in the
 *   browser's default font, a serif one, otherwise.
 *
 * Nothing else changes: the Worker already gives an inline svg its namespaces, which omp adds here too.
 */
export function prepareSvgPicture(markup: string, colors: SvgFigureColors): string {
  const resolved = markup.replace(VAR_REFERENCE, (_reference, name: string, fallback: string | undefined) =>
    isSvgFigureToken(name)
      ? colors[name]
      : fallback?.trim() || colors.fg)
  return resolved.replace(ROOT_TAG, (tag) => {
    let added = ''
    if (!COLOR_ATTRIBUTE.test(tag))
      added += ` color="${colors.fg}"`
    if (!FONT_FAMILY_ATTRIBUTE.test(tag))
      added += ' font-family="sans-serif"'
    // The tag starts with the four characters `<svg`, and the defaults go right after them, as omp puts them.
    return `${tag.slice(0, 4)}${added}${tag.slice(4)}`
  })
}

const FIGURE_TOKEN_SET: ReadonlySet<string> = new Set(SVG_FIGURE_TOKENS)

/** Whether `name` is a figure token. A set, so a name such as `constructor` finds no property of an object. */
function isSvgFigureToken(name: string): name is SvgFigureToken {
  return FIGURE_TOKEN_SET.has(name)
}

/** A `data:` URL of SVG markup, in base64 of its UTF-8 bytes. */
export function svgDataUrl(markup: string): string {
  return `data:image/svg+xml;base64,${uint8ArrayToBase64(new TextEncoder().encode(markup))}`
}
