import type { DomChartDefinition } from '@tanstack/charts'
import { fireEvent, render } from '@solidjs/testing-library'
import { barY } from '@tanstack/charts'
import { scaleBand } from '@tanstack/charts/scales/band'
import { scaleLinear } from '@tanstack/charts/scales/linear'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ChartSurface } from './ChartSurface'
import { chartHostFillHeight } from './chartSurface.css'
import { createWarmPrecisionTooltipOptions } from './chartTheme'
import { WARM_PRECISION_CHART_THEME } from './chartThemeTokens'

interface BarDatum {
  id: string
  category: string
  value: number
}

function makeBarDefinition(
  rows: readonly BarDatum[],
  options?: { withTooltip?: boolean },
): DomChartDefinition<BarDatum, string, number> {
  return {
    theme: WARM_PRECISION_CHART_THEME,
    scales: {
      x: { scale: scaleBand<string>().domain(rows.map(r => r.category)).padding(0.2) },
      y: { scale: scaleLinear().domain([0, 100]) },
    },
    marks: [
      barY(rows, {
        x: 'category',
        y: 'value',
        key: 'id',
      }),
    ],
    focus: 'group-x',
    keyboard: true,
    tooltip: options?.withTooltip
      ? createWarmPrecisionTooltipOptions({ customBody: true, showDelay: 0, hideDelay: 0 })
      : false,
  }
}

const SAMPLE_ROWS: readonly BarDatum[] = [
  { id: 'a', category: 'A', value: 40 },
  { id: 'b', category: 'B', value: 80 },
]

describe('ChartSurface', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('renders an SVG immediately with aria-label, svgTestId, and numeric vs fill height', () => {
    const rafSpy = vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)

    const fixed = render(() => (
      <ChartSurface
        definition={makeBarDefinition(SAMPLE_ROWS)}
        initialWidth={480}
        height={200}
        ariaLabel="Sample bars"
        svgTestId="sample-chart-svg"
        animate={false}
      />
    ))
    const fixedSvg = fixed.getByTestId('sample-chart-svg')
    expect(fixedSvg.tagName.toLowerCase()).toBe('svg')
    expect(fixedSvg).toHaveClass('ts-chart')
    expect(fixedSvg).toHaveAttribute('role', 'img')
    expect(fixedSvg).toHaveAttribute('aria-label', 'Sample bars')
    const fixedHost = fixed.container.querySelector('.ts-chart-host') as HTMLElement
    expect(fixedHost.style.height).toBe('200px')
    expect(fixedHost).not.toHaveClass(chartHostFillHeight)
    expect(rafSpy).not.toHaveBeenCalled()
    fixed.unmount()

    const fill = render(() => (
      <ChartSurface
        definition={makeBarDefinition(SAMPLE_ROWS)}
        initialWidth={480}
        height="100%"
        ariaLabel="Fill height bars"
        svgTestId="fill-chart-svg"
        animate={false}
      />
    ))
    const fillHost = fill.container.querySelector('.ts-chart-host') as HTMLElement
    expect(fillHost).toHaveClass(chartHostFillHeight)
    expect(fillHost.style.height).toBe('')
    expect(fill.getByTestId('fill-chart-svg')).toBeInTheDocument()
  })

  it('schedules entrance motion frames only when animate and animateInitial are true and reduced motion is off', () => {
    const rafSpy = vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)

    // animate={true}, animateInitial={true} -> initial: 'always' runs after prerender
    const animated = render(() => (
      <ChartSurface
        definition={makeBarDefinition(SAMPLE_ROWS)}
        initialWidth={480}
        height={200}
        animate={true}
        animateInitial={true}
      />
    ))
    expect(rafSpy).toHaveBeenCalled()
    animated.unmount()

    // animateInitial={false} -> skips entrance animation frames
    rafSpy.mockClear()
    const noEntrance = render(() => (
      <ChartSurface
        definition={makeBarDefinition(SAMPLE_ROWS)}
        initialWidth={480}
        height={200}
        animate={true}
        animateInitial={false}
      />
    ))
    expect(rafSpy).not.toHaveBeenCalled()
    noEntrance.unmount()

    // animate={false} -> static SVG renderer skips animation frames
    rafSpy.mockClear()
    const staticChart = render(() => (
      <ChartSurface
        definition={makeBarDefinition(SAMPLE_ROWS)}
        initialWidth={480}
        height={200}
        animate={false}
      />
    ))
    expect(rafSpy).not.toHaveBeenCalled()
    staticChart.unmount()

    // prefers-reduced-motion: reduce -> skips animation frames
    rafSpy.mockClear()
    const originalMatchMedia = window.matchMedia
    window.matchMedia = vi.fn().mockImplementation((query: string) => ({
      matches: query === '(prefers-reduced-motion: reduce)',
      media: query,
      onchange: null,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
      dispatchEvent: () => false,
    }))
    try {
      const reduced = render(() => (
        <ChartSurface
          definition={makeBarDefinition(SAMPLE_ROWS)}
          initialWidth={480}
          height={200}
          animate={true}
          animateInitial={true}
        />
      ))
      expect(rafSpy).not.toHaveBeenCalled()
      reduced.unmount()
    }
    finally {
      window.matchMedia = originalMatchMedia
    }
  })

  it('updates SVG geometry in place on reactive definition change without replacing the SVG node', () => {
    const [rows, setRows] = createSignal<readonly BarDatum[]>(SAMPLE_ROWS)
    const onRender = vi.fn()

    const { getByTestId, unmount } = render(() => (
      <ChartSurface
        definition={makeBarDefinition(rows())}
        initialWidth={480}
        height={200}
        svgTestId="reactive-svg"
        animate={false}
        onRender={onRender}
      />
    ))

    const initialSvg = getByTestId('reactive-svg')
    expect(initialSvg.querySelectorAll('g.ts-chart__bar-y rect, g.ts-chart__bar-y path')).toHaveLength(2)

    setRows([
      ...SAMPLE_ROWS,
      { id: 'c', category: 'C', value: 60 },
    ])

    const updatedSvg = getByTestId('reactive-svg')
    expect(updatedSvg).toBe(initialSvg)
    expect(updatedSvg.querySelectorAll('g.ts-chart__bar-y rect, g.ts-chart__bar-y path')).toHaveLength(3)
    expect(onRender.mock.calls.length).toBeGreaterThanOrEqual(2)

    expect(() => unmount()).not.toThrow()
  })

  it('renders custom renderTooltipBody content inside the portaled tooltip on keyboard focus', async () => {
    const { getByTestId, findByTestId } = render(() => (
      <ChartSurface
        definition={makeBarDefinition(SAMPLE_ROWS, { withTooltip: true })}
        initialWidth={480}
        height={200}
        svgTestId="tooltip-svg"
        animate={false}
        renderTooltipBody={ctx => (
          <div data-testid="custom-tooltip-body">
            {`Focused: ${ctx.primaryPoint?.datum.category ?? 'none'} (${ctx.points.length})`}
          </div>
        )}
      />
    ))

    const svg = getByTestId('tooltip-svg')
    vi.spyOn(svg, 'getBoundingClientRect').mockReturnValue({
      x: 0,
      y: 0,
      top: 0,
      left: 0,
      right: 480,
      bottom: 200,
      width: 480,
      height: 200,
      toJSON: () => ({}),
    })

    fireEvent.focus(svg)
    fireEvent.keyDown(svg, { key: 'ArrowRight' })

    const body = await findByTestId('custom-tooltip-body')
    expect(body).toHaveTextContent('Focused: A (1)')
  })
})
