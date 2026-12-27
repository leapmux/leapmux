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

    // Verify multi-series areaY points draw unstacked (baseline y1=0, top y2=datum.value)
    // and align to the exact same pixel Y as the corresponding lineY points.
    const areaPoints = areaScene.points.filter(p => p.markId.startsWith('chart-area-'))
    const linePoints = lineScene.points.filter(p => p.markId.startsWith('chart-line-'))
    expect(areaPoints).toHaveLength(6)
    expect(linePoints).toHaveLength(6)
    for (const areaPoint of areaPoints) {
      const datum = areaPoint.datum as { id: string, value: number }
      expect((areaPoint as { y1Value?: number }).y1Value).toBe(0)
      expect((areaPoint as { y2Value?: number }).y2Value).toBe(datum.value)
      const matchingLine = linePoints.find(lp => (lp.datum as { id: string }).id === datum.id)!
      expect(matchingLine).toBeDefined()
      expect(areaPoint.y).toBeCloseTo(matchingLine.y, 3)
    }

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

    // Coincident pixel-X: middle bar 'B' and two bubbles at x=10 share the exact midpoint pixel X
    const coincidentMixed: ChartResult = {
      shape: 'bar',
      labels: ['A', 'B', 'C'],
      series: [
        { label: 'Sales', values: [10, 40, 20] },
        {
          label: 'Targets',
          shape: 'bubble',
          points: [
            { x: 0, y: 5, r: 5 },
            { x: 10, y: 12, r: 6 },
            { x: 10, y: 30, r: 6 },
            { x: 20, y: 20, r: 5 },
          ],
        },
      ],
    }
    const coinDef = buildChartResultDefinition(coincidentMixed, { interactive: true })
    const coinScene = createChartScene(coinDef, { width: 560, height: 315 })
    const coinStrategy = coinDef.focus as ChartFocusStrategy<any, any, any>
    const midBar = coinScene.points.find(p => (p.datum as { rowKind?: string, categoryIndex?: number }).rowKind === 'category' && (p.datum as { categoryIndex?: number }).categoryIndex === 1)!
    const midBubbles = coinScene.points.filter(p => (p.datum as { rowKind?: string, x?: number }).rowKind === 'coordinate' && (p.datum as { x?: number }).x === 10)
    expect(midBar).toBeDefined()
    expect(midBubbles).toHaveLength(2)
    expect(midBubbles[0]!.x).toBeCloseTo(midBar.x, 3)
    expect(midBubbles[1]!.x).toBeCloseTo(midBar.x, 3)

    // Direct hit on each coincident bubble selects only that bubble, never merging with the bar
    expect(coinStrategy.resolve(coinScene.points, { x: midBubbles[0]!.x, y: midBubbles[0]!.y, maxDistance: 48 })).toEqual([midBubbles[0]])
    expect(coinStrategy.resolve(coinScene.points, { x: midBubbles[1]!.x, y: midBubbles[1]!.y, maxDistance: 48 })).toEqual([midBubbles[1]])
    // Hit at bar's top (far from bubbles vertically) resolves only the categorical bar
    expect(coinStrategy.resolve(coinScene.points, { x: midBar.x, y: midBar.y, maxDistance: 48 })).toEqual([midBar])
    // Grouping keeps categorical and coordinate points separate even at the exact same pixel X
    expect(coinStrategy.group(coinScene.points, { point: midBar })).toEqual([midBar])
    expect(coinStrategy.group(coinScene.points, { point: midBubbles[0]! })).toEqual([midBubbles[0]])
    // Navigation keeps all 4 coordinate points (never deduplicating same-X bubbles) and all 3 categories
    const coinNav = coinStrategy.navigation(coinScene.points)
    expect(coinNav.filter(p => (p.datum as { rowKind?: string }).rowKind === 'coordinate')).toHaveLength(4)
    expect(coinNav.filter(p => (p.datum as { rowKind?: string }).rowKind === 'category')).toHaveLength(3)

    // Merging tooltip input accepts both bare extension token and `{ use, ... }` objects
    const bareToken = { id: 'test-tooltip', create: () => ({}) } as unknown as NonNullable<
      Extract<Parameters<typeof buildChartResultDefinition>[1], { interactive: true }>['tooltip']
    >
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

    // Empty-string labels stay distinct (2 bars, never collapsed)
    const emptyStrBar: ChartResult = {
      shape: 'bar',
      labels: ['', ''],
      series: [{ label: 'S', values: [10, 30] }],
    }
    const emptyStrSvg = renderChartResultSvg(emptyStrBar)
    assertCleanSvg(emptyStrSvg)
    const emptyStrPaths = emptyStrSvg.match(/<g [^>]*class="[^"]*ts-chart__bar-y[^"]*"[\s\S]*?<\/g>/)?.[0]?.match(/<path\b/g) ?? []
    expect(emptyStrPaths).toHaveLength(2)

    // Absent labels (`labels: []`) fall back to #1, #2 in axes, angleGrid, and tooltip titles
    const unlabeledBar: ChartResult = {
      shape: 'bar',
      labels: [],
      series: [{ label: 'S', values: [10, 30] }],
    }
    const unlabeledBarScene = createChartScene(buildChartResultDefinition(unlabeledBar, { interactive: true }), { width: 560, height: 315 })
    const unlabeledBarSvg = renderChartSvg(unlabeledBarScene, { ariaLabel: 'Unlabeled Bar' })
    assertCleanSvg(unlabeledBarSvg)
    expect(unlabeledBarSvg).toContain('>#1<')
    expect(unlabeledBarSvg).toContain('>#2<')
    const unlabeledBarTip = createChartResultTooltipContent(unlabeledBar)(
      [unlabeledBarScene.points[0]!],
      { ...EMPTY_TOOLTIP_CONTEXT, primaryPoint: unlabeledBarScene.points[0]! },
    )
    expect(unlabeledBarTip.title).toBe('#1')

    const unlabeledRadar: ChartResult = {
      shape: 'radar',
      labels: [],
      series: [{ label: 'R', values: [10, 20, 30] }],
    }
    const unlabeledRadarSvg = renderChartResultSvg(unlabeledRadar)
    assertCleanSvg(unlabeledRadarSvg)
    expect(unlabeledRadarSvg).toContain('>#1<')
    expect(unlabeledRadarSvg).toContain('>#2<')
    expect(unlabeledRadarSvg).toContain('>#3<')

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

    // Negative radar value sits at floor (polar center) rather than flipping onto opposite spoke
    const centerX = radarScene.chart.x + radarScene.chart.width / 2
    const centerY = radarScene.chart.y + radarScene.chart.height / 2
    const negDot = radarScene.points.find(p => (p.datum as { value?: number }).value === -10)!
    expect(negDot).toBeDefined()
    expect(negDot.x).toBeCloseTo(centerX, 3)
    expect(negDot.y).toBeCloseTo(centerY, 3)

    // Intermediate negative value stays on its true spoke (same ray as a positive value on spoke 1)
    const intermediateNegRadar: ChartResult = {
      shape: 'radar',
      labels: ['Latency', 'Memory', 'CPU'],
      series: [
        { label: 'Neg', values: [-20, -10, 40] },
        { label: 'Pos', values: [0, 20, 40] },
      ],
    }
    const interScene = createChartScene(buildChartResultDefinition(intermediateNegRadar, { interactive: false }), { width: 560, height: 315 })
    const interCx = interScene.chart.x + interScene.chart.width / 2
    const interCy = interScene.chart.y + interScene.chart.height / 2
    const spoke1Neg = interScene.points.find(p => (p.datum as { value?: number, categoryIndex?: number }).categoryIndex === 1 && (p.datum as { value?: number }).value === -10)!
    const spoke1Pos = interScene.points.find(p => (p.datum as { value?: number, categoryIndex?: number }).categoryIndex === 1 && (p.datum as { value?: number }).value === 20)!
    expect(spoke1Neg).toBeDefined()
    expect(spoke1Pos).toBeDefined()
    const negDx = spoke1Neg.x - interCx
    const negDy = spoke1Neg.y - interCy
    const posDx = spoke1Pos.x - interCx
    const posDy = spoke1Pos.y - interCy
    // Positive dot product proves -10 is in the same spoke direction as +20, never flipped 180°
    expect(negDx * posDx + negDy * posDy).toBeGreaterThan(0)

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
    assertCleanSvg(renderChartResultSvg({ shape: 'radar', labels: [], series: [] }))
    assertCleanSvg(renderChartResultSvg({ shape: 'radar', labels: ['A', 'B'], series: [{ values: [] }] }))
    assertCleanSvg(renderChartResultSvg({ shape: 'radar', labels: ['A', 'B'], series: [{ points: [{ x: 1, y: 2 }] }] }))
    const emptyInteractiveRadar = createChartScene(
      buildChartResultDefinition({ shape: 'radar', labels: ['A', 'B'], series: [] }, { interactive: true }),
      { width: 560, height: 315 },
    )
    assertCleanSvg(renderChartSvg(emptyInteractiveRadar, { ariaLabel: 'Empty Radar' }))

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

    // Extreme ±1e308 never overflows max - min to Infinity and never returns an inverted singleton extent
    const extreme = computeFiniteExtent([-1e308, 1e308])
    expect(extreme).toBeDefined()
    expect(extreme!.min).toBeLessThan(extreme!.max)
    expect(Number.isFinite(extreme!.max - extreme!.min)).toBe(true)

    for (const singleton of [[1e308], [-1e308]]) {
      const ext = computeFiniteExtent(singleton)
      expect(ext).toBeDefined()
      expect(ext!.min).toBeLessThan(ext!.max)
      expect(Number.isFinite(ext!.max - ext!.min)).toBe(true)

      const val = singleton[0]!
      const scene = createChartScene(
        buildChartResultDefinition({ shape: 'scatter', labels: [], series: [{ points: [{ x: val, y: val }] }] }, { interactive: false }),
        { width: 560, height: 315 },
      )
      assertCleanSvg(renderChartSvg(scene, { ariaLabel: 'Extreme Scatter' }))
      expect(scene.scales.x!.domain[0]).toBeLessThan(scene.scales.x!.domain[1] as number)
    }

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

  it('emits tabindex=-1 on static exported SVGs and keeps extreme floats, singletons, and pie shares accurate', () => {
    const exported = renderChartResultSvg({
      shape: 'bar',
      labels: ['A'],
      series: [{ values: [10] }],
    })
    expect(exported).toContain('tabindex="-1"')
    expect(exported).not.toContain('tabindex="0"')

    // Extreme ±Number.MAX_VALUE across bar, line, area, scatter, radar, polarArea
    for (const shape of ['bar', 'line', 'area'] as const) {
      const svg = renderChartResultSvg({
        shape,
        labels: ['Low', 'Zero', 'High'],
        series: [{ values: [-Number.MAX_VALUE, 0, Number.MAX_VALUE] }],
      })
      assertCleanSvg(svg)
      expect(svg).not.toContain('Infinity')
    }

    const extremeScatterScene = createChartScene(
      buildChartResultDefinition(
        { shape: 'scatter', labels: [], series: [{ points: [{ x: -1e308, y: -1e308 }, { x: 1e308, y: 1e308 }] }] },
        { interactive: true },
      ),
      { width: 560, height: 315 },
    )
    expect(extremeScatterScene.points).toHaveLength(2)
    for (const pt of extremeScatterScene.points) {
      expect(pt.x).toBeGreaterThanOrEqual(0)
      expect(pt.x).toBeLessThanOrEqual(560)
      expect(pt.y).toBeGreaterThanOrEqual(0)
      expect(pt.y).toBeLessThanOrEqual(315)
    }

    // Singleton { x: 0, y: 0 } centers horizontally inside the plot area.
    const originScatterScene = createChartScene(
      buildChartResultDefinition(
        { shape: 'scatter', labels: [], series: [{ points: [{ x: 0, y: 0 }] }] },
        { interactive: false },
      ),
      { width: 560, height: 315 },
    )
    expect(originScatterScene.scales.x?.domain).toEqual([-1, 1])

    // Radar with -1e308 and +1e308 keeps both vertices inside SVG bounds and never flips negative spoke 180°.
    const extremeRadarScene = createChartScene(
      buildChartResultDefinition(
        { shape: 'radar', labels: ['A', 'B', 'C'], series: [{ label: 'S', values: [-1e308, 0, 1e308] }] },
        { interactive: true },
      ),
      { width: 560, height: 315 },
    )
    assertCleanSvg(renderChartSvg(extremeRadarScene, { ariaLabel: 'Extreme Radar' }))
    for (const pt of extremeRadarScene.points) {
      expect(pt.x).toBeGreaterThanOrEqual(0)
      expect(pt.x).toBeLessThanOrEqual(560)
      expect(pt.y).toBeGreaterThanOrEqual(0)
      expect(pt.y).toBeLessThanOrEqual(315)
    }

    // PolarArea with 1e308 stays within SVG bounds.
    const extremePolarScene = createChartScene(
      buildChartResultDefinition(
        { shape: 'polarArea', labels: ['A', 'B'], series: [{ values: [1e308, 5e307] }] },
        { interactive: true },
      ),
      { width: 560, height: 315 },
    )
    assertCleanSvg(renderChartSvg(extremePolarScene, { ariaLabel: 'Extreme Polar' }))
    for (const pt of extremePolarScene.points) {
      expect(pt.x).toBeGreaterThanOrEqual(0)
      expect(pt.x).toBeLessThanOrEqual(560)
      expect(pt.y).toBeGreaterThanOrEqual(0)
      expect(pt.y).toBeLessThanOrEqual(315)
    }

    // Pie with [1e308, 1e308] computes 50% share instead of overflowing total to Infinity -> 0%.
    const hugePie: ChartResult = {
      shape: 'pie',
      labels: ['Half A', 'Half B'],
      series: [{ values: [1e308, 1e308] }],
    }
    const hugePieScene = createChartScene(buildChartResultDefinition(hugePie, { interactive: true }), { width: 560, height: 315 })
    const hugePieTip = createChartResultTooltipContent(hugePie)(
      [hugePieScene.points[0]!],
      { ...EMPTY_TOOLTIP_CONTEXT, primaryPoint: hugePieScene.points[0]! },
    )
    expect(hugePieTip.rows.some(r => r.label === 'Share' && r.value === '50%')).toBe(true)
  })

  it('handles series-order independence, bubble radius sanitization, pie/doughnut overrides, coordinate line/area/bar points, fractional ticks, and zero baseline rules', () => {
    // Empty scatter before line must not trigger mixed mode or drop crosshair.
    const emptyScatterFirst: ChartResult = {
      shape: 'line',
      labels: ['Q1', 'Q2'],
      series: [
        { shape: 'scatter', label: 'Empty', points: [] },
        { label: 'Trend', values: [10, 20] },
      ],
    }
    const defEmptyFirst = buildChartResultDefinition(emptyScatterFirst, { interactive: true })
    expect(defEmptyFirst.scales?.xPoint).toBeUndefined()
    expect(defEmptyFirst.focus).toBe('group-x')

    // Bubble with NaN or negative radius renders radius 0 (neither dropped NaN nor clamped to 2).
    const badRadiusBubble: ChartResult = {
      shape: 'bubble',
      labels: [],
      series: [{ points: [{ x: 1, y: 2, r: Number.NaN }, { x: 2, y: 3, r: -5 }] }],
    }
    const bubbleScene = createChartScene(buildChartResultDefinition(badRadiusBubble, { interactive: false }), { width: 560, height: 315 })
    expect(bubbleScene.points).toHaveLength(2)
    expect(renderChartSvg(bubbleScene, { ariaLabel: 'Bad Bubble' })).not.toContain('r="NaN"')
    expect((bubbleScene.points[0]!.datum as { renderedRadius: number }).renderedRadius).toBe(0)
    expect((bubbleScene.points[1]!.datum as { renderedRadius: number }).renderedRadius).toBe(0)

    // Pie with doughnut series override draws doughnut cutout; doughnut with pie override draws solid pie.
    const pieToDoughnutSvg = renderChartResultSvg({
      shape: 'pie',
      labels: ['A', 'B'],
      series: [{ shape: 'doughnut', values: [40, 60] }],
    })
    const doughnutDirectSvg = renderChartResultSvg({
      shape: 'doughnut',
      labels: ['A', 'B'],
      series: [{ values: [40, 60] }],
    })
    expect(pieToDoughnutSvg).toBe(doughnutDirectSvg)

    // Line/area/bar series with { x, y } points emit marks instead of blank grid.
    for (const shape of ['line', 'area', 'bar'] as const) {
      const coordScene = createChartScene(
        buildChartResultDefinition(
          { shape, labels: [], series: [{ label: 'S', points: [{ x: 1, y: 10 }, { x: 2, y: 25 }] }] },
          { interactive: true },
        ),
        { width: 560, height: 315 },
      )
      expect(coordScene.points.length, `${shape} with coordinate points should emit points`).toBeGreaterThan(0)
    }

    // Small fractional domain [0, 1.5] has no duplicate Y tick labels.
    const fractionalScene = createChartScene(
      buildChartResultDefinition(
        { shape: 'line', labels: ['A', 'B'], series: [{ values: [0, 1.5] }] },
        { interactive: false },
      ),
      { width: 560, height: 315 },
    )
    const yTickTexts: string[] = []
    const collectYLabels = (nodes: typeof fractionalScene.nodes) => {
      for (const n of nodes) {
        if (n.kind === 'group')
          collectYLabels(n.children)
        else if (n.kind === 'label' && n.key.startsWith('y-tick-label:'))
          yTickTexts.push(n.text)
      }
    }
    collectYLabels(fractionalScene.nodes)
    expect(new Set(yTickTexts).size).toBe(yTickTexts.length)

    // Mixed positive/negative Cartesian chart draws a solid horizontal zero-baseline rule.
    const signedSvg = renderChartResultSvg({
      shape: 'bar',
      labels: ['Loss', 'Gain'],
      series: [{ values: [-5, 10] }],
    })
    expect(signedSvg).toContain('chart-zero-baseline')
  })

  it('plots scatter and bubble series carrying plain numeric values as categorical dots', () => {
    const scatterSpec: ChartResult = {
      shape: 'scatter',
      labels: ['Jan', 'Feb'],
      series: [{ label: 'Samples', values: [17, 29] }],
    }
    const scatterDef = buildChartResultDefinition(scatterSpec, { interactive: true })
    const scatterScene = createChartScene(scatterDef, { width: 560, height: 315 })
    expect(scatterScene.points).toHaveLength(2)
    const scatterSvg = renderChartResultSvg(scatterSpec)
    assertCleanSvg(scatterSvg)
    expect(scatterSvg.match(/<circle\b/g)).toHaveLength(2)
    expect(scatterSvg).toContain('Jan')
    expect(scatterSvg).toContain('Feb')

    // Bubble values draw translucent dots and mix cleanly with categorical bars
    const mixedSpec: ChartResult = {
      shape: 'bar',
      labels: ['Q1', 'Q2'],
      series: [
        { label: 'Bars', shape: 'bar', values: [10, 20] },
        { label: 'Bubbles', shape: 'bubble', values: [15, 25] },
      ],
    }
    const mixedSvg = renderChartResultSvg(mixedSpec)
    assertCleanSvg(mixedSvg)
    expect(mixedSvg.match(/<circle\b/g)).toHaveLength(2)
    expect(mixedSvg).toContain('fill-opacity="0.55"')
  })

  it('enforces a 1px minimum bar height floor for tiny non-zero bars while keeping zero bars at 0px', () => {
    const findBarRects = (source: ChartResult) => {
      const scene = createChartScene(
        buildChartResultDefinition(source, { interactive: true }),
        { width: 560, height: 315 },
      )
      const rects: Array<{ y: number, height: number, yValue: number, pointY: number }> = []
      const walk = (nodes: typeof scene.nodes) => {
        for (const node of nodes) {
          if (node.kind === 'group') {
            walk(node.children)
          }
          else if (node.kind === 'rect' && node.interaction?.point) {
            rects.push({
              y: node.y,
              height: node.height,
              yValue: Number(node.interaction.point.yValue),
              pointY: node.interaction.point.y,
            })
          }
        }
      }
      walk(scene.nodes)
      return { scene, rects }
    }

    // Tiny positive bar [1, 100_000] renders >= 1px tall, extending upward from baseline.
    const pos = findBarRects({
      shape: 'bar',
      labels: ['Tiny', 'Huge'],
      series: [{ label: 'S', values: [1, 100_000] }],
    })
    const tinyPos = pos.rects.find(r => r.yValue === 1)!
    expect(tinyPos.height).toBeGreaterThanOrEqual(1)
    expect(tinyPos.pointY).toBeCloseTo(tinyPos.y, 4)

    // Tiny negative bar [-1, 100_000] renders >= 1px tall, extending downward from zero baseline.
    const neg = findBarRects({
      shape: 'bar',
      labels: ['TinyNeg', 'Huge'],
      series: [{ label: 'S', values: [-1, 100_000] }],
    })
    const tinyNeg = neg.rects.find(r => r.yValue === -1)!
    const hugePos = neg.rects.find(r => r.yValue === 100_000)!
    const zeroY = hugePos.y + hugePos.height
    expect(tinyNeg.height).toBeGreaterThanOrEqual(1)
    expect(tinyNeg.y).toBeCloseTo(zeroY, 4)
    expect(tinyNeg.pointY).toBeCloseTo(tinyNeg.y + tinyNeg.height, 4)

    // Zero bars remain 0px so zero stays visually distinct from non-zero bars.
    const flatZero = findBarRects({
      shape: 'bar',
      labels: ['A', 'B'],
      series: [{ label: 'S', values: [0, 0] }],
    })
    expect(flatZero.rects.every(r => r.height === 0)).toBe(true)
  })

  it('disables focusRing on pure bars and radial slices, adds hover band crosshair to pure bars, and preserves focusRing on line, radar, and mixed charts', () => {
    const pureBarDef = buildChartResultDefinition(
      { shape: 'bar', labels: ['Q1', 'Q2'], series: [{ label: 'P50', values: [10, 20] }] },
      { interactive: true },
    )
    expect(pureBarDef.focusRing).toBe(false)
    // Pure categorical bar charts include a hover band crosshair behind the bars.
    const pureBarScene = createChartScene(pureBarDef, { width: 560, height: 315 })
    expect(pureBarDef.marks.length).toBeGreaterThanOrEqual(2)
    expect(pureBarScene.nodes.length).toBeGreaterThan(0)
    const crosshairMark = pureBarDef.marks[0]!
    const initCrosshair = crosshairMark.initialize({ markIndex: 0 })
    expect(initCrosshair.focusGuideOnly).toBe(true)

    // Radial slice charts disable focusRing so hovering a slice stamps no stray circle.
    for (const shape of ['pie', 'doughnut', 'polarArea'] as const) {
      const sliceDef = buildChartResultDefinition(
        { shape, labels: ['North', 'South'], series: [{ label: 'Share', values: [30, 70] }] },
        { interactive: true },
      )
      expect(sliceDef.focusRing, `${shape} should disable focusRing`).toBe(false)
    }

    // Line, area, scatter, bubble, mixed Cartesian, and radar charts keep focusRing active.
    const lineDef = buildChartResultDefinition(
      { shape: 'line', labels: ['A', 'B'], series: [{ label: 'L', values: [1, 2] }] },
      { interactive: true },
    )
    expect(lineDef.focusRing).not.toBe(false)

    const radarDef = buildChartResultDefinition(
      { shape: 'radar', labels: ['Speed', 'Power'], series: [{ label: 'A', values: [8, 6] }] },
      { interactive: true },
    )
    expect(radarDef.focusRing).not.toBe(false)

    const mixedBarLineDef = buildChartResultDefinition(
      {
        shape: 'bar',
        labels: ['Q1', 'Q2'],
        series: [
          { label: 'Bars', shape: 'bar', values: [10, 20] },
          { label: 'Trend', shape: 'line', values: [12, 18] },
        ],
      },
      { interactive: true },
    )
    expect(mixedBarLineDef.focusRing).not.toBe(false)

    for (const shape of ['area', 'scatter', 'bubble'] as const) {
      const def = buildChartResultDefinition(
        { shape, labels: ['A', 'B'], series: [{ label: 'S', values: [4, 9] }] },
        { interactive: true },
      )
      expect(def.focusRing, `${shape} should keep focusRing active`).not.toBe(false)
    }

    const mixedBarScatterDef = buildChartResultDefinition(
      {
        shape: 'bar',
        labels: ['Q1', 'Q2'],
        series: [
          { label: 'Bars', shape: 'bar', values: [10, 20] },
          { label: 'Dots', shape: 'scatter', values: [15, 25] },
        ],
      },
      { interactive: true },
    )
    expect(mixedBarScatterDef.focusRing).not.toBe(false)

    // Non-interactive (static export) pure bar charts emit no hover-band crosshair mark.
    const staticBarDef = buildChartResultDefinition(
      { shape: 'bar', labels: ['Q1', 'Q2'], series: [{ label: 'P50', values: [10, 20] }] },
      { interactive: false },
    )
    expect(staticBarDef.marks.every(mark => !mark.initialize({ markIndex: 0 }).focusGuideOnly)).toBe(true)
  })
})
