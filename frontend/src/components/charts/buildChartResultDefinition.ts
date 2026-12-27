// Pure, Node-safe compiler mapping neutral `ChartResult` specs (all 9 shapes)
// to TanStack Charts `StaticChartDefinition` instances shared by live charts
// and DOM-free static SVG exports.

import type {
  ChartFocusStrategy,
  ChartMark,
  ChartPoint,
  ChartPositionScaleOptions,
  ChartTooltipContent,
  ChartTooltipContentContext,
  ChartTooltipInput,
  ChartTooltipOptions,
  ChartValue,
  StaticChartDefinition,
} from '@tanstack/charts'
import type { PolarAngleOptions, PolarMark } from '@tanstack/charts/polar'
import type { ChartResult, ChartSeries } from '~/components/chat/model/chartResult'
import { areaY, barY, dot, group, lineY, ruleY } from '@tanstack/charts'
import { crosshair } from '@tanstack/charts/crosshair'
import {
  angleGrid,
  focusGroupAngle,
  pie,
  polar,
  radialArc,
  radialArea,
  radialBarRadius,
  radialDot,
  radialGrid,
  radialLine,
} from '@tanstack/charts/polar'
import { scaleBand } from '@tanstack/charts/scales/band'
import { scaleLinear } from '@tanstack/charts/scales/linear'
import { scalePoint } from '@tanstack/charts/scales/point'
import { curveLinearClosed } from 'd3-shape'
import {
  chartCategoryLabel,
  chartSeriesId,
  chartSeriesName,
  chartShapeOf,
  CIRCULAR_CHART_SHAPES,
  seriesPoints,
  seriesValues,
} from '~/components/chat/model/chartResult'
import { chartSeriesColor } from '~/styles/chartPalette'
import { withMinBarHeight } from './barMinHeight'
import { formatChartTooltipNumber, formatCompactAxisNumber } from './chartFormatters'
import { WARM_PRECISION_CHART_THEME } from './chartThemeTokens'

/** Safe half-span cap so `max - min` never overflows IEEE-754 float64 to `Infinity`. */
const SAFE_EXTENT_LIMIT = Number.MAX_VALUE / 4

/** Magnitude above which numeric axes rescale domain and plotted coordinates by a power of 10. */
const SAFE_SCALE_THRESHOLD = 1e150

export type BuildChartResultOptions
  = | { interactive: false }
    | {
      interactive: true
      tooltip?: ChartTooltipInput<unknown, ChartValue, ChartValue, 'dom'> | false | undefined
    }

interface CategoryDatum {
  readonly rowKind: 'category'
  readonly id: string
  readonly categoryKey: string
  readonly categoryIndex: number
  readonly seriesIndex: number
  readonly seriesKey: string
  readonly seriesName: string
  readonly value: number
  readonly plotValue: number
  readonly color: string
}

interface CoordinateDatum {
  readonly rowKind: 'coordinate'
  readonly id: string
  readonly seriesIndex: number
  readonly seriesKey: string
  readonly seriesName: string
  readonly x: number
  readonly y: number
  readonly plotX: number
  readonly plotY: number
  readonly r?: number | undefined
  readonly renderedRadius: number
  readonly color: string
}

interface SliceDatum {
  readonly rowKind: 'slice'
  readonly id: string
  readonly sliceIndex: number
  readonly categoryKey: string
  readonly rawValue: number
  readonly plotValue: number
  readonly share: number
  readonly color: string
}

type ChartResultDatum = CategoryDatum | CoordinateDatum | SliceDatum

function clampExtentBound(value: number): number {
  if (value > SAFE_EXTENT_LIMIT)
    return SAFE_EXTENT_LIMIT
  if (value < -SAFE_EXTENT_LIMIT)
    return -SAFE_EXTENT_LIMIT
  return value
}

/**
 * Compute a finite non-degenerate `[min, max]` extent over an iterable of
 * numbers without spreading arguments onto the call stack and without
 * overflowing `max - min` to `Infinity` on extreme floats (`±1e150`, `±1e308`).
 */
export function computeFiniteExtent(
  values: Iterable<number>,
  options?: { centerZero?: boolean },
): { min: number, max: number } | undefined {
  let min = Number.POSITIVE_INFINITY
  let max = Number.NEGATIVE_INFINITY
  let found = false

  for (const value of values) {
    if (!Number.isFinite(value))
      continue
    found = true
    if (value < min)
      min = value
    if (value > max)
      max = value
  }

  if (!found)
    return undefined

  if (!Number.isFinite(max - min)) {
    min = clampExtentBound(min)
    max = clampExtentBound(max)
  }

  if (min === max) {
    if (min === 0)
      return options?.centerZero ? { min: -1, max: 1 } : { min: 0, max: 1 }
    const pad = Math.max(Math.abs(min) * 0.1, 1)
    let lo = clampExtentBound(min - pad)
    let hi = clampExtentBound(max + pad)
    if (lo === hi) {
      if (lo > 0)
        lo = lo * 0.9
      else
        hi = hi * 0.9
    }
    return { min: lo, max: hi }
  }

  return { min, max }
}

