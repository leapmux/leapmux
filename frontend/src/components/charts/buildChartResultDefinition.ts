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
import type { PolarMark } from '@tanstack/charts/polar'
import type { ChartResult, ChartSeries, ChartShape } from '~/components/chat/model/chartResult'
import { areaY, barY, dot, group, lineY } from '@tanstack/charts'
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
import { chartSeriesId, chartSeriesName, seriesPoints, seriesValues } from '~/components/chat/model/chartResult'
import { chartSeriesColor } from '~/styles/chartPalette'
import { formatCompactAxisNumber } from './chartFormatters'
import { WARM_PRECISION_CHART_THEME } from './chartThemeTokens'

const CARTESIAN_SHAPES: ReadonlySet<ChartShape> = new Set(['bar', 'line', 'area', 'scatter', 'bubble'])
const CIRCULAR_SHAPES: ReadonlySet<ChartShape> = new Set(['pie', 'doughnut'])

/** Safe half-span cap so `max - min` never overflows IEEE-754 float64 to `Infinity`. */
const SAFE_EXTENT_LIMIT = Number.MAX_VALUE / 4

export interface BuildChartResultOptions {
  interactive: boolean
  tooltip?: ChartTooltipInput<unknown, ChartValue, ChartValue, 'dom'> | false | undefined
  seriesColors?: readonly string[] | undefined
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
  readonly r?: number | undefined
  readonly renderedRadius: number
  readonly color: string
}

interface SliceDatum {
  readonly rowKind: 'slice'
  readonly id: string
  readonly sliceIndex: number
  readonly categoryKey?: string | undefined
  readonly value: number
  readonly share: number
  readonly color: string
}

type ChartResultDatum = CategoryDatum | CoordinateDatum | SliceDatum

function resolveSeriesShape(source: ChartResult, series: ChartSeries): ChartShape {
  if (series.shape === undefined || series.shape === source.shape)
    return source.shape
  if (CARTESIAN_SHAPES.has(source.shape) && CARTESIAN_SHAPES.has(series.shape))
    return series.shape
  if (CIRCULAR_SHAPES.has(source.shape) && CIRCULAR_SHAPES.has(series.shape))
    return series.shape
  return source.shape
}

