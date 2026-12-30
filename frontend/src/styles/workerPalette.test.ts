import { describe, expect, it } from 'vitest'
import { WORKER_COLORS_ORDERED, WORKER_COLORS_RANDOM_ELIGIBLE } from '~/generated/contracts/worker-appearance'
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
      expect(colorEntries.map(([key]) => key).sort()).toEqual(
        WORKER_COLORS_ORDERED.map(color => `--worker-color-${workerColorSlug(color)}`).sort(),
      )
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

      const colors = colorEntries.map(([, hex]) => hex)
      expect(new Set(colors).size, `${variant.id} has duplicate swatches`).toBe(colors.length)
    }
  })

  it('orders the Worker swatches by hue and reserves neutral for explicit choices', () => {
    expect(WORKER_COLORS_ORDERED.map(workerColorSlug)).toEqual([
      'red',
      'orange',
      'amber',
      'lime',
      'green',
      'mint',
      'teal',
      'sky',
      'blue',
      'indigo',
      'magenta',
      'rose',
      'neutral',
    ])
    expect(new Set(WORKER_COLORS_RANDOM_ELIGIBLE)).toEqual(new Set(WORKER_COLORS_ORDERED.filter(color => color !== WorkerColor.NEUTRAL)))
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