function computeAxisScaleFactor(values: Iterable<number>): number {
  let maxAbs = 0
  for (const value of values) {
    if (!Number.isFinite(value))
      continue
    const abs = Math.abs(value)
    if (abs > maxAbs)
      maxAbs = abs
  }
  if (maxAbs <= SAFE_SCALE_THRESHOLD)
    return 1
  const exp = Math.floor(Math.log10(maxAbs))
  const factor = 10 ** exp
  return Number.isFinite(factor) && factor > 0 ? factor : 1
}

function computeScaledAxisDomain(
  values: Iterable<number>,
  options?: { includeZero?: boolean, centerZero?: boolean },
): { domain: [number, number], scaleFactor: number } {
  const buffered: number[] = []
  let maxAbs = 0
  let min = options?.includeZero ? 0 : Number.POSITIVE_INFINITY
  let max = options?.includeZero ? 0 : Number.NEGATIVE_INFINITY
  let found = Boolean(options?.includeZero)

  for (const value of values) {
    if (!Number.isFinite(value))
      continue
    found = true
    const abs = Math.abs(value)
    if (abs > maxAbs)
      maxAbs = abs
    if (value < min)
      min = value
    if (value > max)
      max = value
  }

  if (!found)
    return { domain: [0, 1], scaleFactor: 1 }

  const scaleFactor = maxAbs > SAFE_SCALE_THRESHOLD
    ? 10 ** Math.floor(Math.log10(maxAbs))
    : 1
  buffered.push(min / scaleFactor, max / scaleFactor)
  const extent = computeFiniteExtent(buffered, { centerZero: options?.centerZero ?? false })
  return {
    domain: extent ? [extent.min, extent.max] : [0, 1],
    scaleFactor,
  }
}

function formatScaledNumericTick(value: ChartValue, scaleFactor: number): string {
  if (typeof value !== 'number')
    return String(value)
  if (!Number.isFinite(value))
    return ''
  if (value === 0)
    return '0'
  if (scaleFactor === 1)
    return formatCompactAxisNumber(value)
  const restored = value * scaleFactor
  if (Number.isFinite(restored))
    return formatCompactAxisNumber(restored)
  const baseExp = Math.round(Math.log10(scaleFactor))
  const sign = value < 0 ? '-' : ''
  const abs = Math.abs(value)
  const extraExp = Math.floor(Math.log10(abs))
  const mantissa = abs / (10 ** extraExp)
  return `${sign}${mantissa.toFixed(1)}e+${baseExp + extraExp}`
}

function makeCategoryLabelFormatter(source: ChartResult): (value: ChartValue) => string {
  return (value: ChartValue) => {
    const index = Number(value)
    if (Number.isInteger(index) && index >= 0)
      return chartCategoryLabel(source, index)
    return String(value)
  }
}

function mergeTooltipInput(
  input: ChartTooltipInput<unknown, ChartValue, ChartValue, 'dom'> | false | undefined,
  content: NonNullable<ChartTooltipOptions<unknown, ChartValue, ChartValue>['content']>,
): ChartTooltipInput<unknown, ChartValue, ChartValue, 'dom'> | false | undefined {
  if (!input)
    return input
  if ('use' in input)
    return { ...input, content: input.content ?? content }
  return { use: input, content }
}

function isResultDatum(value: unknown): value is ChartResultDatum {
  return typeof value === 'object'
    && value !== null
    && 'rowKind' in value
    && (value.rowKind === 'category' || value.rowKind === 'coordinate' || value.rowKind === 'slice')
}

function finalizeChartDefinition(
  source: ChartResult,
  options: BuildChartResultOptions,
  partial: {
    guides?: false
    scales: StaticChartDefinition<unknown, ChartValue, ChartValue, 'dom'>['scales']
    marks: StaticChartDefinition<unknown, ChartValue, ChartValue, 'dom'>['marks']
    interactiveFocus: NonNullable<StaticChartDefinition<unknown, ChartValue, ChartValue, 'dom'>['focus']>
    focusRing?: boolean
  },
): StaticChartDefinition<unknown, ChartValue, ChartValue, 'dom'> {
  const base = {
    theme: WARM_PRECISION_CHART_THEME,
    ...(partial.guides === false ? { guides: false as const } : {}),
    scales: partial.scales,
    marks: partial.marks,
  }
  if (!options.interactive) {
    return {
      ...base,
      focus: false,
      keyboard: false,
      tooltip: false,
    }
  }
  const mergedTooltip = mergeTooltipInput(options.tooltip, createChartResultTooltipContent(source))
  return {
    ...base,
    focus: partial.interactiveFocus,
    ...(partial.focusRing !== undefined ? { focusRing: partial.focusRing } : {}),
    keyboard: true,
    ...(mergedTooltip !== undefined ? { tooltip: mergedTooltip } : {}),
  }
}

