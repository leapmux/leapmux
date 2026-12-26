// Domain-agnostic stacked vertical bar chart definition builder.
//
// Keep this module pure, Node-safe, and free of `.css.ts` or `components/usage/`
// imports so it can be shared by any stacked-bar surface.

import type { ChartTooltipInput, StaticChartDefinition } from '@tanstack/charts'
import { barY, stack } from '@tanstack/charts'
import { crosshair } from '@tanstack/charts/crosshair'
import { scaleBand } from '@tanstack/charts/scales/band'
import { scaleLinear } from '@tanstack/charts/scales/linear'
import { WARM_PRECISION_CHART_THEME } from './chartThemeTokens'

export interface StackedBarRow {
  readonly id: string
  readonly categoryKey: string
  readonly seriesKey: string
  readonly fill: string
  readonly value: number
}

export interface StackedBarChartOptions<TRow extends StackedBarRow = StackedBarRow> {
  categories: readonly string[]
  formatCategoryLabel: (key: string) => string
  rows: readonly TRow[]
  seriesOrder: readonly string[]
  yMax: number
  yTickValues: readonly number[]
  formatYTick: (value: number) => string
  crosshairFill: string
  tooltip?: ChartTooltipInput<TRow, string, number, 'dom'> | false | undefined
}

/**
 * Compile a Warm Precision stacked vertical bar chart definition.
 *
 * Passes a configured `scaleBand` instance directly (not a factory) so empty
 * categories stay verbatim on the X-axis even when all series are hidden.
 */
export function buildStackedBarChartDefinition<TRow extends StackedBarRow = StackedBarRow>(
  options: StackedBarChartOptions<TRow>,
): StaticChartDefinition<TRow, string, number, 'dom'> {
  return {
    theme: WARM_PRECISION_CHART_THEME,
    scales: {
      x: {
        scale: scaleBand<string>().domain(options.categories).padding(0.28),
        axis: {
          line: { stroke: 'var(--border)' },
          ticks: {
            format: value => options.formatCategoryLabel(String(value)),
          },
          tickLabels: {
            thin: true,
            fontSize: 10,
          },
        },
      },
      y: {
        scale: scaleLinear().domain([0, options.yMax > 0 ? options.yMax : 1]),
        grid: {
          stroke: 'var(--border)',
          strokeDasharray: '3 3',
        },
        axis: {
          line: false,
          ticks: {
            values: options.yTickValues,
            format: value => options.formatYTick(Number(value)),
          },
          tickLabels: {
            fontSize: 10,
          },
        },
      },
    },
    marks: [
      crosshair({
        x: {
          band: {
            fill: options.crosshairFill,
            fillOpacity: 1,
          },
        },
        y: false,
      }),
      barY(options.rows, {
        id: 'stacked-bars',
        x: row => row.categoryKey,
        y: row => row.value,
        z: row => row.seriesKey,
        color: row => row.seriesKey,
        key: row => row.id,
        layout: stack({ order: options.seriesOrder }),
        maxThickness: 34,
        radius: { end: 2 },
        fill: row => row.fill,
      }),
    ],
    focus: 'group-x',
    keyboard: true,
    tooltip: options.tooltip ?? false,
  }
}
