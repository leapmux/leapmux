import { describe, expect, it } from 'vitest'
import { WORKER_COLORS_ORDERED } from '~/generated/contracts/worker-appearance'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { contrast, mixOklab, paletteColorToHex, parseColor } from './colorMath'
import { ALL_VARIANTS } from './themes'
import { WORKER_COLOR_MIN_CONTRAST, workerColorSlug, workerPaletteVarsForVariant } from './workerPalette'

describe('workerPaletteVarsForVariant', () => {
  it('emits valid hex tokens meeting >= 3.5:1 contrast across all 31 theme variants and >= 3.5:1 swatch checkmark contrast', () => {
    expect(ALL_VARIANTS.length).toBeGreaterThanOrEqual(31)
    for (const variant of ALL_VARIANTS) {
      const vars = workerPaletteVarsForVariant(variant)
      const bg = paletteColorToHex(variant.palette['--background']!)
      const card = paletteColorToHex(variant.palette['--card']!)
      const fg = paletteColorToHex(variant.palette['--foreground']!)
      const secondary = paletteColorToHex(variant.palette['--secondary']!)
      const surfaces = [
        bg,
        card,
        mixOklab(card, fg, 4),
        mixOklab(card, fg, 8),
        mixOklab(card, fg, 11),
        secondary,
      ]

      const swatchCheck = vars['--worker-swatch-check']
      expect(parseColor(swatchCheck), `${variant.id} --worker-swatch-check=${swatchCheck} must parse`).toBeDefined()

      const colorEntries = Object.entries(vars).filter(([token]) => token.startsWith('--worker-color-'))
      expect(colorEntries, `${variant.id} should emit 9 worker color vars`).toHaveLength(9)
      for (const [token, hex] of colorEntries) {
        expect(parseColor(hex), `${variant.id} ${token}=${hex} must parse`).toBeDefined()
        for (const surface of surfaces) {
          expect(
            contrast(hex, surface),
            `${variant.id} ${token} (${hex}) vs ${surface}`,
          ).toBeGreaterThanOrEqual(WORKER_COLOR_MIN_CONTRAST)
        }
        expect(
          contrast(swatchCheck, hex),
          `${variant.id} --worker-swatch-check (${swatchCheck}) vs ${token} (${hex})`,
        ).toBeGreaterThanOrEqual(WORKER_COLOR_MIN_CONTRAST)
      }

      // All 8 chromatic slots must produce distinct colors.
      const chromatic = [
        vars['--worker-color-red'],
        vars['--worker-color-orange'],
        vars['--worker-color-amber'],
        vars['--worker-color-green'],
        vars['--worker-color-teal'],
        vars['--worker-color-blue'],
        vars['--worker-color-indigo'],
        vars['--worker-color-magenta'],
      ]
      expect(
        new Set(chromatic).size,
        `${variant.id} must produce 8 distinct chromatic colors: ${chromatic.join(', ')}`,
      ).toBe(8)
    }
  })

  it('maps every WorkerColor enum value to a valid slug', () => {
    for (const color of WORKER_COLORS_ORDERED) {
      const slug = workerColorSlug(color)
      expect(slug).not.toBe('')
    }
    expect(workerColorSlug(undefined)).toBe('neutral')
    expect(workerColorSlug(WorkerColor.UNSPECIFIED)).toBe('neutral')
  })
})
