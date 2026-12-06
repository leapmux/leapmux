import type { ChartResult, ChartSeries, ChartShape } from '../model/chartResult'
import { escapeHtml } from '~/lib/escapeHtml'
import { CHART_MAX_POINTS, CHART_MAX_SERIES, chartSeriesId, chartSeriesName, seriesPoints, seriesValues } from '../model/chartResult'

// The drawing area, in the SVG's own units. The element scales to the row's width,
// so these set the ASPECT and the density of the labels, never a pixel size.
export const CHART_WIDTH = 320
export const CHART_HEIGHT = 180
export const CHART_PAD = {
  top: 8,
  right: 8,
  bottom: 18,
  left: 34,
} as const
export const CHART_PLOT = {
  w: CHART_WIDTH - CHART_PAD.left - CHART_PAD.right,
  h: CHART_HEIGHT - CHART_PAD.top - CHART_PAD.bottom,
} as const

/** The shapes drawn on an x/y plane. Everything else is a circle or a table. */
export const CARTESIAN_CHART_SHAPES: ReadonlySet<ChartShape> = new Set([
  'bar',
  'line',
  'area',
  'scatter',
  'bubble',
])
export const CIRCULAR_CHART_SHAPES: ReadonlySet<ChartShape> = new Set(['pie', 'doughnut'])

export function chartTruncationNotice(): string {
  return `This chart carries more than the row draws. It shows at most ${CHART_MAX_SERIES} series, and at most ${CHART_MAX_POINTS} points of each.`
}