/**
 * Datum-kind-aware tooltip content formatter shared across all 9 `ChartShape`s
 * and mixed Cartesian charts so internal category keys (`"0"`, `"1"`) and
 * polar radian angles never leak into tooltips.
 */
export function createChartResultTooltipContent(
  source: ChartResult,
): (points: readonly ChartPoint<unknown, ChartValue, ChartValue>[], context: ChartTooltipContentContext) => ChartTooltipContent {
  return (points, context) => {
    if (points.length === 0)
      return { rows: [] }

    const primary = context.primaryPoint ?? points[0]!
    const datum = primary.datum
    if (!isResultDatum(datum))
      return { rows: [] }

    if (datum.rowKind === 'coordinate') {
      const rows = [
        { label: 'x', value: formatChartTooltipNumber(datum.x) },
        { label: 'y', value: formatChartTooltipNumber(datum.y) },
      ]
      if (datum.r !== undefined)
        rows.push({ label: 'r', value: formatChartTooltipNumber(datum.r) })
      return {
        title: datum.seriesName,
        color: datum.color,
        rows,
      }
    }

    if (datum.rowKind === 'slice') {
      const sliceLabel = chartCategoryLabel(source, datum.sliceIndex)
      const rows = [
        {
          label: 'Value',
          value: formatChartTooltipNumber(datum.rawValue),
          color: datum.color,
          active: true,
        },
      ]
      if (CIRCULAR_CHART_SHAPES.has(source.shape)) {
        rows.push({
          label: 'Share',
          value: `${Math.round(datum.share * 100)}%`,
          color: '',
          active: false,
        })
      }
      return {
        title: sliceLabel,
        color: datum.color,
        rows,
      }
    }

    // Category datum (`bar`, `line`, `area`, `radar`)
    const categoryLabel = chartCategoryLabel(source, datum.categoryIndex)
    const seenSeries = new Set<number>()
    const rows: Array<{ label: string, value: string, color: string, active: boolean }> = []
    for (const point of points) {
      const pointDatum = point.datum
      if (!isResultDatum(pointDatum) || pointDatum.rowKind !== 'category')
        continue
      if (seenSeries.has(pointDatum.seriesIndex))
        continue
      seenSeries.add(pointDatum.seriesIndex)
      rows.push({
        label: pointDatum.seriesName,
        value: formatChartTooltipNumber(pointDatum.value),
        color: pointDatum.color,
        active: pointDatum.seriesIndex === datum.seriesIndex,
      })
    }
    return {
      title: categoryLabel,
      rows,
    }
  }
}

/**
 * Split focus strategy for mixed Cartesian charts that combine categorical
 * marks (`x`) with coordinate marks (`xPoint`).
 */
