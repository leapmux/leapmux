import type { Rgb } from './colorMath'
import { describe, expect, it } from 'vitest'
import { deltaE } from '~/test-support/color'
import { contrast, paletteColorToHex, parseColor, rgbToHex, srgbChannelToLinear } from './colorMath'
import { KEY_MATERIAL_SOURCE_SLOTS, keyMaterialVarsForVariant } from './keyMaterialPalette'
import { ALL_VARIANTS } from './themes'

type CvdMatrix = readonly [
  readonly [number, number, number],
  readonly [number, number, number],
  readonly [number, number, number],
]

const CVD_MATRICES = {
  protanopia: [
    [0.152286, 1.052583, -0.204868],
    [0.114503, 0.786281, 0.099216],
    [-0.003882, -0.048116, 1.051998],
  ],
  deuteranopia: [
    [0.367322, 0.860646, -0.227968],
    [0.280085, 0.672501, 0.047413],
    [-0.011820, 0.042940, 0.968881],
  ],
  tritanopia: [
    [1.255528, -0.076749, -0.178779],
    [-0.078411, 0.930809, 0.147602],
    [0.004733, 0.691367, 0.303900],
  ],
} as const satisfies Record<string, CvdMatrix>

function linearToSrgbByte(channel: number): number {
  const clamped = Math.min(1, Math.max(0, channel))
  const encoded = clamped <= 0.0031308
    ? 12.92 * clamped
    : 1.055 * clamped ** (1 / 2.4) - 0.055
  return Math.round(encoded * 255)
}

function simulateCvd(color: string, matrix: CvdMatrix): string {
  const rgb = parseColor(color)
  if (!rgb)
    throw new Error(`cannot simulate color-vision deficiency for ${color}`)
  const linear = rgb.map(srgbChannelToLinear) as Rgb
  return rgbToHex(matrix.map(row => linearToSrgbByte(
    row[0] * linear[0] + row[1] * linear[1] + row[2] * linear[2],
  )) as Rgb)
}

describe('keyMaterialVarsForVariant', () => {
  it('derives two distinguishable ANSI colors with readable contrast across all variants', () => {
    expect(ALL_VARIANTS).toHaveLength(31)
    expect(KEY_MATERIAL_SOURCE_SLOTS).toEqual(['yellow', 'brightBlue'])

    for (const variant of ALL_VARIANTS) {
      const vars = keyMaterialVarsForVariant(variant)
      const groupA = vars['--lm-key-material-group-a']
      const groupB = vars['--lm-key-material-group-b']

      for (const [surfaceName, surface] of [
        ['--background', variant.palette['--background']],
        ['--card', variant.palette['--card']],
        ['--muted', variant.palette['--muted']],
      ] as const) {
        const normalizedSurface = paletteColorToHex(surface!)
        expect(contrast(groupA, normalizedSurface), `${variant.id}: group A on ${surfaceName}`).toBeGreaterThanOrEqual(4.5)
        expect(contrast(groupB, normalizedSurface), `${variant.id}: group B on ${surfaceName}`).toBeGreaterThanOrEqual(4.5)
      }

      expect(deltaE(groupA, groupB), `${variant.id}: normal vision`).toBeGreaterThanOrEqual(5)
      for (const [condition, matrix] of Object.entries(CVD_MATRICES)) {
        expect(
          deltaE(simulateCvd(groupA, matrix), simulateCvd(groupB, matrix)),
          `${variant.id}: ${condition}`,
        ).toBeGreaterThanOrEqual(5)
      }
    }
  })
})
