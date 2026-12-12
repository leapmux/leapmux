import type { ThemePalette } from '~/styles/themes'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { contrast, mixOklab } from '~/styles/colorMath'
import { ensureContrast } from '~/styles/contrastPalette'

/** Keep the danger label and change the fill only where its contrast falls short. */
export function confirmButtonColors(palette: ThemePalette) {
  const label = palette['--danger-foreground']!
  const foreground = palette['--foreground']!
  const background = palette['--background']!
  const target = contrast(label, foreground) > contrast(label, background)
    ? foreground
    : background
  const fill = ensureContrast(palette['--danger']!, target, [label], 4.5)
  const percent = DESIGN_TOKENS.derivedColors.primaryHoverForegroundMixPercent
  const hover = mixOklab(fill, foreground, percent)
  // In a dark theme the usual hover can lighten a red fill behind white text.
  return {
    fill,
    hover: contrast(label, hover) >= 4.5
      ? hover
      : mixOklab(fill, target, percent),
  }
}