function createMixedCartesianFocusStrategy(): ChartFocusStrategy<unknown, ChartValue, ChartValue> {
  const group: ChartFocusStrategy<unknown, ChartValue, ChartValue>['group'] = (points, { point }) => {
    const datum = point.datum
    if (isResultDatum(datum) && datum.rowKind === 'coordinate')
      return [point]
    const seenGroups = new Set<string | number | null>()
    const result: ChartPoint<unknown, ChartValue, ChartValue>[] = [point]
    seenGroups.add(point.group)
    for (const candidate of points) {
      if (candidate === point)
        continue
      const candidateDatum = candidate.datum
      if (!isResultDatum(candidateDatum) || candidateDatum.rowKind !== 'category')
        continue
      if (candidate.xValue !== point.xValue)
        continue
      if (seenGroups.has(candidate.group))
        continue
      seenGroups.add(candidate.group)
      result.push(candidate)
    }
    return result
  }

  const resolve: ChartFocusStrategy<unknown, ChartValue, ChartValue>['resolve'] = (points, { x, y, maxDistance }) => {
    let bestDirectCoord: ChartPoint<unknown, ChartValue, ChartValue> | undefined
    let bestDirectCoordDist = Number.POSITIVE_INFINITY
    let bestFallbackCoord: ChartPoint<unknown, ChartValue, ChartValue> | undefined
    let bestFallbackCoordDist = Number.POSITIVE_INFINITY
    let bestCategory: ChartPoint<unknown, ChartValue, ChartValue> | undefined
    let bestCategoryDx = Number.POSITIVE_INFINITY
    let bestCategoryDy = Number.POSITIVE_INFINITY

    for (const point of points) {
      const datum = point.datum
      if (!isResultDatum(datum))
        continue
      if (datum.rowKind === 'coordinate') {
        const dist = Math.hypot(point.x - x, point.y - y)
        const directHitRadius = Math.min(maxDistance, Math.max(datum.renderedRadius + 4, 12))
        if (dist <= directHitRadius && dist < bestDirectCoordDist) {
          bestDirectCoordDist = dist
          bestDirectCoord = point
        }
        if (dist <= maxDistance && dist < bestFallbackCoordDist) {
          bestFallbackCoordDist = dist
          bestFallbackCoord = point
        }
      }
      else if (datum.rowKind === 'category') {
        const dx = Math.abs(point.x - x)
        if (dx < maxDistance) {
          const dy = Math.abs(point.y - y)
          if (dx < bestCategoryDx || (dx === bestCategoryDx && dy < bestCategoryDy)) {
            bestCategoryDx = dx
            bestCategoryDy = dy
            bestCategory = point
          }
        }
      }
    }

    if (bestDirectCoord)
      return [bestDirectCoord]
    if (bestCategory)
      return group(points, { point: bestCategory })
    if (bestFallbackCoord)
      return [bestFallbackCoord]
    return []
  }

  const navigation: ChartFocusStrategy<unknown, ChartValue, ChartValue>['navigation'] = (points) => {
    const seenCategories = new Set<ChartValue>()
    const navigable: ChartPoint<unknown, ChartValue, ChartValue>[] = []
    for (const point of points) {
      const datum = point.datum
      if (!isResultDatum(datum))
        continue
      if (datum.rowKind === 'coordinate') {
        navigable.push(point)
      }
      else if (datum.rowKind === 'category') {
        if (seenCategories.has(point.xValue))
          continue
        seenCategories.add(point.xValue)
        navigable.push(point)
      }
    }
    return navigable.sort((left, right) => left.x - right.x || left.y - right.y)
  }

  return { resolve, group, navigation }
}

function bubbleRadius(r: number | undefined): number {
  if (r === undefined)
    return 3
  if (!Number.isFinite(r) || r <= 0)
    return 0
  return Math.max(Math.min(r, 20), 2)
}

function buildCategoryRows(params: {
  series: ChartSeries
  seriesIndex: number
  seriesKey: string
  seriesName: string
  color: string
  scaleFactor: number
  fallbackPlotValue: number
}): CategoryDatum[] {
  const vals = seriesValues(params.series)
  const rows: CategoryDatum[] = []
  for (let idx = 0; idx < vals.length; idx++) {
    const raw = vals[idx]!
    const finite = Number.isFinite(raw)
    rows.push({
      rowKind: 'category',
      id: `${params.seriesKey}:${idx}`,
      categoryKey: String(idx),
      categoryIndex: idx,
      seriesIndex: params.seriesIndex,
      seriesKey: params.seriesKey,
      seriesName: params.seriesName,
      value: finite ? raw : 0,
      plotValue: finite ? raw / params.scaleFactor : params.fallbackPlotValue,
      color: params.color,
    })
  }
  return rows
}

function buildCoordinateRows(params: {
  series: ChartSeries
  seriesIndex: number
  seriesKey: string
  seriesName: string
  color: string
  isBubble: boolean
  xScaleFactor: number
  yScaleFactor: number
}): CoordinateDatum[] {
  const pts = seriesPoints(params.series)
  const rows: CoordinateDatum[] = []
  for (let idx = 0; idx < pts.length; idx++) {
    const pt = pts[idx]!
    if (!Number.isFinite(pt.x) || !Number.isFinite(pt.y))
      continue
    const renderedRadius = params.isBubble ? bubbleRadius(pt.r) : 3
    rows.push({
      rowKind: 'coordinate',
      id: `${params.seriesKey}:pt:${idx}`,
      seriesIndex: params.seriesIndex,
      seriesKey: params.seriesKey,
      seriesName: params.seriesName,
      x: pt.x,
      y: pt.y,
      plotX: pt.x / params.xScaleFactor,
      plotY: pt.y / params.yScaleFactor,
      r: params.isBubble && pt.r !== undefined && Number.isFinite(pt.r) ? pt.r : undefined,
      renderedRadius,
      color: params.color,
    })
  }
  return rows
}

