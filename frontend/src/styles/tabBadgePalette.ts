import type { ThemeVariant } from './themes'
import { mixOklab } from './colorMath'
import { ensureContrast } from './contrastPalette'

/** A changing percentage can put the fill behind any part of the label. */
export function tabBadgeVarsForVariant({ palette, polarity }: ThemeVariant) {
  const fills = {
    '--tab-neutral-fill': mixOklab(palette['--muted']!, palette['--muted-foreground']!, 20),
    '--tab-success-fill': mixOklab(palette['--lm-success-subtle']!, palette['--success']!, 20),
    '--tab-warning-fill': mixOklab(palette['--lm-warning-subtle']!, palette['--warning']!, 20),
    '--tab-error-fill': mixOklab(palette['--lm-danger-subtle']!, palette['--danger']!, 20),
  }
  // A terminal can report progress in a different tone from the status text.
  const surfaces = [
    palette['--muted']!,
    palette['--lm-success-subtle']!,
    palette['--lm-warning-subtle']!,
    palette['--lm-danger-subtle']!,
    ...Object.values(fills),
  ]
  const target = polarity === 'light' ? '#000000' : '#ffffff'
  const text = (color: string) => ensureContrast(color, target, surfaces, 4.5)
  return {
    ...fills,
    '--tab-neutral-text': text(palette['--secondary-foreground']!),
    '--tab-success-text': text(palette['--success']!),
    '--tab-warning-text': text(palette['--warning']!),
    '--tab-error-text': text(palette['--danger']!),
  }
}
