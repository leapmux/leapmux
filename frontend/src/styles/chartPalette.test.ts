import { describe, expect, it } from 'vitest'
import {
  CHART_SERIES_VARS,
  chartSeriesColor,
  chartSeriesVarsFromDiagramVars,
  USAGE_CHART_SERIES_VARS,
} from '~/styles/chartPalette'
import { contrast, paletteColorToHex } from '~/styles/colorMath'
import { diagramVarsForVariant } from '~/styles/diagramPalette'
import { ALL_VARIANTS } from '~/styles/themes'

const HEX_COLOR_RE = /^#[0-9a-f]{6}$/i

const EXPECTED_VAR_NAMES = [
  '--chart-series-1',
  '--chart-series-2',
  '--chart-series-3',
  '--chart-series-4',
  '--chart-series-5',
  '--chart-series-6',
  '--chart-series-7',
  '--chart-series-8',
] as const

describe('chartPalette', () => {
  it('emits eight distinct WCAG-compliant chart series colors across all 31 variants', () => {
    expect(ALL_VARIANTS).toHaveLength(31)
    expect(CHART_SERIES_VARS).toEqual(EXPECTED_VAR_NAMES.map(name => `var(${name})`))

    for (const variant of ALL_VARIANTS) {
      const diagramVars = diagramVarsForVariant(variant)
      const chartVars = chartSeriesVarsFromDiagramVars(diagramVars, variant)
      const bg = paletteColorToHex(variant.palette['--background']!)
      const card = paletteColorToHex(variant.palette['--card']!)

      expect(Object.keys(chartVars)).toEqual([...EXPECTED_VAR_NAMES])

      for (const key of EXPECTED_VAR_NAMES) {
        const hex = chartVars[key]
        expect(hex, `${variant.id}: ${key} must be a 6-digit hex color`).toMatch(HEX_COLOR_RE)
        expect(contrast(hex!, bg), `${variant.id}: ${key} on --background`).toBeGreaterThanOrEqual(4.5)
        expect(contrast(hex!, card), `${variant.id}: ${key} on --card`).toBeGreaterThanOrEqual(4.5)
      }

      const distinct = new Set(EXPECTED_VAR_NAMES.map(key => chartVars[key]!.toLowerCase()))
      expect(distinct.size, `${variant.id}: all 8 --chart-series-* colors must be distinct`).toBe(8)
    }
  })

  it('wraps series indices safely for positive and negative values', () => {
    expect(chartSeriesColor(0)).toBe('var(--chart-series-1)')
    expect(chartSeriesColor(7)).toBe('var(--chart-series-8)')
    expect(chartSeriesColor(8)).toBe('var(--chart-series-1)')
    expect(chartSeriesColor(15)).toBe('var(--chart-series-8)')
    expect(chartSeriesColor(-1)).toBe('var(--chart-series-8)')
    expect(chartSeriesColor(-8)).toBe('var(--chart-series-1)')
    expect(chartSeriesColor(-9)).toBe('var(--chart-series-8)')
  })

  it('maps usage chart tokens onto shared chart and foreground variables', () => {
    expect(USAGE_CHART_SERIES_VARS).toEqual({
      '--usage-series-input': 'var(--chart-series-1)',
      '--usage-series-cache-read': 'var(--muted-foreground)',
      '--usage-series-cache-write': 'var(--chart-series-2)',
      '--usage-series-output': 'var(--chart-series-5)',
      '--usage-series-reasoning': 'var(--chart-series-6)',
      '--usage-pace-tick': 'var(--foreground)',
    })
  })
})
