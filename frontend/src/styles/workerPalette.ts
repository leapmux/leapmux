import type { ThemeVariant } from './themes'
import { WORKER_COLOR_SLUG } from '~/generated/contracts/worker-appearance'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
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
 * static CSS-variable checks (`noUndefinedCssVars.test.ts`) register all nine.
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
  const blueBase = paletteColorToHex(terminal.blue)
  const magentaBase = paletteColorToHex(terminal.magenta)
  const icon = (base: string) => ensureContrast(base, target, surfaces, WORKER_COLOR_MIN_CONTRAST)

  return {
    '--worker-color-red': icon(redBase),
    '--worker-color-orange': icon(mixOklab(redBase, yellowBase, 50)),
    '--worker-color-amber': icon(yellowBase),
    '--worker-color-green': icon(paletteColorToHex(terminal.green)),
    '--worker-color-teal': icon(paletteColorToHex(terminal.cyan)),
    '--worker-color-blue': icon(blueBase),
    '--worker-color-indigo': icon(mixOklab(blueBase, magentaBase, 45)),
    '--worker-color-magenta': icon(magentaBase),
    '--worker-color-neutral': icon(paletteColorToHex(palette['--muted-foreground']!)),
  }
}

const WORKER_COLOR_VARS: Readonly<Record<WorkerColor, string>> = {
  [WorkerColor.UNSPECIFIED]: 'var(--worker-color-neutral)',
  [WorkerColor.RED]: 'var(--worker-color-red)',
  [WorkerColor.ORANGE]: 'var(--worker-color-orange)',
  [WorkerColor.AMBER]: 'var(--worker-color-amber)',
  [WorkerColor.GREEN]: 'var(--worker-color-green)',
  [WorkerColor.TEAL]: 'var(--worker-color-teal)',
  [WorkerColor.BLUE]: 'var(--worker-color-blue)',
  [WorkerColor.INDIGO]: 'var(--worker-color-indigo)',
  [WorkerColor.MAGENTA]: 'var(--worker-color-magenta)',
  [WorkerColor.NEUTRAL]: 'var(--worker-color-neutral)',
}

/** Return the CSS custom property reference for `color`, defaulting to neutral. */
export function workerColorVar(color: WorkerColor | undefined): string {
  if (color === undefined)
    return WORKER_COLOR_VARS[WorkerColor.NEUTRAL]
  return WORKER_COLOR_VARS[color] ?? WORKER_COLOR_VARS[WorkerColor.NEUTRAL]
}

/** Return the lowercase slug (`red`, `blue`, ..., `neutral`) for `color`. */
export function workerColorSlug(color: WorkerColor | undefined): string {
  if (color === undefined)
    return 'neutral'
  return WORKER_COLOR_SLUG[color] || 'neutral'
}
