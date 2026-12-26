import type { ChartResult } from '../model/chartResult'
import { render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { loadChartRuntime } from '~/components/charts/chartRuntime'
import { CHART_MAX_POINTS, CHART_MAX_SERIES, chartResultFromSpec } from '../model/chartResult'
import { ChartResultBody } from './chartResult'

function draw(spec: Record<string, unknown>, meta?: { title?: string, description?: string }) {
  return render(() => <ChartResultBody source={chartResultFromSpec(JSON.stringify(spec), meta)} />).container
}

describe('the chart body (ChartResultBody)', () => {
  beforeAll(async () => {
    await loadChartRuntime()
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('draws a bar for each value', () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const container = draw({
      type: 'bar',
      data: {
        labels: ['A', 'B', 'C'],
        datasets: [
          {
            data: [1, 2, 3],
          },
        ],
      },
    })
    expect(container.querySelectorAll('g.ts-chart__bar-y path')).toHaveLength(3)
    expect(container.querySelector('svg')?.getAttribute('role')).toBe('img')
  })

  it('draws one line path per line series and fills an area', () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const line = draw({
      type: 'line',
      data: {
        labels: ['A', 'B'],
        datasets: [
          { data: [1, 2] },
          { data: [3, 4] },
        ],
      },
    })
    expect(line.querySelectorAll('g.ts-chart__line path')).toHaveLength(2)
    expect(line.querySelectorAll('g.ts-chart__area path')).toHaveLength(0)

    const area = draw({
      type: 'line',
      data: {
        labels: ['A', 'B'],
        datasets: [
          { data: [1, 2], fill: true },
        ],
      },
    })
    expect(area.querySelectorAll('g.ts-chart__area path')).toHaveLength(1)
    expect(area.querySelectorAll('g.ts-chart__line path')).toHaveLength(1)
  })

  it('draws an arc per slice, and one closed path for a single full slice', () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const pie = draw({
      type: 'pie',
      data: {
        labels: ['A', 'B'],
        datasets: [{ data: [3, 1] }],
      },
    })
    expect(pie.querySelectorAll('g.ts-chart__marks path')).toHaveLength(2)

    const whole = draw({
      type: 'pie',
      data: {
        labels: ['A'],
        datasets: [{ data: [5] }],
      },
    })
    const paths = whole.querySelectorAll('g.ts-chart__marks path')
    expect(paths).toHaveLength(1)
    const d = paths[0]?.getAttribute('d') ?? ''
    expect(d).toContain('A')
    expect(d.endsWith('Z')).toBe(true)
  })

  it('draws a dot per point with X-axis ticks, and sizes a bubble by its radius', () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const scatter = draw({
      type: 'scatter',
      data: {
        datasets: [
          {
            data: [
              { x: 1, y: 2 },
              { x: 3, y: 4 },
            ],
          },
        ],
      },
    })
    expect(scatter.querySelectorAll('g.ts-chart__dot circle')).toHaveLength(2)
    expect(scatter.querySelectorAll('text[data-ts-key^="x-tick-label:"]').length).toBeGreaterThan(0)

    const bubble = draw({
      type: 'bubble',
      data: {
        datasets: [
          {
            data: [{ x: 1, y: 2, r: 12 }],
          },
        ],
      },
    })
    expect(bubble.querySelector('g.ts-chart__dot circle')?.getAttribute('r')).toBe('12')
  })

  it.each([-1e150, 1e150])('draws finite plot coordinates for a singleton at %s', (coordinate) => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const container = draw({
      type: 'bubble',
      data: {
        datasets: [
          {
            data: [{ x: coordinate, y: coordinate, r: 0 }],
          },
        ],
      },
    })
    const circle = container.querySelector('g.ts-chart__dot circle')
    expect(circle).not.toBeNull()
    expect(Number.isFinite(Number(circle?.getAttribute('cx')))).toBe(true)
    expect(Number.isFinite(Number(circle?.getAttribute('cy')))).toBe(true)
    expect(circle).toHaveAttribute('r', '0')
    expect(container.innerHTML).not.toContain('NaN')
    expect(container.innerHTML).not.toContain('Infinity')
  })

  it('places zero between both signed magnitude limits on each chart axis', () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const container = draw({
      type: 'scatter',
      data: {
        datasets: [
          {
            data: [-1e150, 0, 1e150].map(value => ({ x: value, y: value })),
          },
        ],
      },
    })
    const points = Array.from(container.querySelectorAll('g.ts-chart__dot circle'))
    expect(points).toHaveLength(3)
    const [left, center, right] = points.map(point => Number(point.getAttribute('cx')))
    const [bottom, middle, top] = points.map(point => Number(point.getAttribute('cy')))
    expect([left, center, right].every(Number.isFinite)).toBe(true)
    expect([bottom, middle, top].every(Number.isFinite)).toBe(true)
    expect(left).toBeLessThan(center!)
    expect(center).toBeLessThan(right!)
    expect(bottom).toBeGreaterThan(middle!)
    expect(middle).toBeGreaterThan(top!)
    expect(center).toBeCloseTo((left! + right!) / 2, 1)
    expect(middle).toBeCloseTo((bottom! + top!) / 2, 1)
  })

  it('renders native SVG charts for radar and polarArea without an angular-axes table fallback', () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)

    const radar = draw({
      type: 'radar',
      data: {
        labels: ['Speed', 'Range', 'Cost'],
        datasets: [{ label: 'Now', data: [7, 3, 5] }],
      },
    })
    expect(radar.querySelector('svg[role="img"]')).not.toBeNull()
    expect(radar.querySelector('table')).toBeNull()
    expect(radar.textContent).not.toContain('angular axes')
    expect(radar.textContent).toContain('Speed')
    expect(radar.textContent).toContain('Now')

    const polarArea = draw({
      type: 'polarArea',
      data: {
        labels: ['North', 'East', 'South'],
        datasets: [{ label: 'Regions', data: [10, 20, 30] }],
      },
    })
    expect(polarArea.querySelector('svg[role="img"]')).not.toBeNull()
    expect(polarArea.querySelector('table')).toBeNull()
    expect(polarArea.textContent).not.toContain('angular axes')
    expect(polarArea.textContent).toContain('North')
    expect(polarArea.textContent).toContain('East')
    expect(polarArea.textContent).toContain('South')
  })

  it('renders SliceLegend fallback labels with artifact element ids when labels are empty', () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const container = draw({
      type: 'pie',
      data: {
        labels: [],
        datasets: [{ data: [4, 6] }],
      },
    })
    const entries = Array.from(container.querySelectorAll('[data-artifact-element-id]'))
    expect(entries).toHaveLength(2)
    expect(entries[0]).toHaveAttribute('data-artifact-element', '#1')
    expect(entries[0]).toHaveAttribute('data-artifact-element-id', 'slice-1')
    expect(entries[1]).toHaveAttribute('data-artifact-element', '#2')
    expect(entries[1]).toHaveAttribute('data-artifact-element-id', 'slice-2')
  })

  it('honors the chat-row animation-once policy across premeasureMode, visibility, and remount', () => {
    const rafSpy = vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const source = chartResultFromSpec(JSON.stringify({
      type: 'bar',
      data: { labels: ['A', 'B'], datasets: [{ data: [4, 8] }] },
    }))

    // premeasureMode does not mount SVG or consume animationKey
    const measured = render(() => (
      <ChartResultBody source={source} animationKey="w1:m1:c1" premeasureMode={true} visible={true} />
    ))
    expect(measured.container.querySelector('svg')).toBeNull()
    expect(rafSpy).not.toHaveBeenCalled()
    measured.unmount()

    // visible: false -> true animates once, and visible: true -> false -> true stays mounted without replaying
    const [visible, setVisible] = createSignal(false)
    const live = render(() => (
      <ChartResultBody source={source} animationKey="w1:m1:c1" visible={visible()} />
    ))
    expect(live.container.querySelector('svg')).toBeNull()
    expect(rafSpy).not.toHaveBeenCalled()

    setVisible(true)
    const svgFirst = live.container.querySelector('svg')
    expect(svgFirst).not.toBeNull()
    expect(rafSpy).toHaveBeenCalled()

    rafSpy.mockClear()
    setVisible(false)
    expect(live.container.querySelector('svg')).toBe(svgFirst)
    setVisible(true)
    expect(live.container.querySelector('svg')).toBe(svgFirst)
    expect(rafSpy).not.toHaveBeenCalled()
    live.unmount()

    // Remount with the same animationKey skips entrance animation frames
    rafSpy.mockClear()
    const remounted = render(() => (
      <ChartResultBody source={source} animationKey="w1:m1:c1" visible={true} />
    ))
    expect(remounted.container.querySelector('svg')).not.toBeNull()
    expect(rafSpy).not.toHaveBeenCalled()
  })

  it('states the heading and the note the tool asked the model for', () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const container = draw(
      {
        type: 'bar',
        data: {
          labels: ['A'],
          datasets: [{ data: [1] }],
        },
      },
      { title: 'Weekly hits', description: 'per region' },
    )
    expect(container.textContent).toContain('Weekly hits')
    expect(container.textContent).toContain('per region')
  })

  it('names each series once it carries more than one', () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const container = draw({
      type: 'bar',
      data: {
        labels: ['A'],
        datasets: [
          { label: 'Hits', data: [1] },
          { label: 'Misses', data: [2] },
        ],
      },
    })
    expect(container.textContent).toContain('Hits')
    expect(container.textContent).toContain('Misses')
  })

  it('states the reason instead of a picture when the configuration is unreadable', () => {
    const container = render(() => <ChartResultBody source={chartResultFromSpec('not json', { title: 'Weekly hits' })} />).container
    expect(container.querySelector('svg')).toBeNull()
    expect(container.textContent).toContain('Weekly hits')
    expect(container.textContent).toContain('not readable JSON')
  })

  it('says so when a readable configuration carries no data', () => {
    const container = draw({
      type: 'pie',
      data: { labels: [], datasets: [] },
    })
    expect(container.querySelector('svg')).toBeNull()
    expect(container.textContent).toContain('carries no data')
  })

  it('draws a flat series without dividing by zero', () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const container = draw({
      type: 'bar',
      data: {
        labels: ['A', 'B'],
        datasets: [{ data: [0, 0] }],
      },
    })
    const bars = container.querySelectorAll('g.ts-chart__bar-y path')
    expect(bars).toHaveLength(2)
    expect(container.innerHTML).not.toContain('NaN')
  })

  it('says so when the chart carries more than the row draws', () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const container = draw({
      type: 'bar',
      data: {
        labels: ['A'],
        datasets: Array.from({ length: CHART_MAX_SERIES + 1 }, () => ({
          data: [1],
        })),
      },
    })
    expect(container.textContent).toContain(`at most ${CHART_MAX_SERIES} series`)
    expect(container.textContent).toContain(`at most ${CHART_MAX_POINTS} points`)
  })

  it('says nothing about truncation for a chart that fits', () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const container = draw({
      type: 'bar',
      data: {
        labels: ['A'],
        datasets: [{ data: [1] }],
      },
    })
    expect(container.textContent).not.toContain('at most')
  })

  it('draws a chart of more values than Math.min takes arguments', () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const values = Array.from({ length: 130_000 }, (_, index) => (index === 0 ? 1 : 0))
    const source: ChartResult = {
      shape: 'pie',
      labels: ['NonZero'],
      series: [{ values }],
    }
    const container = render(() => <ChartResultBody source={source} />).container
    expect(container.querySelector('svg')).not.toBeNull()
    expect(container.textContent).not.toContain('carries no data')
  })

  it('draws dots for scatter series carrying plain numeric values', () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const container = draw({
      type: 'scatter',
      data: {
        labels: ['Jan', 'Feb'],
        datasets: [{ label: 'Samples', data: [17, 29] }],
      },
    })
    expect(container.querySelectorAll('g.ts-chart__dot circle')).toHaveLength(2)
    expect(container.textContent).toContain('Jan')
    expect(container.textContent).toContain('Feb')
  })

  it('omits empty legends, filters non-finite pie slices from legends, falls back to tables for point-only polar charts, and discloses multi-series polarArea', () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)

    // Multi-series bar chart with no series labels renders no empty legend wrapper.
    const unlabeledBars = render(() => (
      <ChartResultBody
        source={{
          shape: 'bar',
          labels: ['A', 'B'],
          series: [{ values: [1, 2] }, { values: [3, 4] }],
        }}
      />
    ))
    expect(unlabeledBars.container.querySelectorAll('[data-artifact-element]')).toHaveLength(0)

    // Pie chart with Infinity slice emits swatch only for the finite positive slice.
    const infPie = render(() => (
      <ChartResultBody
        source={{
          shape: 'pie',
          labels: ['Finite', 'Infinite'],
          series: [{ values: [10, Number.POSITIVE_INFINITY] }],
        }}
      />
    ))
    expect(infPie.container.querySelector('[data-artifact-element="Finite"]')).not.toBeNull()
    expect(infPie.container.querySelector('[data-artifact-element="Infinite"]')).toBeNull()

    // Point-only radar chart falls back to data tables instead of a blank polar grid.
    const pointRadar = render(() => (
      <ChartResultBody
        source={{
          shape: 'radar',
          labels: ['A', 'B'],
          series: [{ label: 'Coords', points: [{ x: 1, y: 2 }] }],
        }}
      />
    ))
    expect(pointRadar.container.querySelector('svg')).toBeNull()
    expect(pointRadar.container.querySelector('table[aria-label="Chart points"]')).not.toBeNull()

    // Multi-series polarArea discloses that only the first series is plotted.
    const multiPolar = render(() => (
      <ChartResultBody
        source={{
          shape: 'polarArea',
          labels: ['North', 'South'],
          series: [
            { label: 'First', values: [10, 20] },
            { label: 'Second', values: [30, 40] },
          ],
        }}
      />
    ))
    expect(multiPolar.container.textContent).toContain('plots the first series')
  })
})