function buildSliceRows(source: ChartResult): {
  rows: SliceDatum[]
  rawCount: number
} {
  const first = source.series[0]
  const rawValues = first ? seriesValues(first) : []
  const clamped = rawValues.map(value => (Number.isFinite(value) ? Math.max(value, 0) : 0))

  let maxVal = 0
  for (const value of clamped) {
    if (value > maxVal)
      maxVal = value
  }

  let scaledTotal = 0
  if (maxVal > 0) {
    for (const value of clamped)
      scaledTotal += value / maxVal
  }

  const rows: SliceDatum[] = []
  for (let index = 0; index < clamped.length; index++) {
    const value = clamped[index]!
    if (value <= 0)
      continue
    const normalized = maxVal > 0 ? value / maxVal : 0
    rows.push({
      rowKind: 'slice',
      id: `slice:${index}`,
      sliceIndex: index,
      categoryKey: String(index),
      rawValue: value,
      plotValue: normalized,
      share: scaledTotal > 0 ? normalized / scaledTotal : 0,
      color: chartSeriesColor(index),
    })
  }

  return { rows, rawCount: clamped.length }
}

function buildCartesianDefinition(
  source: ChartResult,
  options: BuildChartResultOptions,
): StaticChartDefinition<unknown, ChartValue, ChartValue, 'dom'> {
  function* allYValues(): Generator<number> {
    for (const series of source.series) {
      for (const value of seriesValues(series))
        yield value
      for (const point of seriesPoints(series))
        yield point.y
    }
  }
  function* allPointXs(): Generator<number> {
    for (const series of source.series) {
      for (const point of seriesPoints(series))
        yield point.x
    }
  }

  const { domain: yDomain, scaleFactor: yScaleFactor } = computeScaledAxisDomain(allYValues(), { includeZero: true })
  const yBaseline = Math.max(yDomain[0], 0)
  const formatCategoryLabel = makeCategoryLabelFormatter(source)

  const classified = source.series.map((series, index) => {
    const shape = chartShapeOf(source, series)
    const vals = seriesValues(series)
    const pts = seriesPoints(series)
    const isCoordinateSeries = pts.length > 0
    const isCategoricalSeries = !isCoordinateSeries && vals.length > 0
    return {
      series,
      index,
      shape,
      isCoordinateSeries,
      isCategoricalSeries,
      color: chartSeriesColor(index),
      seriesKey: chartSeriesId(series, index),
      seriesName: chartSeriesName(series, index),
    }
  })

  let maxValuesLen = 0
  let hasCategoricalBar = false
  let hasCategoricalLineOrArea = false
  let hasCategoricalDot = false
  let hasCategorical = false
  let hasCoordinate = false

  for (const item of classified) {
    if (item.isCategoricalSeries) {
      hasCategorical = true
      if (item.shape === 'bar')
        hasCategoricalBar = true
      else if (item.shape === 'line' || item.shape === 'area')
        hasCategoricalLineOrArea = true
      else if (item.shape === 'scatter' || item.shape === 'bubble')
        hasCategoricalDot = true
      const len = seriesValues(item.series).length
      if (len > maxValuesLen)
        maxValuesLen = len
    }
    else if (item.isCoordinateSeries) {
      hasCoordinate = true
    }
  }

  // If no series carries data, pick the default axis family from the chart's own shape.
  if (!hasCategorical && !hasCoordinate) {
    if (source.shape === 'scatter' || source.shape === 'bubble')
      hasCoordinate = true
    else
      hasCategorical = true
  }

  const { domain: xPointDomain, scaleFactor: xScaleFactor } = hasCoordinate
    ? computeScaledAxisDomain(allPointXs(), { centerZero: true })
    : { domain: [0, 1] as [number, number], scaleFactor: 1 }

  const isMixed = hasCategorical && hasCoordinate
  const marks: ChartMark<unknown, ChartValue, ChartValue, ChartValue, ChartValue, string, string>[] = []

  const categoryCount = Math.max(source.labels.length, maxValuesLen, 1)
  const categoryKeys = Array.from({ length: categoryCount }, (_, i) => String(i))

  const isPureCategoricalBar = hasCategoricalBar && !hasCategoricalLineOrArea && !hasCategoricalDot && !hasCoordinate

  // Add hover band behind pure bar charts, or dashed vertical guide behind pure line/area charts.
  if (options.interactive && isPureCategoricalBar) {
    marks.push(
      crosshair({
        x: {
          band: {
            fill: 'var(--hover-veil)',
            fillOpacity: 1,
          },
        },
        y: false,
      }),
    )
  }
  else if (options.interactive && hasCategoricalLineOrArea && !hasCategoricalBar && !hasCoordinate) {
    marks.push(
      crosshair({
        x: { stroke: 'var(--border)', strokeDasharray: '3 3' },
        y: false,
      }),
    )
  }

  // Draw a solid zero-baseline rule when Cartesian data crosses below zero.
  if (yDomain[0] < 0 && yDomain[1] >= 0) {
    marks.push(
      ruleY([0], {
        id: 'chart-zero-baseline',
        stroke: 'var(--border)',
        strokeWidth: 1,
      }),
    )
  }

  // Collect all categorical bar series rows into one grouped barY mark so multiple bar series sit side by side.
  const barRows: CategoryDatum[] = []
  for (const item of classified) {
    if (item.shape !== 'bar' || !item.isCategoricalSeries)
      continue
    barRows.push(...buildCategoryRows({
      series: item.series,
      seriesIndex: item.index,
      seriesKey: item.seriesKey,
      seriesName: item.seriesName,
      color: item.color,
      scaleFactor: yScaleFactor,
      fallbackPlotValue: 0,
    }))
  }
  if (barRows.length > 0) {
    marks.push(
      withMinBarHeight(
        barY(barRows, {
          id: 'chart-bars',
          x: 'categoryKey',
          y: 'plotValue',
          z: 'seriesKey',
          color: 'seriesKey',
          key: 'id',
          fill: row => row.color,
          layout: group({ padding: 0.14 }),
          radius: { end: 2 },
        }),
        { minHeight: 1, stacked: false },
      ),
    )
  }

  // Emit line, area, coordinate-bar, scatter, and bubble series marks in series order.
  for (const item of classified) {
    if (item.isCategoricalSeries && (item.shape === 'line' || item.shape === 'area')) {
      const rows = buildCategoryRows({
        series: item.series,
        seriesIndex: item.index,
        seriesKey: item.seriesKey,
        seriesName: item.seriesName,
        color: item.color,
        scaleFactor: yScaleFactor,
        fallbackPlotValue: 0,
      })
      if (item.shape === 'area' && rows.length > 0) {
        marks.push(
          areaY(rows, {
            id: `chart-area-${item.index}`,
            x: 'categoryKey',
            y1: yBaseline,
            y2: 'plotValue',
            z: 'seriesKey',
            color: 'seriesKey',
            key: 'id',
            fill: item.color,
            fillOpacity: 0.18,
          }),
        )
      }
      if (rows.length > 0) {
        marks.push(
          lineY(rows, {
            id: `chart-line-${item.index}`,
            x: 'categoryKey',
            y: 'plotValue',
            z: 'seriesKey',
            color: 'seriesKey',
            key: 'id',
            stroke: item.color,
            strokeWidth: 2,
          }),
        )
      }
    }
    else if (item.isCategoricalSeries && (item.shape === 'scatter' || item.shape === 'bubble')) {
      const rows = buildCategoryRows({
        series: item.series,
        seriesIndex: item.index,
        seriesKey: item.seriesKey,
        seriesName: item.seriesName,
        color: item.color,
        scaleFactor: yScaleFactor,
        fallbackPlotValue: 0,
      })
      if (rows.length > 0) {
        marks.push(
          dot(rows, {
            id: `chart-dot-${item.index}`,
            x: 'categoryKey',
            y: 'plotValue',
            z: 'seriesKey',
            color: 'seriesKey',
            key: 'id',
            r: 3,
            fill: item.color,
            fillOpacity: item.shape === 'bubble' ? 0.55 : 1,
          }),
        )
      }
    }
    else if (item.isCoordinateSeries) {
      const isBubble = item.shape === 'bubble'
      const rows = buildCoordinateRows({
        series: item.series,
        seriesIndex: item.index,
        seriesKey: item.seriesKey,
        seriesName: item.seriesName,
        color: item.color,
        isBubble,
        xScaleFactor,
        yScaleFactor,
      })
      if (rows.length === 0)
        continue
      const xScaleOpt = isMixed ? { xScale: 'xPoint' as const } : {}
      if (item.shape === 'bar') {
        marks.push(
          withMinBarHeight(
            barY(rows, {
              id: `chart-coord-bar-${item.index}`,
              x: 'plotX',
              y: 'plotY',
              ...xScaleOpt,
              z: 'seriesKey',
              color: 'seriesKey',
              key: 'id',
              fill: item.color,
              radius: { end: 2 },
            }),
            { minHeight: 1, stacked: false },
          ),
        )
      }
      else if (item.shape === 'line' || item.shape === 'area') {
        if (item.shape === 'area') {
          marks.push(
            areaY(rows, {
              id: `chart-area-${item.index}`,
              x: 'plotX',
              y1: yBaseline,
              y2: 'plotY',
              ...xScaleOpt,
              z: 'seriesKey',
              color: 'seriesKey',
              key: 'id',
              fill: item.color,
              fillOpacity: 0.18,
            }),
          )
        }
        marks.push(
          lineY(rows, {
            id: `chart-line-${item.index}`,
            x: 'plotX',
            y: 'plotY',
            ...xScaleOpt,
            z: 'seriesKey',
            color: 'seriesKey',
            key: 'id',
            stroke: item.color,
            strokeWidth: 2,
          }),
        )
      }
      else {
        marks.push(
          dot(rows, {
            id: `chart-dot-${item.index}`,
            x: 'plotX',
            y: 'plotY',
            ...xScaleOpt,
            z: 'seriesKey',
            color: 'seriesKey',
            key: 'id',
            r: row => row.renderedRadius,
            fill: item.color,
            fillOpacity: isBubble ? 0.55 : 1,
          }),
        )
      }
    }
  }

  const scales: Record<string, ChartPositionScaleOptions | null> = {
    x: hasCategorical
      ? {
          scale: hasCategoricalBar
            ? scaleBand<string>().domain(categoryKeys).padding(0.22)
            : scalePoint<string>().domain(categoryKeys).padding(0.15),
          axis: {
            line: { stroke: 'var(--border)' },
            ticks: { format: formatCategoryLabel },
            tickLabels: { thin: true, fontSize: 10 },
          },
        }
      : {
          scale: scaleLinear().domain(xPointDomain),
          grid: { stroke: 'var(--border)', strokeDasharray: '3 3' },
          axis: {
            line: { stroke: 'var(--border)' },
            ticks: { format: value => formatScaledNumericTick(value, xScaleFactor) },
            tickLabels: { thin: true, fontSize: 10 },
          },
        },
    y: {
      scale: scaleLinear().domain(yDomain),
      grid: { stroke: 'var(--border)', strokeDasharray: '3 3' },
      axis: {
        line: false,
        ticks: { format: value => formatScaledNumericTick(value, yScaleFactor) },
        tickLabels: { fontSize: 10 },
      },
    },
  }

  if (isMixed) {
    scales.xPoint = {
      channel: 'x',
      scale: scaleLinear().domain(xPointDomain),
      axis: false,
    }
  }

  const interactiveFocus = isMixed
    ? createMixedCartesianFocusStrategy()
    : hasCategorical
      ? 'group-x'
      : 'nearest'

  return finalizeChartDefinition(source, options, {
    scales,
    marks,
    interactiveFocus,
    ...(isPureCategoricalBar ? { focusRing: false } : {}),
  })
}

