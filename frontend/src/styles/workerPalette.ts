import type { ThemeVariant } from './themes'
import type { WorkerColorSlug } from '~/generated/contracts/worker-appearance'
import type { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { WORKER_COLOR_SLUG } from '~/generated/contracts/worker-appearance'
import { mixOklab, paletteColorToHex } from './colorMath'
import { ensureContrast } from './contrastPalette'

/** Minimum WCAG 2.x non-text contrast ratio for Worker icons on every UI surface. */
export const WORKER_COLOR_MIN_CONTRAST = 3.5

/**
 * Derive concrete `--worker-color-*` hex tokens for one theme variant from its
 * ANSI terminal palette, verified for >= 3.5:1 graphical contrast against every
 * surface a Worker icon can appear on.
 *
 * Every `--worker-color-*` key is written as an explicit quoted property so
 * static CSS-variable checks (`noUndefinedCssVars.test.ts`) register every color.
 */
export function workerPaletteVarsForVariant({ palette, terminal, polarity }: ThemeVariant) {
  const bg = paletteColorToHex(palette['--background']!)
  const card = paletteColorToHex(palette['--card']!)
  const foreground = paletteColorToHex(palette['--foreground']!)
  const secondary = paletteColorToHex(palette['--secondary']!)
  const hover = mixOklab(card, foreground, 4)
  const selected = mixOklab(card, foreground, 8)
  const selectedHover = mixOklab(card, foreground, 11)
  const surfaces = [bg, card, hover, selected, selectedHover, secondary]
  const target = polarity === 'light'
    ? '#000000'
    : '#ffffff'

  const redBase = paletteColorToHex(terminal.red)
  const yellowBase = paletteColorToHex(terminal.yellow)
  const greenBase = paletteColorToHex(terminal.green)
  const cyanBase = paletteColorToHex(terminal.cyan)
  const blueBase = paletteColorToHex(terminal.blue)
  const magentaBase = paletteColorToHex(terminal.magenta)
  const icon = (base: string) => ensureContrast(base, target, surfaces, WORKER_COLOR_MIN_CONTRAST)

  // Every swatch is darkened toward black on light themes and lightened toward
  // white on dark themes to clear >= 3.5:1 against every surface, so the
  // opposite extreme guarantees >= 3.5:1 checkmark contrast on every swatch.
  const swatchCheck = polarity === 'light'
    ? '#ffffff'
    : '#000000'

  return {
    '--worker-color-red': icon(redBase),
    '--worker-color-orange': icon(mixOklab(redBase, yellowBase, 50)),
    '--worker-color-amber': icon(yellowBase),
    '--worker-color-lime': icon(mixOklab(yellowBase, greenBase, 50)),
    '--worker-color-green': icon(greenBase),
    '--worker-color-mint': icon(mixOklab(greenBase, cyanBase, 50)),
    '--worker-color-teal': icon(cyanBase),
    '--worker-color-sky': icon(mixOklab(cyanBase, blueBase, 50)),
    '--worker-color-blue': icon(blueBase),
    '--worker-color-indigo': icon(mixOklab(blueBase, magentaBase, 45)),
    '--worker-color-magenta': icon(magentaBase),
    '--worker-color-rose': icon(mixOklab(magentaBase, redBase, 50)),
    '--worker-color-neutral': icon(paletteColorToHex(palette['--muted-foreground']!)),
    '--worker-swatch-check': swatchCheck,
  }
}

/** Return the lowercase slug (`red`, `blue`, ..., `neutral`) for `color`. */
export function workerColorSlug(color: WorkerColor | undefined): WorkerColorSlug {
  if (color === undefined)
    return 'neutral'
  return WORKER_COLOR_SLUG[color] || 'neutral'
}