export function chartAngularAxesNotice(shape: ChartShape): string {
  return `A ${shape} chart draws on angular axes, which this build does not plot. Its values:`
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
 * The shape one series draws: its own when it states one, else the chart's.
 * A series override only wins inside the chart's OWN family.
 */
export function chartShapeOf(source: ChartResult, series: ChartSeries): ChartShape {
  if (series.shape === undefined)
    return source.shape
  const sameFamily = CARTESIAN_CHART_SHAPES.has(series.shape) === CARTESIAN_CHART_SHAPES.has(source.shape)
    && CIRCULAR_CHART_SHAPES.has(series.shape) === CIRCULAR_CHART_SHAPES.has(source.shape)
  return sameFamily ? series.shape : source.shape
}

/** A number as short as it can be read: no trailing zeros, thousands abbreviated. */
export function chartAxisNumber(value: number): string {
  const magnitude = Math.abs(value)
  if (magnitude >= 1_000_000)
    return `${Number((value / 1_000_000).toFixed(1))}M`
  if (magnitude >= 1000)
    return `${Number((value / 1000).toFixed(1))}k`
  return `${Number(value.toFixed(magnitude < 1
    ? 2
    : 0))}`
}

/** The value range the vertical axis covers, always including zero. */
export function chartValueRange(source: ChartResult): { min: number, max: number } {
  let min = 0
  let max = 0
  for (const series of source.series) {
    for (const value of seriesValues(series)) {
      if (value < min)
        min = value
      if (value > max)
        max = value
    }
    for (const point of seriesPoints(series)) {
      if (point.y < min)
        min = point.y
      if (point.y > max)
        max = point.y
    }
  }
  return max === min
    ? { min, max: max + 1 }
    : { min, max }
}

/** The horizontal range a point chart covers. */
export function chartPointRange(source: ChartResult): { min: number, max: number } {
  let min = Number.POSITIVE_INFINITY
  let max = Number.NEGATIVE_INFINITY
  for (const series of source.series) {
    for (const point of seriesPoints(series)) {
      if (point.x < min)
        min = point.x
      if (point.x > max)
        max = point.x
    }
  }
  if (min > max)
    return { min: 0, max: 1 }
  return { min, max }
}

export interface ChartArc {
  index: number
  start: number
  end: number
  sweep: number
}

/** Every slice of one circle, walked from twelve o'clock. */
export function chartCircularArcs(values: readonly number[]): ChartArc[] {
  const whole = values.reduce((sum, value) => sum + value, 0)
  let angle = -Math.PI / 2
  return values.map((value, index) => {
    const sweep = whole > 0
      ? (value / whole) * Math.PI * 2
      : 0
    const start = angle
    angle += sweep
    return { index, start, end: angle, sweep }
  })
}

export function chartArcPath(arc: ChartArc, centre: { x: number, y: number }, radius: number, inner: number): string {
  const point = (angle: number, r: number) => `${centre.x + Math.cos(angle) * r} ${centre.y + Math.sin(angle) * r}`
  if (arc.sweep >= Math.PI * 2 - 1e-6) {
    return [
      `M ${centre.x} ${centre.y - radius} A ${radius} ${radius} 0 1 1 ${centre.x - 0.01} ${centre.y - radius} Z`,
      ...(inner > 0
        ? [`M ${centre.x} ${centre.y - inner} A ${inner} ${inner} 0 1 0 ${centre.x - 0.01} ${centre.y - inner} Z`]
        : []),
    ].join(' ')
  }
  return [
    `M ${point(arc.start, inner)}`,
    `L ${point(arc.start, radius)}`,
    `A ${radius} ${radius} 0 ${arc.sweep > Math.PI
      ? 1
      : 0} 1 ${point(arc.end, radius)}`,
    `L ${point(arc.end, inner)}`,
    ...(inner > 0
      ? [`A ${inner} ${inner} 0 ${arc.sweep > Math.PI
          ? 1
          : 0} 0 ${point(arc.start, inner)}`]
      : []),
    'Z',
  ].join(' ')
}

/**
 * Pure standalone SVG string builder sharing the exact coordinates and arc
 * geometry of `ChartResultBody`, for portable HTML export.
 */
export function renderChartSvgMarkup(source: ChartResult, colorAt: (index: number) => string): string | undefined {
  const title = escapeHtml(source.title || 'Chart')
  if (CARTESIAN_CHART_SHAPES.has(source.shape)) {
    const range = chartValueRange(source)
    const xRange = chartPointRange(source)
    const y = (value: number) => CHART_PAD.top + CHART_PLOT.h - ((value - range.min) / (range.max - range.min)) * CHART_PLOT.h
    const categories = Math.max(source.labels.length, ...source.series.map(s => seriesValues(s).length), 1)
    const centre = (index: number) => CHART_PAD.left + (CHART_PLOT.w / categories) * (index + 0.5)
    const px = (value: number) => {
      const fraction = xRange.min === xRange.max
        ? 0.5
        : (value - xRange.min) / (xRange.max - xRange.min)
      return CHART_PAD.left + fraction * CHART_PLOT.w
    }
    const barSeries = source.series.filter(s => chartShapeOf(source, s) === 'bar')
    const barSlots = new Map(barSeries.map((s, idx) => [s, idx] as const))
    const barWidth = (CHART_PLOT.w / categories) * 0.7 / Math.max(barSeries.length, 1)
    const labelStep = Math.ceil(source.labels.length / 8) || 1
    const zeroY = y(Math.max(range.min, 0))

    const parts: string[] = [
      `<svg class="export-chart-svg" viewBox="0 0 ${CHART_WIDTH} ${CHART_HEIGHT}" role="img" aria-label="${title}">`,
      `<line class="export-chart-axis" x1="${CHART_PAD.left}" y1="${zeroY}" x2="${CHART_WIDTH - CHART_PAD.right}" y2="${zeroY}"/>`,
      `<line class="export-chart-axis" x1="${CHART_PAD.left}" y1="${CHART_PAD.top}" x2="${CHART_PAD.left}" y2="${CHART_PAD.top + CHART_PLOT.h}"/>`,
      `<text class="export-chart-label" x="${CHART_PAD.left - 4}" y="${CHART_PAD.top + 4}" text-anchor="end">${escapeHtml(chartAxisNumber(range.max))}</text>`,
      `<text class="export-chart-label" x="${CHART_PAD.left - 4}" y="${CHART_PAD.top + CHART_PLOT.h}" text-anchor="end">${escapeHtml(chartAxisNumber(range.min))}</text>`,
    ]

    source.series.forEach((series, index) => {
      const shape = chartShapeOf(source, series)
      const stroke = escapeHtml(colorAt(index))
      if (shape === 'bar') {
        const barIndex = barSlots.get(series) ?? 0
        seriesValues(series).forEach((value, category) => {
          const left = centre(category) - (barWidth * barSeries.length) / 2 + barWidth * barIndex
          const top = Math.min(y(value), zeroY)
          const h = Math.max(Math.abs(zeroY - y(value)), 1)
          const w = Math.max(barWidth - 1, 1)
          parts.push(`<rect x="${left}" y="${top}" width="${w}" height="${h}" fill="${stroke}"/>`)
        })
      }
      else if (shape === 'line' || shape === 'area') {
        const vals = seriesValues(series)
        if (shape === 'area' && vals.length > 0) {
          const areaPts = [
            `${centre(0)},${zeroY}`,
            ...vals.map((value, category) => `${centre(category)},${y(value)}`),
            `${centre(vals.length - 1)},${zeroY}`,
          ].join(' ')
          parts.push(`<polygon fill="${stroke}" fill-opacity="0.18" points="${areaPts}"/>`)
        }
        const linePts = vals.map((value, category) => `${centre(category)},${y(value)}`).join(' ')
        parts.push(`<polyline class="export-chart-line" stroke="${stroke}" points="${linePts}"/>`)
      }
      else if (shape === 'scatter' || shape === 'bubble') {
        for (const point of seriesPoints(series)) {
          const r = shape === 'bubble'
            ? (point.r === 0
                ? 0
                : Math.max(Math.min(point.r ?? 3, 20), 2))
            : 3
          const opacity = shape === 'bubble'
            ? 0.55
            : 1
          parts.push(`<circle cx="${px(point.x)}" cy="${y(point.y)}" r="${r}" fill="${stroke}" fill-opacity="${opacity}"/>`)
        }
      }
    })

    source.labels.forEach((label, index) => {
      if (index % labelStep === 0)
        parts.push(`<text class="export-chart-label" x="${centre(index)}" y="${CHART_HEIGHT - 6}" text-anchor="middle">${escapeHtml(label)}</text>`)
    })

    parts.push('</svg>')
    return parts.join('')
  }

  if (CIRCULAR_CHART_SHAPES.has(source.shape)) {
    const first = source.series[0]
    const values = (first
      ? seriesValues(first)
      : []).map(v => Math.max(v, 0))
    const radius = 70
    const inner = source.shape === 'doughnut'
      ? radius * 0.55
      : 0
    const centre = { x: CHART_WIDTH / 2, y: CHART_HEIGHT / 2 }
    const arcs = chartCircularArcs(values)
    const parts: string[] = [
      `<svg class="export-chart-svg" viewBox="0 0 ${CHART_WIDTH} ${CHART_HEIGHT}" role="img" aria-label="${title}">`,
    ]
    for (const arc of arcs) {
      if (arc.sweep <= 0)
        continue
      parts.push(`<path fill="${escapeHtml(colorAt(arc.index))}" d="${chartArcPath(arc, centre, radius, inner)}"/>`)
    }
    parts.push('</svg>')
    return parts.join('')
  }

  return undefined
}
