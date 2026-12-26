import type { ChartResult, ChartSeries, ChartShape } from '../model/chartResult'
import { CHART_MAX_POINTS, CHART_MAX_SERIES, chartSeriesId, chartSeriesName, seriesPoints } from '../model/chartResult'

/** The shapes drawn on an x/y plane. */
export const CARTESIAN_CHART_SHAPES: ReadonlySet<ChartShape> = new Set([
  'bar',
  'line',
  'area',
  'scatter',
  'bubble',
])

/** Circular wedge shapes drawn from a single series. */
export const CIRCULAR_CHART_SHAPES: ReadonlySet<ChartShape> = new Set(['pie', 'doughnut'])

/** Slice-colored shapes whose legend labels come from `source.labels`. */
export const SLICE_CHART_SHAPES: ReadonlySet<ChartShape> = new Set(['pie', 'doughnut', 'polarArea'])

export function chartTruncationNotice(): string {
  return `This chart carries more than the row draws. It shows at most ${CHART_MAX_SERIES} series, and at most ${CHART_MAX_POINTS} points of each.`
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
      source.labels[row] ?? `#${row + 1}`,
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

/**
 * The shape one series draws: its own when it states one inside the chart's
 * own family, else the chart's.
 */
export function chartShapeOf(source: ChartResult, series: ChartSeries): ChartShape {
  if (series.shape === undefined || series.shape === source.shape)
    return source.shape
  if (CARTESIAN_CHART_SHAPES.has(source.shape) && CARTESIAN_CHART_SHAPES.has(series.shape))
    return series.shape
  if (CIRCULAR_CHART_SHAPES.has(source.shape) && CIRCULAR_CHART_SHAPES.has(series.shape))
    return series.shape
  return source.shape
}