function buildPolarGridContainer<TDatum>(params: {
  source: ChartResult
  angleScale: PolarAngleOptions<string>
  radiusDomain: [number, number]
  gridShape: 'polygon' | 'circle'
  marks: PolarMark<TDatum, string, number>[]
}): ChartMark<unknown, ChartValue, ChartValue, ChartValue, ChartValue, string, string> {
  const formatCategoryLabel = makeCategoryLabelFormatter(params.source)
  return polar({
    radiusRatio: 0.72,
    inset: 8,
    scales: {
      angle: params.angleScale,
      radius: {
        scale: scaleLinear().domain(params.radiusDomain),
      },
    },
    guides: [
      radialGrid({
        shape: params.gridShape,
        ticks: 4,
        stroke: 'var(--border)',
        strokeDasharray: '2 2',
      }),
      angleGrid({
        labels: true,
        format: formatCategoryLabel,
        stroke: 'var(--border)',
        labelFill: 'var(--muted-foreground)',
        labelFontSize: 10,
      }),
    ],
    marks: params.marks,
  })
}

function buildPieOrDoughnutDefinition(
  source: ChartResult,
  options: BuildChartResultOptions,
): StaticChartDefinition<unknown, ChartValue, ChartValue, 'dom'> {
  const first = source.series[0]
  const resolvedShape = first ? chartShapeOf(source, first) : source.shape
  const { rows: sliceInputs } = buildSliceRows(source)
  const slices = pie(sliceInputs, { value: 'plotValue' })

  return finalizeChartDefinition(source, options, {
    guides: false,
    scales: { x: null, y: null },
    marks: [
      polar({
        radiusRatio: 0.84,
        inset: 8,
        scales: {
          angle: null,
          radius: null,
        },
        marks: [
          radialArc(slices, {
            id: 'chart-pie-arcs',
            key: 'id',
            color: 'id',
            fill: row => row.color,
            innerRadius: resolvedShape === 'doughnut' ? ({ radius }) => radius * 0.55 : 0,
            cornerRadius: 2,
          }),
        ],
      }),
    ],
    interactiveFocus: 'nearest',
    focusRing: false,
  })
}

