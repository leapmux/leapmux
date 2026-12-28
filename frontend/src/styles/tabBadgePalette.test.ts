import { describe, expect, it } from 'vitest'
import { contrast } from './colorMath'
import { tabBadgeVarsForVariant } from './tabBadgePalette'
import { ALL_VARIANTS } from './themes'

describe('tabBadgeVarsForVariant', () => {
  it.each(ALL_VARIANTS)('keeps status text readable over empty and filled badges in $id', (variant) => {
    const colors = tabBadgeVarsForVariant(variant)
    const backgrounds = [
      variant.palette['--muted']!,
      variant.palette['--lm-success-subtle']!,
      variant.palette['--lm-warning-subtle']!,
      variant.palette['--lm-danger-subtle']!,
    ]
    const tones = ['neutral', 'success', 'warning', 'error'] as const
    for (const tone of tones)
      backgrounds.push(colors[`--tab-${tone}-fill`])
    for (const tone of tones) {
      const text = colors[`--tab-${tone}-text`]
      for (const surface of backgrounds)
        expect(contrast(text, surface), `${tone} on ${surface}`).toBeGreaterThanOrEqual(4.5)
    }
  })
})
