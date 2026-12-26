import type { ChartFocusStrategy, ChartTooltipContentContext } from '@tanstack/charts'
import type { ChartResult } from '~/components/chat/model/chartResult'
import { createChartScene } from '@tanstack/charts'
import { renderChartSvg } from '@tanstack/charts/svg'
import { describe, expect, it } from 'vitest'
import { CHART_SHAPES } from '~/components/chat/model/chartResult'
import {
  buildChartResultDefinition,
  computeFiniteExtent,
  createChartResultTooltipContent,
} from './buildChartResultDefinition'
import { renderChartResultSvg } from './renderChartResultSvg'

const EMPTY_TOOLTIP_CONTEXT: ChartTooltipContentContext = {
  pinned: false,
  xLabel: 'x',
  yLabel: 'y',
  formatX: value => String(value),
  formatY: value => String(value),
}

function assertCleanSvg(svg: string): void {
  expect(svg).toContain('<svg')
  expect(svg).toContain('role="img"')
  expect(svg).not.toContain('NaN')
  expect(svg).not.toContain('Infinity')
  expect(svg).not.toContain('<script')
  expect(svg).not.toContain('</style')
}

function sampleChartForShape(shape: ChartResult['shape']): ChartResult {
  if (shape === 'scatter') {
    return {
      shape: 'scatter',
      title: 'Scatter plot',
      labels: [],
      series: [{ label: 'Points', points: [{ x: 1, y: 2 }, { x: 4, y: 8 }, { x: 9, y: 5 }] }],
    }
  }
  if (shape === 'bubble') {
    return {
      shape: 'bubble',
      title: 'Bubble plot',
      labels: [],
      series: [{ label: 'Bubbles', points: [{ x: 2, y: 5, r: 6 }, { x: 7, y: 12, r: 0 }, { x: 10, y: 3, r: 40 }] }],
    }
  }
  return {
    shape,
    title: `Chart ${shape}`,
    labels: ['Speed', 'Quality', 'Safety', 'Cost'],
    series: [
      { label: 'Alpha', values: [12, 24, 18, 30] },
      ...(shape === 'pie' || shape === 'doughnut' || shape === 'polarArea'
        ? []
        : [{ label: 'Beta', values: [8, 16, 22, 14] }]),
    ],
  }
}