function buildRadarDefinition(
  source: ChartResult,
  options: BuildChartResultOptions,
): StaticChartDefinition<unknown, ChartValue, ChartValue, 'dom'> {
  function* allRadarValues(): Generator<number> {
    for (const series of source.series) {
      for (const value of seriesValues(series))
        yield value
    }
  }

  const scaleFactor = computeAxisScaleFactor(allRadarValues())
  let maxValuesLen = 0
  let scaledMin = 0
  let scaledMax = 0

  for (const series of source.series) {
    const vals = seriesValues(series)
    if (vals.length > maxValuesLen)
      maxValuesLen = vals.length
    for (const value of vals) {
      if (!Number.isFinite(value))
        continue
      const scaled = value / scaleFactor
      if (scaled < scaledMin)
        scaledMin = scaled
      if (scaled > scaledMax)
        scaledMax = scaled
    }
  }

  const categoryCount = Math.max(source.labels.length, maxValuesLen, 1)
  const categoryKeys = Array.from({ length: categoryCount }, (_, i) => String(i))

  const floor = Math.min(0, scaledMin)
  const ceil = scaledMax > floor
    ? scaledMax
    : floor + Math.max(Math.abs(floor) * 0.1, 1)

  const polarMarks: PolarMark<CategoryDatum, string, number>[] = []
  source.series.forEach((series, seriesIndex) => {
    const vals = seriesValues(series)
    if (vals.length === 0)
      return
    const color = chartSeriesColor(seriesIndex)
    const seriesKey = chartSeriesId(series, seriesIndex)
    const seriesName = chartSeriesName(series, seriesIndex)
    const rows = buildCategoryRows({
      series,
      seriesIndex,
      seriesKey,
      seriesName,
      color,
      scaleFactor,
      fallbackPlotValue: floor,
    })

    polarMarks.push(
      radialArea(rows, {
        id: `chart-radar-area-${seriesIndex}`,
        angle: 'categoryKey',
        radius: 'plotValue',
        radius1: floor,
        key: 'id',
        z: 'seriesKey',
        color: 'seriesKey',
        fill: color,
        fillOpacity: 0.18,
        curve: curveLinearClosed,
      }),
      radialLine(rows, {
        id: `chart-radar-line-${seriesIndex}`,
        angle: 'categoryKey',
        radius: 'plotValue',
        key: 'id',
        z: 'seriesKey',
        color: 'seriesKey',
        stroke: color,
        strokeWidth: 2,
        curve: curveLinearClosed,
      }),
      radialDot(rows, {
        id: `chart-radar-dot-${seriesIndex}`,
        angle: 'categoryKey',
        radius: 'plotValue',
        key: 'id',
        z: 'seriesKey',
        color: 'seriesKey',
        fill: color,
        r: 2.5,
      }),
    )
  })

  if (polarMarks.length === 0) {
    polarMarks.push(
      radialLine([], {
        id: 'chart-radar-empty',
        angle: 'categoryKey',
        radius: 'plotValue',
      }),
    )
  }

  return finalizeChartDefinition(source, options, {
    guides: false,
    scales: { x: null, y: null },
    marks: [
      buildPolarGridContainer({
        source,
        angleScale: {
          scale: scalePoint<string>().domain(categoryKeys),
          wrap: true,
        },
        radiusDomain: [floor, ceil],
        gridShape: 'polygon',
        marks: polarMarks,
      }),
    ],
    interactiveFocus: focusGroupAngle,
  })
}

