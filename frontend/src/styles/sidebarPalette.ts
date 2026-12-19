import type { ThemeVariant } from './themes'
import { mixOklab } from './colorMath'
import { ensureContrast } from './contrastPalette'

// Keep row fills opaque so selection and hover contrast are predictable.
// The palette's muted and secondary surfaces have no fixed order relative to card.
export function sidebarVarsForVariant({ palette, polarity }: ThemeVariant) {
  const card = palette['--card']!
  const foreground = palette['--foreground']!
  const hover = mixOklab(card, foreground, 4)
  const selected = mixOklab(card, foreground, 8)
  const selectedHover = mixOklab(card, foreground, 11)
  const surfaces = [card, hover, selected, selectedHover]
  const target = polarity === 'light'
    ? '#000000'
    : '#ffffff'
  const text = (color: string) => ensureContrast(color, target, surfaces, 4.5)
  return {
    '--sidebar-hover': hover,
    '--sidebar-selected': selected,
    '--sidebar-selected-hover': selectedHover,
    '--sidebar-text': text(foreground),
    '--sidebar-meta': text(palette['--muted-foreground']!),
    '--sidebar-added': text(palette['--success']!),
    '--sidebar-deleted': text(palette['--danger']!),
    '--sidebar-untracked': text(palette['--warning']!),
    '--sidebar-icon': ensureContrast(palette['--primary']!, target, surfaces, 3),
    '--sidebar-focus': ensureContrast(palette['--ring']!, target, surfaces, 3),
  }
}