function resolveColor(index: number, seriesColors?: readonly string[]): string {
  if (seriesColors && seriesColors.length > 0) {
    const count = seriesColors.length
    return seriesColors[((index % count) + count) % count]!
  }
  return chartSeriesColor(index)
}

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
export function computeFiniteExtent(values: Iterable<number>): { min: number, max: number } | undefined {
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
      return { min: 0, max: 1 }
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

function computeCartesianYDomain(source: ChartResult): [number, number] {
  let min = 0
  let max = 0
  for (const series of source.series) {
    for (const value of seriesValues(series)) {
      if (!Number.isFinite(value))
        continue
      if (value < min)
        min = value
      if (value > max)
        max = value
    }
    for (const point of seriesPoints(series)) {
      if (!Number.isFinite(point.y))
        continue
      if (point.y < min)
        min = point.y
      if (point.y > max)
        max = point.y
    }
  }
  const extent = computeFiniteExtent([min, max])
  if (!extent)
    return [0, 1]
  return [extent.min, extent.max]
}

function computePointXDomain(source: ChartResult): [number, number] {
  function* allPointXs(): Generator<number> {
    for (const series of source.series) {
      for (const point of seriesPoints(series))
        yield point.x
    }
  }
  const extent = computeFiniteExtent(allPointXs())
  return extent ? [extent.min, extent.max] : [0, 1]
}

function formatNumericTick(value: ChartValue): string {
  return typeof value === 'number' ? formatCompactAxisNumber(value) : String(value)
}

function makeCategoryLabelFormatter(source: ChartResult): (value: ChartValue) => string {
  return (value: ChartValue) => {
    const index = Number(value)
    if (Number.isInteger(index) && index >= 0)
      return source.labels[index] ?? `#${index + 1}`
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
        { label: 'x', value: formatCompactAxisNumber(datum.x) },
        { label: 'y', value: formatCompactAxisNumber(datum.y) },
      ]
      if (datum.r !== undefined)
        rows.push({ label: 'r', value: formatCompactAxisNumber(datum.r) })
      return {
        title: datum.seriesName,
        color: datum.color,
        rows,
      }
    }

    if (datum.rowKind === 'slice') {
      const sliceLabel = source.labels[datum.sliceIndex] ?? `#${datum.sliceIndex + 1}`
      const rows = [
        {
          label: 'Value',
          value: formatCompactAxisNumber(datum.value),
          color: datum.color,
          active: true,
        },
      ]
      if (source.shape === 'pie' || source.shape === 'doughnut') {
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
    const categoryLabel = source.labels[datum.categoryIndex] ?? `#${datum.categoryIndex + 1}`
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
        value: formatCompactAxisNumber(pointDatum.value),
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
  if (r === 0)
    return 0
  return Math.max(Math.min(r ?? 3, 20), 2)
}

function buildCartesianDefinition(
  source: ChartResult,
  options: BuildChartResultOptions,
): StaticChartDefinition<unknown, ChartValue, ChartValue, 'dom'> {
  const yDomain = computeCartesianYDomain(source)
  const yBaseline = Math.max(yDomain[0], 0)
  const formatCategoryLabel = makeCategoryLabelFormatter(source)

  const classified = source.series.map((series, index) => ({
    series,
    index,
    shape: resolveSeriesShape(source, series),
    color: resolveColor(index, options.seriesColors),
    seriesKey: chartSeriesId(series, index),
    seriesName: chartSeriesName(series, index),
  }))

  let maxValuesLen = 0
  let hasBar = false
  let hasCategorical = false
  let hasCoordinate = false

  for (const item of classified) {
    if (item.shape === 'bar' || item.shape === 'line' || item.shape === 'area') {
      hasCategorical = true
      if (item.shape === 'bar')
        hasBar = true
      const len = seriesValues(item.series).length
      if (len > maxValuesLen)
        maxValuesLen = len
    }
    else if (item.shape === 'scatter' || item.shape === 'bubble') {
      if (seriesPoints(item.series).length > 0 || !hasCategorical)
        hasCoordinate = true
    }
  }

  // If the chart itself is a categorical shape with zero series data, still build categorical axes.
  if (!hasCategorical && !hasCoordinate) {
    if (source.shape === 'scatter' || source.shape === 'bubble')
      hasCoordinate = true
    else
      hasCategorical = true
  }

  const isMixed = hasCategorical && hasCoordinate
  const marks: ChartMark<unknown, ChartValue, ChartValue, ChartValue, ChartValue, string, string>[] = []

  const categoryCount = Math.max(source.labels.length, maxValuesLen, 1)
  const categoryKeys = Array.from({ length: categoryCount }, (_, i) => String(i))

  // Add crosshair behind marks for pure line/area interactive charts
  if (options.interactive && hasCategorical && !hasBar && !hasCoordinate) {
    marks.push(
      crosshair({
        x: { stroke: 'var(--border)', strokeDasharray: '3 3' },
        y: false,
      }),
    )
  }

  // Collect all bar series rows into one grouped barY mark so multiple bar series sit side by side.
  const barRows: CategoryDatum[] = []
  for (const item of classified) {
    if (item.shape !== 'bar')
      continue
    const vals = seriesValues(item.series)
    for (let idx = 0; idx < vals.length; idx++) {
      barRows.push({
        rowKind: 'category',
        id: `${item.seriesKey}:${idx}`,
        categoryKey: String(idx),
        categoryIndex: idx,
        seriesIndex: item.index,
        seriesKey: item.seriesKey,
        seriesName: item.seriesName,
        value: vals[idx]!,
        color: item.color,
      })
    }
  }
  if (barRows.length > 0) {
    marks.push(
      barY(barRows, {
        id: 'chart-bars',
        x: 'categoryKey',
        y: 'value',
        z: 'seriesKey',
        color: 'seriesKey',
        key: 'id',
        fill: row => row.color,
        layout: group({ padding: 0.14 }),
        radius: { end: 2 },
      }),
    )
  }

  // Emit line, area, scatter, and bubble series marks in series order.
  for (const item of classified) {
    if (item.shape === 'line' || item.shape === 'area') {
      const vals = seriesValues(item.series)
      const rows: CategoryDatum[] = vals.map((value, idx) => ({
        rowKind: 'category',
        id: `${item.seriesKey}:${idx}`,
        categoryKey: String(idx),
        categoryIndex: idx,
        seriesIndex: item.index,
        seriesKey: item.seriesKey,
        seriesName: item.seriesName,
        value,
        color: item.color,
      }))
      if (item.shape === 'area' && rows.length > 0) {
        marks.push(
          areaY(rows, {
            id: `chart-area-${item.index}`,
            x: 'categoryKey',
            y1: yBaseline,
            y2: 'value',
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
            y: 'value',
            z: 'seriesKey',
            color: 'seriesKey',
            key: 'id',
            stroke: item.color,
            strokeWidth: 2,
          }),
        )
      }
    }
    else if (item.shape === 'scatter' || item.shape === 'bubble') {
      const pts = seriesPoints(item.series)
      const isBubble = item.shape === 'bubble'
      const rows: CoordinateDatum[] = pts.map((pt, idx) => {
        const renderedRadius = isBubble ? bubbleRadius(pt.r) : 3
        return {
          rowKind: 'coordinate',
          id: `${item.seriesKey}:pt:${idx}`,
          seriesIndex: item.index,
          seriesKey: item.seriesKey,
          seriesName: item.seriesName,
          x: pt.x,
          y: pt.y,
          r: isBubble ? pt.r : undefined,
          renderedRadius,
          color: item.color,
        }
      })
      if (rows.length > 0) {
        marks.push(
          dot(rows, {
            id: `chart-dot-${item.index}`,
            x: 'x',
            y: 'y',
            ...(isMixed ? { xScale: 'xPoint' } : {}),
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

  const xPointDomain = hasCoordinate ? computePointXDomain(source) : [0, 1] as [number, number]
  const scales: Record<string, ChartPositionScaleOptions | null> = {
    x: hasCategorical
      ? {
          scale: hasBar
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
            ticks: { format: formatNumericTick },
            tickLabels: { thin: true, fontSize: 10 },
          },
        },
    y: {
      scale: scaleLinear().domain(yDomain),
      grid: { stroke: 'var(--border)', strokeDasharray: '3 3' },
      axis: {
        line: false,
        ticks: { format: formatNumericTick },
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

  const tooltipContent = createChartResultTooltipContent(source)
  const focus = options.interactive
    ? (isMixed
        ? createMixedCartesianFocusStrategy()
        : hasCategorical
          ? 'group-x'
          : 'nearest')
    : false

  const mergedTooltip = mergeTooltipInput(options.tooltip, tooltipContent)

  return {
    theme: WARM_PRECISION_CHART_THEME,
    scales,
    marks,
    ...(options.interactive
      ? {
          focus,
          keyboard: true,
          ...(mergedTooltip !== undefined ? { tooltip: mergedTooltip } : {}),
        }
      : {
          focus: false,
          keyboard: false,
          tooltip: false,
        }),
  }
}

function buildPieOrDoughnutDefinition(
  source: ChartResult,
  options: BuildChartResultOptions,
): StaticChartDefinition<unknown, ChartValue, ChartValue, 'dom'> {
  const first = source.series[0]
  const rawValues = first ? seriesValues(first) : []
  const clamped = rawValues.map(value => (Number.isFinite(value) ? Math.max(value, 0) : 0))
  const total = clamped.reduce((sum, value) => sum + value, 0)

  const sliceInputs: SliceDatum[] = []
  for (let index = 0; index < clamped.length; index++) {
    const value = clamped[index]!
    if (value <= 0)
      continue
    sliceInputs.push({
      rowKind: 'slice',
      id: `slice:${index}`,
      sliceIndex: index,
      value,
      share: total > 0 ? value / total : 0,
      color: resolveColor(index, options.seriesColors),
    })
  }

  const slices = pie(sliceInputs, { value: 'value' })
  const tooltipContent = createChartResultTooltipContent(source)
  const mergedTooltip = mergeTooltipInput(options.tooltip, tooltipContent)

  return {
    theme: WARM_PRECISION_CHART_THEME,
    guides: false,
    scales: {
      x: null,
      y: null,
    },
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
            innerRadius: source.shape === 'doughnut' ? ({ radius }) => radius * 0.55 : 0,
            cornerRadius: 2,
          }),
        ],
      }),
    ],
    ...(options.interactive
      ? {
          focus: 'nearest',
          keyboard: true,
          ...(mergedTooltip !== undefined ? { tooltip: mergedTooltip } : {}),
        }
      : {
          focus: false,
          keyboard: false,
          tooltip: false,
        }),
  }
}

function buildRadarDefinition(
  source: ChartResult,
  options: BuildChartResultOptions,
): StaticChartDefinition<unknown, ChartValue, ChartValue, 'dom'> {
  const formatCategoryLabel = makeCategoryLabelFormatter(source)
  let maxValuesLen = 0
  let minVal = 0
  let maxVal = 0

  for (const series of source.series) {
    const vals = seriesValues(series)
    if (vals.length > maxValuesLen)
      maxValuesLen = vals.length
    for (const value of vals) {
      if (!Number.isFinite(value))
        continue
      if (value < minVal)
        minVal = value
      if (value > maxVal)
        maxVal = value
    }
  }

  const categoryCount = Math.max(source.labels.length, maxValuesLen, 1)
  const categoryKeys = Array.from({ length: categoryCount }, (_, i) => String(i))

  const floor = clampExtentBound(Math.min(0, minVal))
  const clampedMax = clampExtentBound(maxVal)
  let ceil = clampedMax > floor ? clampedMax : floor + 1
  if (ceil === floor)
    ceil = floor + Math.max(Math.abs(floor) * 0.1, 1)
  if (!Number.isFinite(ceil - floor)) {
    ceil = SAFE_EXTENT_LIMIT
  }

  const polarMarks: PolarMark<CategoryDatum, string, number>[] = []
  source.series.forEach((series, seriesIndex) => {
    const vals = seriesValues(series)
    if (vals.length === 0)
      return
    const color = resolveColor(seriesIndex, options.seriesColors)
    const seriesKey = chartSeriesId(series, seriesIndex)
    const seriesName = chartSeriesName(series, seriesIndex)
    const rows: CategoryDatum[] = vals.map((value, idx) => ({
      rowKind: 'category',
      id: `${seriesKey}:${idx}`,
      categoryKey: String(idx),
      categoryIndex: idx,
      seriesIndex,
      seriesKey,
      seriesName,
      value: Number.isFinite(value) ? value : floor,
      color,
    }))

    polarMarks.push(
      radialArea(rows, {
        id: `chart-radar-area-${seriesIndex}`,
        angle: 'categoryKey',
        radius: 'value',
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
        radius: 'value',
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
        radius: 'value',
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
        radius: 'value',
      }),
    )
  }

  const tooltipContent = createChartResultTooltipContent(source)
  const mergedTooltip = mergeTooltipInput(options.tooltip, tooltipContent)

  return {
    theme: WARM_PRECISION_CHART_THEME,
    guides: false,
    scales: {
      x: null,
      y: null,
    },
    marks: [
      polar({
        radiusRatio: 0.72,
        inset: 8,
        scales: {
          angle: {
            scale: scalePoint<string>().domain(categoryKeys),
            wrap: true,
          },
          radius: {
            scale: scaleLinear().domain([floor, ceil]),
          },
        },
        guides: [
          radialGrid({
            shape: 'polygon',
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
        marks: polarMarks,
      }),
    ],
    ...(options.interactive
      ? {
          focus: focusGroupAngle,
          keyboard: true,
          ...(mergedTooltip !== undefined ? { tooltip: mergedTooltip } : {}),
        }
      : {
          focus: false,
          keyboard: false,
          tooltip: false,
        }),
  }
}

function buildPolarAreaDefinition(
  source: ChartResult,
  options: BuildChartResultOptions,
): StaticChartDefinition<unknown, ChartValue, ChartValue, 'dom'> {
  const formatCategoryLabel = makeCategoryLabelFormatter(source)
  const first = source.series[0]
  const rawValues = first ? seriesValues(first) : []
  const clamped = rawValues.map(value => (Number.isFinite(value) ? Math.max(value, 0) : 0))
  const total = clamped.reduce((sum, value) => sum + value, 0)

  let maxVal = 0
  for (const value of clamped) {
    if (value > maxVal)
      maxVal = value
  }
  const ceil = maxVal > 0 ? clampExtentBound(maxVal) : 1

  const categoryCount = Math.max(source.labels.length, clamped.length, 1)
  const categoryKeys = Array.from({ length: categoryCount }, (_, i) => String(i))

  const sliceRows: SliceDatum[] = []
  for (let index = 0; index < clamped.length; index++) {
    const value = clamped[index]!
    if (value <= 0)
      continue
    sliceRows.push({
      rowKind: 'slice',
      id: `slice:${index}`,
      sliceIndex: index,
      categoryKey: String(index),
      value,
      share: total > 0 ? value / total : 0,
      color: resolveColor(index, options.seriesColors),
    })
  }

  const tooltipContent = createChartResultTooltipContent(source)
  const mergedTooltip = mergeTooltipInput(options.tooltip, tooltipContent)

  return {
    theme: WARM_PRECISION_CHART_THEME,
    guides: false,
    scales: {
      x: null,
      y: null,
    },
    marks: [
      polar({
        radiusRatio: 0.72,
        inset: 8,
        scales: {
          angle: {
            scale: scaleBand<string>().domain(categoryKeys).padding(0.06),
          },
          radius: {
            scale: scaleLinear().domain([0, ceil]),
          },
        },
        guides: [
          radialGrid({
            shape: 'circle',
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
        marks: [
          radialBarRadius(sliceRows, {
            id: 'chart-polar-area',
            angle: 'categoryKey',
            radius: 'value',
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
    ...(options.interactive
      ? {
          focus: 'nearest',
          keyboard: true,
          ...(mergedTooltip !== undefined ? { tooltip: mergedTooltip } : {}),
        }
      : {
          focus: false,
          keyboard: false,
          tooltip: false,
        }),
  }
}

/**
 * Compile any `ChartResult` (all 9 `CHART_SHAPES` plus mixed Cartesian charts)
 * into a Warm Precision TanStack Charts `StaticChartDefinition`.
 */
export function buildChartResultDefinition(
  source: ChartResult,
  options: BuildChartResultOptions,
): StaticChartDefinition<unknown, ChartValue, ChartValue, 'dom'> {
  if (CIRCULAR_SHAPES.has(source.shape))
    return buildPieOrDoughnutDefinition(source, options)
  if (source.shape === 'radar')
    return buildRadarDefinition(source, options)
  if (source.shape === 'polarArea')
    return buildPolarAreaDefinition(source, options)
  return buildCartesianDefinition(source, options)
}
