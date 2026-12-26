import { describe, expect, it } from 'vitest'
import {
  CHART_SERIES_VAR_NAMES,
  CHART_SERIES_VARS,
  chartSeriesColor,
  chartSeriesVarsFromDiagramVars,
  chartVarsForVariant,
  USAGE_CHART_SERIES_VARS,
} from '~/styles/chartPalette'
import { contrast, paletteColorToHex } from '~/styles/colorMath'
import { diagramVarsForVariant } from '~/styles/diagramPalette'
import { ALL_VARIANTS } from '~/styles/themes'

const HEX_COLOR_RE = /^#[0-9a-f]{6}$/i

describe('chartPalette', () => {
  it('emits all eight WCAG-compliant chart series colors across all 31 variants', () => {
    expect(ALL_VARIANTS).toHaveLength(31)
    expect(CHART_SERIES_VAR_NAMES).toHaveLength(8)
    expect(CHART_SERIES_VARS).toHaveLength(8)

    for (const variant of ALL_VARIANTS) {
      const diagramVars = diagramVarsForVariant(variant)
      const chartVars = chartVarsForVariant(variant)
      const bg = paletteColorToHex(variant.palette['--background']!)
      const card = paletteColorToHex(variant.palette['--card']!)

      expect(chartVars).toEqual(chartSeriesVarsFromDiagramVars(diagramVars))
      expect(chartVars['--chart-series-1']).toBe(diagramVars['--pele-accent'])
      expect(chartVars['--chart-series-2']).toBe(diagramVars['--pele-series-3'])
      expect(chartVars['--chart-series-3']).toBe(diagramVars['--pele-series-2'])
      expect(chartVars['--chart-series-4']).toBe(diagramVars['--pele-critical'])
      expect(chartVars['--chart-series-5']).toBe(diagramVars['--pele-series-1'])
      expect(chartVars['--chart-series-6']).toBe(diagramVars['--pele-series-5'])
      expect(chartVars['--chart-series-7']).toBe(diagramVars['--pele-series-6'])
      expect(chartVars['--chart-series-8']).toBe(diagramVars['--pele-series-8'])

      for (const key of CHART_SERIES_VAR_NAMES) {
        const hex = chartVars[key]
        expect(hex, `${variant.id}: ${key} must be a 6-digit hex color`).toMatch(HEX_COLOR_RE)
        expect(contrast(hex!, bg), `${variant.id}: ${key} on --background`).toBeGreaterThanOrEqual(4.5)
        expect(contrast(hex!, card), `${variant.id}: ${key} on --card`).toBeGreaterThanOrEqual(4.5)
      }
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