describe('buildChartResultDefinition', () => {
  it('compiles and renders all 9 ChartShapes to finite, script-free SVG', () => {
    for (const shape of CHART_SHAPES) {
      const source = sampleChartForShape(shape)
      const svg = renderChartResultSvg(source, { idPrefix: `test-${shape}-` })
      assertCleanSvg(svg)
      expect(svg).toContain('class="ts-chart export-chart-svg"')
      expect(svg).toContain('var(--chart-series-1)')
    }
  })

  it('draws grouped bars as rounded paths and renders flat [0, 0] series without NaN', () => {
    const grouped: ChartResult = {
      shape: 'bar',
      title: 'Quarterly',
      labels: ['Q1', 'Q2'],
      series: [
        { label: 'A', values: [10, 20] },
        { label: 'B', values: [15, 25] },
      ],
    }
    const groupedSvg = renderChartResultSvg(grouped)
    assertCleanSvg(groupedSvg)
    const barPaths = groupedSvg.match(/<g [^>]*class="[^"]*ts-chart__bar-y[^"]*"[\s\S]*?<\/g>/)?.[0]?.match(/<path\b/g) ?? []
    expect(barPaths).toHaveLength(4)

    const flat: ChartResult = {
      shape: 'bar',
      title: 'Flat',
      labels: ['A', 'B'],
      series: [{ label: 'Zero', values: [0, 0] }],
    }
    const flatSvg = renderChartResultSvg(flat)
    assertCleanSvg(flatSvg)
    const flatPaths = flatSvg.match(/<g [^>]*class="[^"]*ts-chart__bar-y[^"]*"[\s\S]*?<\/g>/)?.[0]?.match(/<path\b/g) ?? []
    expect(flatPaths).toHaveLength(2)
  })

  it('draws multi-series area charts unstacked with Y extents matching line charts', () => {
    const areaSource: ChartResult = {
      shape: 'area',
      labels: ['Jan', 'Feb', 'Mar'],
      series: [
        { label: 'A', values: [10, 20, 15] },
        { label: 'B', values: [12, 18, 25] },
      ],
    }
    const lineSource: ChartResult = { ...areaSource, shape: 'line' }

    const areaScene = createChartScene(buildChartResultDefinition(areaSource, { interactive: false }), { width: 560, height: 315 })
    const lineScene = createChartScene(buildChartResultDefinition(lineSource, { interactive: false }), { width: 560, height: 315 })

    expect(areaScene.scales.y!.domain).toEqual(lineScene.scales.y!.domain)
    const areaSvg = renderChartSvg(areaScene, { ariaLabel: 'Area' })
    assertCleanSvg(areaSvg)
    expect(areaSvg).toContain('fill-opacity="0.18"')
  })

  it('renders scatter and bubble charts with X-axis tick labels and respects bubble r=0', () => {
    const scatter: ChartResult = {
      shape: 'scatter',
      labels: [],
      series: [{ label: 'S', points: [{ x: 10, y: 20 }, { x: 50, y: 80 }] }],
    }
    const scatterScene = createChartScene(buildChartResultDefinition(scatter, { interactive: false }), { width: 560, height: 315 })
    expect(scatterScene.scales.x!.ticks.length).toBeGreaterThan(0)
    const scatterSvg = renderChartSvg(scatterScene, { ariaLabel: 'Scatter' })
    assertCleanSvg(scatterSvg)
    expect(scatterSvg.match(/<circle\b/g)?.length).toBe(2)

    const bubble: ChartResult = {
      shape: 'bubble',
      labels: [],
      series: [{ label: 'B', points: [{ x: 1, y: 2, r: 0 }, { x: 3, y: 4, r: 8 }] }],
    }
    const bubbleSvg = renderChartResultSvg(bubble)
    assertCleanSvg(bubbleSvg)
    expect(bubbleSvg).toContain('r="0"')
    expect(bubbleSvg).toContain('r="8"')
    expect(bubbleSvg).toContain('fill-opacity="0.55"')
  })

  it('renders mixed Cartesian bar + line + area and bar + scatter/bubble with split focus and tooltip formatting', () => {
    const mixedBarLineArea: ChartResult = {
      shape: 'bar',
      labels: ['Q1', 'Q2', 'Q3'],
      series: [
        { label: 'Bars', values: [10, 20, 15] },
        { label: 'Line', shape: 'line', values: [12, 18, 22] },
        { label: 'Area', shape: 'area', values: [5, 10, 8] },
      ],
    }
    const barLineSvg = renderChartResultSvg(mixedBarLineArea)
    assertCleanSvg(barLineSvg)
    expect(barLineSvg).toContain('ts-chart__bar-y')
    expect(barLineSvg).toContain('ts-chart__line')
    expect(barLineSvg).toContain('ts-chart__area')

    const mixedBarBubble: ChartResult = {
      shape: 'bar',
      labels: ['North', 'South'],
      series: [
        { label: 'Sales', values: [10, 20] },
        { label: 'Targets', shape: 'bubble', points: [{ x: 5, y: 15, r: 6 }, { x: 15, y: 25, r: 8 }] },
      ],
    }
    const def = buildChartResultDefinition(mixedBarBubble, { interactive: true })
    const scene = createChartScene(def, { width: 560, height: 315 })
    const svg = renderChartSvg(scene, { ariaLabel: 'Mixed' })
    assertCleanSvg(svg)
    expect(svg).toContain('ts-chart__bar-y')
    const dotCircles = svg.match(/<g [^>]*class="[^"]*ts-chart__dot[^"]*"[\s\S]*?<\/g>/)?.[0]?.match(/<circle\b/g) ?? []
    expect(dotCircles).toHaveLength(2)

    // Verify split focus strategy separates coordinate and categorical points
    const strategy = def.focus as ChartFocusStrategy<any, any, any>
    expect(typeof strategy).toBe('object')
    const barPoint = scene.points.find(p => (p.datum as { rowKind?: string }).rowKind === 'category')!
    const bubblePoint = scene.points.find(p => (p.datum as { rowKind?: string }).rowKind === 'coordinate')!
    expect(barPoint).toBeDefined()
    expect(bubblePoint).toBeDefined()

    // Direct hit on bubble point selects only the bubble point
    const directBubbleHit = strategy.resolve(scene.points, { x: bubblePoint.x, y: bubblePoint.y, maxDistance: 48 })
    expect(directBubbleHit).toEqual([bubblePoint])

    // Near bar X (outside bubble direct hit radius) resolves the categorical group
    const categoryHit = strategy.resolve(scene.points, { x: barPoint.x, y: barPoint.y, maxDistance: 48 })
    expect(categoryHit.length).toBeGreaterThan(0)
    expect(categoryHit.every(p => (p.datum as { rowKind?: string }).rowKind === 'category')).toBe(true)

    // Fallback coordinate hit when no category is within maxDistance and pointer is outside direct radius
    const farOnlyBubblePoints = [bubblePoint]
    const fallbackBubbleHit = strategy.resolve(farOnlyBubblePoints, {
      x: bubblePoint.x + 25,
      y: bubblePoint.y,
      maxDistance: 48,
    })
    expect(fallbackBubbleHit).toEqual([bubblePoint])

    // Out-of-range pointer returns empty focus
    expect(strategy.resolve(scene.points, { x: -10_000, y: -10_000, maxDistance: 24 })).toEqual([])

    // Group on coordinate returns singleton, group on category matches category only
    expect(strategy.group(scene.points, { point: bubblePoint })).toEqual([bubblePoint])
    const catGroup = strategy.group(scene.points, { point: barPoint })
    expect(catGroup.every(p => (p.datum as { rowKind?: string }).rowKind === 'category')).toBe(true)

    // Navigation keeps every coordinate point and one representative per category
    const nav = strategy.navigation(scene.points)
    expect(nav.filter(p => (p.datum as { rowKind?: string }).rowKind === 'coordinate')).toHaveLength(2)
    expect(nav.filter(p => (p.datum as { rowKind?: string }).rowKind === 'category')).toHaveLength(2)

    // Tooltip content formats coordinate (x, y, r) without indexing source.labels
    const formatTooltip = createChartResultTooltipContent(mixedBarBubble)
    expect(formatTooltip([], EMPTY_TOOLTIP_CONTEXT)).toEqual({ rows: [] })
    expect(formatTooltip([{ ...barPoint, datum: { unexpected: true } }], EMPTY_TOOLTIP_CONTEXT)).toEqual({ rows: [] })

    const bubbleTooltip = formatTooltip([bubblePoint], { ...EMPTY_TOOLTIP_CONTEXT, primaryPoint: bubblePoint })
    expect(bubbleTooltip.title).toBe('Targets')
    expect(bubbleTooltip.rows).toEqual([
      { label: 'x', value: '5' },
      { label: 'y', value: '15' },
      { label: 'r', value: '6' },
    ])

    const barTooltip = formatTooltip(catGroup, { ...EMPTY_TOOLTIP_CONTEXT, primaryPoint: barPoint })
    expect(barTooltip.title).toBe('North')
    expect(barTooltip.rows[0]?.label).toBe('Sales')
    expect(barTooltip.rows[0]?.value).toBe('10')

    // Merging tooltip input accepts both bare extension token and `{ use, ... }` objects
    const bareToken = { id: 'test-tooltip', create: () => ({}) } as unknown as NonNullable<Parameters<typeof buildChartResultDefinition>[1]['tooltip']>
    const withBareTooltip = buildChartResultDefinition(mixedBarBubble, { interactive: true, tooltip: bareToken })
    expect(withBareTooltip.tooltip).toMatchObject({ use: bareToken })
    expect(typeof (withBareTooltip.tooltip as { content?: unknown }).content).toBe('function')

    const customContent = () => ({ title: 'Custom', rows: [] })
    const withCustomTooltip = buildChartResultDefinition(mixedBarBubble, {
      interactive: true,
      tooltip: { use: bareToken as never, content: customContent },
    })
    expect((withCustomTooltip.tooltip as { content?: unknown }).content).toBe(customContent)
  })

  it('keeps duplicate and empty labels distinct and renders real angleGrid labels for radar and polarArea', () => {
    const dupBar: ChartResult = {
      shape: 'bar',
      labels: ['Dup', 'Dup'],
      series: [{ label: 'S', values: [10, 30] }],
    }
    const dupSvg = renderChartResultSvg(dupBar)
    assertCleanSvg(dupSvg)
    const dupPaths = dupSvg.match(/<g [^>]*class="[^"]*ts-chart__bar-y[^"]*"[\s\S]*?<\/g>/)?.[0]?.match(/<path\b/g) ?? []
    expect(dupPaths).toHaveLength(2)

    const radar: ChartResult = {
      shape: 'radar',
      labels: ['Latency', 'Memory', 'CPU'],
      series: [{ label: 'Run 1', values: [-10, 20, 40] }],
    }
    const radarScene = createChartScene(buildChartResultDefinition(radar, { interactive: true }), { width: 560, height: 315 })
    const radarSvg = renderChartSvg(radarScene, { ariaLabel: 'Radar' })
    assertCleanSvg(radarSvg)
    expect(radarSvg).toContain('>Latency<')
    expect(radarSvg).toContain('>Memory<')
    expect(radarSvg).toContain('>CPU<')
    expect(radarSvg).not.toContain('>0<')
    expect(radarSvg).not.toContain('>1<')

    // Negative radar value sits at floor (center) rather than flipping onto opposite spoke
    const negDot = radarScene.points.find(p => (p.datum as { value?: number }).value === -10)!
    expect(negDot).toBeDefined()
    expect(Number.isFinite(negDot.x)).toBe(true)
    expect(Number.isFinite(negDot.y)).toBe(true)

    // 2-axis radar closes cleanly without NaN
    const twoAxisRadar: ChartResult = {
      shape: 'radar',
      labels: ['X', 'Y'],
      series: [{ label: 'Pair', values: [5, 10] }],
    }
    assertCleanSvg(renderChartResultSvg(twoAxisRadar))

    const polarArea: ChartResult = {
      shape: 'polarArea',
      labels: ['North', 'East', 'South'],
      series: [{ label: 'Share', values: [15, 30, 45] }],
    }
    const polarScene = createChartScene(buildChartResultDefinition(polarArea, { interactive: true }), { width: 560, height: 315 })
    const polarSvg = renderChartSvg(polarScene, { ariaLabel: 'Polar' })
    assertCleanSvg(polarSvg)
    expect(polarSvg).toContain('>North<')
    expect(polarSvg).toContain('>East<')
    expect(polarSvg).toContain('>South<')

    // Verify slice tooltip content for pie and polarArea
    const pieSource: ChartResult = {
      shape: 'pie',
      labels: ['Docs', 'Code'],
      series: [{ values: [25, 75] }],
    }
    const pieScene = createChartScene(buildChartResultDefinition(pieSource, { interactive: true }), { width: 560, height: 315 })
    const pieTooltip = createChartResultTooltipContent(pieSource)(
      [pieScene.points[0]!],
      { ...EMPTY_TOOLTIP_CONTEXT, primaryPoint: pieScene.points[0]! },
    )
    expect(pieTooltip.title).toBe('Docs')
    expect(pieTooltip.rows.some(r => r.label === 'Value' && r.value === '25')).toBe(true)
    expect(pieTooltip.rows.some(r => r.label === 'Share' && r.value === '25%')).toBe(true)

    const polarTooltip = createChartResultTooltipContent(polarArea)(
      [polarScene.points[1]!],
      { ...EMPTY_TOOLTIP_CONTEXT, primaryPoint: polarScene.points[1]! },
    )
    expect(polarTooltip.title).toBe('East')
    expect(polarTooltip.rows).toHaveLength(1)
    expect(polarTooltip.rows[0]?.value).toBe('30')
  })

  it('handles all-zero/negative circular charts, empty series, extreme floats, and 130,000-element arrays without throwing', () => {
    for (const shape of ['pie', 'doughnut', 'polarArea'] as const) {
      assertCleanSvg(renderChartResultSvg({
        shape,
        labels: ['A', 'B'],
        series: [{ values: [0, -5] }],
      }))
    }

    assertCleanSvg(renderChartResultSvg({ shape: 'bar', labels: [], series: [] }))

    // Singleton ±1e150 and signed [-1e150, 0, 1e150]
    assertCleanSvg(renderChartResultSvg({
      shape: 'scatter',
      labels: [],
      series: [{ points: [{ x: 1e150, y: 1e150 }] }],
    }))
    assertCleanSvg(renderChartResultSvg({
      shape: 'scatter',
      labels: [],
      series: [{ points: [{ x: -1e150, y: -1e150 }] }],
    }))
    assertCleanSvg(renderChartResultSvg({
      shape: 'line',
      labels: ['a', 'b', 'c'],
      series: [{ values: [-1e150, 0, 1e150] }],
    }))

    // Extreme ±1e308 never overflows max - min to Infinity
    const extreme = computeFiniteExtent([-1e308, 1e308])
    expect(extreme).toBeDefined()
    expect(Number.isFinite(extreme!.max - extreme!.min)).toBe(true)

    // 130,000 values and 130,000 points compile without stack-overflow RangeError
    const manyValues = Array.from({ length: 130_000 }, (_, i) => i)
    const manyPoints = Array.from({ length: 130_000 }, (_, i) => ({ x: i, y: i * 2 }))
    expect(computeFiniteExtent(manyValues)).toEqual({ min: 0, max: 129_999 })
    expect(() => buildChartResultDefinition({
      shape: 'scatter',
      labels: [],
      series: [{ values: manyValues }],
    }, { interactive: false })).not.toThrow()
    expect(() => buildChartResultDefinition({
      shape: 'scatter',
      labels: [],
      series: [{ points: manyPoints }],
    }, { interactive: false })).not.toThrow()
  })
})
