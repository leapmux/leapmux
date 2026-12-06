import { describe, expect, it } from 'vitest'
import { contrast } from './colorMath'
import { ensureContrast } from './contrastPalette'

describe('ensureContrast', () => {
  it('preserves a source color that meets every contrast floor', () => {
    expect(ensureContrast('#000000', '#000000', ['#ffffff', '#eeeeee'], 4.5)).toBe('#000000')
  })

  it('moves a failing source color toward the supplied target', () => {
    const corrected = ensureContrast('#ffff00', '#000000', ['#ffffff'], 4.5)
    expect(corrected).not.toBe('#ffff00')
    expect(contrast(corrected, '#ffffff')).toBeGreaterThanOrEqual(4.5)
  })

  it('reports when the target cannot meet the contrast floor', () => {
    expect(() => ensureContrast('#ffffff', '#eeeeee', ['#ffffff'], 4.5))
      .toThrow('cannot reach 4.5:1 contrast')
  })
})
