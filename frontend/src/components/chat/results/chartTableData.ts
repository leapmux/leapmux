import type { ChartResult } from '../model/chartResult'
import { chartSeriesColor } from '~/styles/chartPalette'
import {
  CHART_MAX_POINTS,
  CHART_MAX_SERIES,
  chartCategoryLabel,
  chartSeriesId,
  chartSeriesName,
  seriesPoints,
  seriesValues,
  SLICE_CHART_SHAPES,
} from '../model/chartResult'

export interface ChartLegendEntry {
  readonly id: string
  readonly label: string
  readonly color: string
}

/**
 * Derive the ordered legend entries shared by live charts and portable HTML exports.
 *
 * For slice-colored charts (`pie`, `doughnut`, `polarArea`), only finite positive
 * wedges draw a slice and earn a swatch; for all other shapes, labeled series
 * appear only when a series carries a label (never emitting an empty legend).
 */
export function chartLegendEntries(source: ChartResult): readonly ChartLegendEntry[] {
  if (SLICE_CHART_SHAPES.has(source.shape)) {
    const first = source.series[0]
    if (!first)
      return []
    return seriesValues(first).flatMap((value, index) => (
      Number.isFinite(value) && value > 0
        ? [{
            id: `slice-${index + 1}`,
            label: chartCategoryLabel(source, index),
            color: chartSeriesColor(index),
          }]
        : []
    ))
  }
  return source.series.flatMap((series, index) => (
    series.label
      ? [{
          id: chartSeriesId(series, index),
          label: series.label,
          color: chartSeriesColor(index),
        }]
      : []
  ))
}

export function chartTruncationNotice(): string {
  return `This chart carries more than the row draws. It shows at most ${CHART_MAX_SERIES} series, and at most ${CHART_MAX_POINTS} points of each.`
}

/**
 * Whether `source` carries data that its chart shape can plot as an SVG.
 *
 * Polar shapes (`radar`, `polarArea`, `pie`, `doughnut`) plot categorical
 * `values` only; if such a chart contains only coordinate `points`, fall back
 * to the data tables instead of rendering an empty polar grid.
 */
export function chartCanPlotSvg(source: ChartResult): boolean {
  if (source.shape === 'radar' || SLICE_CHART_SHAPES.has(source.shape))
    return source.series.some(series => seriesValues(series).length > 0)
  return true
}

/** Notice shown when a single-series polar area chart carries additional unplotted series. */
export function chartPolarMultiSeriesNotice(source: ChartResult): string | undefined {
  if (source.shape !== 'polarArea')
    return undefined
  const hasExtraSeries = source.series.slice(1).some(series => seriesValues(series).length > 0 || seriesPoints(series).length > 0)
  if (!hasExtraSeries)
    return undefined
  return 'This polar area chart plots the first series. Open Data to view every series.'
}

export function chartValueColumns(source: ChartResult) {
  return source.series.flatMap((series, index) => series.values === undefined
    ? []
    : [
        { series, index, values: series.values },
      ])
}

export function chartValueBlock(source: ChartResult, columns = chartValueColumns(source)): string[][] {
  if (columns.length === 0)
    return []
  const rows = Math.max(source.labels.length, ...columns.map(column => column.values.length), 0)
  return [
    [
      '',
      ...columns.map(column => chartSeriesName(column.series, column.index)),
    ],
    ...Array.from({ length: rows }, (_, row) => [
      chartCategoryLabel(source, row),
      ...columns.map(column => column.values[row] === undefined
        ? ''
        : String(column.values[row])),
    ]),
  ]
}

export function chartPointRows(source: ChartResult) {
  const points = source.series.flatMap((series, index) =>
    seriesPoints(series).map(point => ({ series, index, point })))
  const hasRadius = points.some(row => row.point.r !== undefined)
  return {
    columns: hasRadius
      ? ['x', 'y', 'r']
      : ['x', 'y'],
    rows: points.map(({ series, index, point }) => ({
      id: chartSeriesId(series, index),
      label: chartSeriesName(series, index),
      values: [
        String(point.x),
        String(point.y),
        ...(hasRadius
          ? [
              point.r === undefined
                ? ''
                : String(point.r),
            ]
          : []),
      ],
    })),
  }
}

export function chartPointBlock(source: ChartResult): string[][] {
  const { columns, rows } = chartPointRows(source)
  return rows.length === 0
    ? []
    : [
        ['', ...columns],
        ...rows.map(row => [row.label, ...row.values]),
      ]
}