function buildPolarAreaDefinition(
  source: ChartResult,
  options: BuildChartResultOptions,
): StaticChartDefinition<unknown, ChartValue, ChartValue, 'dom'> {
  const { rows: sliceRows, rawCount } = buildSliceRows(source)
  const categoryCount = Math.max(source.labels.length, rawCount, 1)
  const categoryKeys = Array.from({ length: categoryCount }, (_, i) => String(i))

  return finalizeChartDefinition(source, options, {
    guides: false,
    scales: { x: null, y: null },
    marks: [
      buildPolarGridContainer({
        source,
        angleScale: {
          scale: scaleBand<string>().domain(categoryKeys).padding(0.06),
        },
        radiusDomain: [0, 1],
        gridShape: 'circle',
        marks: [
          radialBarRadius(sliceRows, {
            id: 'chart-polar-area',
            angle: 'categoryKey',
            radius: 'plotValue',
            key: 'id',
            color: 'id',
            fill: row => row.color,
            fillOpacity: 0.82,
            cornerRadius: 2,
            stroke: 'var(--card)',
            strokeWidth: 1.5,
          }),
        ],
      }),
    ],
    interactiveFocus: 'nearest',
    focusRing: false,
  })
}

/**
 * Compile any `ChartResult` (all 9 `CHART_SHAPES` plus mixed Cartesian charts)
 * into a Warm Precision TanStack Charts `StaticChartDefinition`.
 */
export function buildChartResultDefinition(
  source: ChartResult,
  options: BuildChartResultOptions,
): StaticChartDefinition<unknown, ChartValue, ChartValue, 'dom'> {
  if (CIRCULAR_CHART_SHAPES.has(source.shape))
    return buildPieOrDoughnutDefinition(source, options)
  if (source.shape === 'radar')
    return buildRadarDefinition(source, options)
  if (source.shape === 'polarArea')
    return buildPolarAreaDefinition(source, options)
  return buildCartesianDefinition(source, options)
}
