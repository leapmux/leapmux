import { describe, expect, it } from 'vitest'
import { contrast, paletteColorToHex } from '~/styles/colorMath'
import { ALL_VARIANTS } from '~/styles/themes'
import { confirmButtonColors } from './confirmButtonColors'

describe('confirmButtonColors', () => {
  it.each(ALL_VARIANTS)('keeps the danger label readable at rest and on hover in $id', ({ palette }) => {
    const { fill, hover } = confirmButtonColors(palette)
    const label = palette['--danger-foreground']!
    expect(contrast(label, fill)).toBeGreaterThanOrEqual(4.5)
    expect(contrast(label, hover)).toBeGreaterThanOrEqual(4.5)
    expect(hover).not.toBe(fill)

    const danger = palette['--danger']!
    if (contrast(label, danger) >= 4.5)
      expect(fill).toBe(paletteColorToHex(danger))
  })
})
