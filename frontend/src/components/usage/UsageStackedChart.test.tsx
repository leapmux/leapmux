import type { UsageChartMetric } from './UsageStackedChart'
import type { MergedTimeSeriesBucket, TokenBucketTotals } from '~/lib/usageAggregation'
import { fireEvent, render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { loadChartRuntime } from '~/components/charts/chartRuntime'
import { stubMatchMedia } from '~/test-support/matchMediaStub'
import { formatUsageAxisValue, UsageStackedChart } from './UsageStackedChart'

function tokens(
  cacheRead: number,
  input: number,
  extra?: Partial<{ cacheWrite: number, output: number, reasoning: number }>,
): TokenBucketTotals {
  return {
    uncachedInputTokens: BigInt(input),
    cacheReadTokens: BigInt(cacheRead),
    cacheWriteTokens: BigInt(extra?.cacheWrite ?? 0),
    nonReasoningOutputTokens: BigInt(extra?.output ?? 0),
    reasoningTokens: BigInt(extra?.reasoning ?? 0),
  }
}

function bucket(
  day: number,
  cacheRead: number,
  input: number,
  costUsdMicros: bigint | null = null,
): MergedTimeSeriesBucket {
  const key = `2026-12-${String(day).padStart(2, '0')}`
  const total = BigInt(cacheRead + input)
  return {
    key,
    localDayKey: key,
    label: key,
    epochMs: Date.UTC(2026, 11, day),
    tokens: tokens(cacheRead, input),
    turnCount: total > 0n ? 1n : 0n,
    subagentTokens: 0n,
    overageTokens: 0n,
    zeroCacheTurns: 0n,
    cacheSavingsUsdMicros: 0n,
    costUsdMicros,
    totalTokens: total,
    pricedTokens: costUsdMicros !== null ? total : 0n,
    unpricedTokens: costUsdMicros !== null ? 0n : total,
    pricedRatio: costUsdMicros !== null ? 1 : 0,
    isPartialCost: false,
    isEstimatedCost: costUsdMicros !== null,
  } as MergedTimeSeriesBucket
}

const SERIES = [
  bucket(1, 50_000_000, 10_000_000, 120_000_000n),
  bucket(2, 0, 0, null),
  bucket(3, 8_000_000, 2_000_000, 20_000_000n),
]

const SERIES_TOTALS = tokens(58_000_000, 12_000_000)

function pathYBounds(el: Element): { top: number, bottom: number, height: number } {
  const d = el.getAttribute('d') ?? ''
  const ys: number[] = []
  for (const match of d.matchAll(/M\s*[-+]?\d+(?:\.\d+)?[, ]+([-+]?\d+(?:\.\d+)?)|A\S+\s+0\s+0\s+1\s+[-+]?\d+(?:\.\d+)?[, ]+([-+]?\d+(?:\.\d+)?)|V\s*([-+]?\d+(?:\.\d+)?)/gi))
    ys.push(Number(match[1] ?? match[2] ?? match[3]))
  const top = Math.min(...ys)
  const bottom = Math.max(...ys)
  return { top, bottom, height: bottom - top }
}

describe('UsageStackedChart', () => {
  beforeAll(async () => {
    await loadChartRuntime()
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('grows the bars from the baseline on initial mount via keyed motion and stacks segments proportionally without overlap', () => {
    let now = 1000
    vi.spyOn(performance, 'now').mockImplementation(() => now)
    const callbacks: FrameRequestCallback[] = []
    const rafSpy = vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => {
      callbacks.push(cb)
      return callbacks.length
    })

    const { getByTestId } = render(() => (
      <UsageStackedChart timeSeries={SERIES} totals={SERIES_TOTALS} metric="tokens" granularity="day" />
    ))

    const svg = getByTestId('usage-chart-svg')
    expect(svg.tagName.toLowerCase()).toBe('svg')
    expect(svg).toHaveAttribute('role', 'img')
    // 4 visible token segments (Dec 1 + Dec 3) plus 1 transparent anchor for empty Dec 2
    expect(svg.querySelectorAll('g.ts-chart__bar-y path[data-ts-key]:not([data-ts-key*="__empty"])')).toHaveLength(4)
    expect(rafSpy).toHaveBeenCalled()

    // Flush the first frame at t=0 (bars start collapsed near the baseline), then settle past 200ms.
    callbacks.shift()?.(now)
    const inputStart = pathYBounds(svg.querySelector('g.ts-chart__bar-y path[data-ts-key*="2026-12-01:uncachedInput"]')!)
    now += 300
    while (callbacks.length > 0)
      callbacks.shift()?.(now)

    const inputSettled = pathYBounds(svg.querySelector('g.ts-chart__bar-y path[data-ts-key*="2026-12-01:uncachedInput"]')!)
    const cacheReadSettled = pathYBounds(svg.querySelector('g.ts-chart__bar-y path[data-ts-key*="2026-12-01:cacheRead"]')!)
    expect(inputSettled.height).toBeGreaterThan(inputStart.height)
    // Cache read (50M) stacks directly above uncached input (10M) without overlap and ~5x taller.
    expect(cacheReadSettled.bottom).toBeCloseTo(inputSettled.top, 0)
    expect(cacheReadSettled.height / inputSettled.height).toBeGreaterThan(4.5)
    expect(cacheReadSettled.height / inputSettled.height).toBeLessThan(5.5)
  })

  it('rescales the Y-axis, preserves surviving bar elements, and increases bar height when toggling a series', () => {
    let now = 2000
    vi.spyOn(performance, 'now').mockImplementation(() => now)
    const callbacks: FrameRequestCallback[] = []
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => {
      callbacks.push(cb)
      return callbacks.length
    })
    const flushAnimation = () => {
      now += 300
      while (callbacks.length > 0)
        callbacks.shift()?.(now)
    }

    const { container, getByRole, getByTestId } = render(() => (
      <UsageStackedChart timeSeries={SERIES} totals={SERIES_TOTALS} metric="tokens" granularity="day" />
    ))
    flushAnimation()

    const svgBefore = getByTestId('usage-chart-svg')
    expect(getByTestId('usage-chart-y-max')).toHaveTextContent('60.0M')
    expect(container.querySelectorAll('[data-testid="usage-chart-y-max"]')).toHaveLength(1)

    const survivingInputBarBefore = svgBefore.querySelector(
      'g.ts-chart__bar-y path[data-ts-key*="2026-12-01:uncachedInput"]',
    )!
    expect(survivingInputBarBefore).toBeTruthy()
    const heightBefore = pathYBounds(survivingInputBarBefore).height

    const cacheReadBtn = getByRole('button', { name: /Cache read/ })
    fireEvent.click(cacheReadBtn)
    flushAnimation()

    expect(getByTestId('usage-chart-svg')).toBe(svgBefore)
    expect(getByTestId('usage-chart-y-max')).toHaveTextContent('10.0M')
    expect(container.querySelectorAll('[data-testid="usage-chart-y-max"]')).toHaveLength(1)

    const survivingInputBarAfter = svgBefore.querySelector(
      'g.ts-chart__bar-y path[data-ts-key*="2026-12-01:uncachedInput"]',
    )!
    expect(survivingInputBarAfter).toBe(survivingInputBarBefore)
    expect(pathYBounds(survivingInputBarAfter).height).toBeGreaterThan(heightBefore * 5)

    // Second click restores the 60.0M scale
    fireEvent.click(cacheReadBtn)
    flushAnimation()
    expect(getByTestId('usage-chart-y-max')).toHaveTextContent('60.0M')
    expect(container.querySelectorAll('[data-testid="usage-chart-y-max"]')).toHaveLength(1)
  })

  it('preserves zero-token middle buckets on the X-axis, renders a single 0 tick, and keeps buckets keyboard-navigable when all series are hidden', async () => {
    const matchMedia = stubMatchMedia(query => query === '(prefers-reduced-motion: reduce)')

    try {
      const { container, getByTestId, findByTestId } = render(() => (
        <UsageStackedChart timeSeries={SERIES} totals={SERIES_TOTALS} metric="tokens" granularity="day" />
      ))

      const svg = getByTestId('usage-chart-svg')
      vi.spyOn(svg, 'getBoundingClientRect').mockReturnValue({
        x: 0,
        y: 0,
        top: 0,
        left: 0,
        right: 640,
        bottom: 220,
        width: 640,
        height: 220,
        toJSON: () => ({}),
      })
      const xTickLabels = Array.from(svg.querySelectorAll('text[data-ts-key^="x-tick-label:"]'))
        .map(el => el.textContent)
      expect(xTickLabels).toContain('Dec 2')

      // Hide all 5 token categories -> settled single '0' Y-axis tick (no duplicate 0, 0, 1, 1)
      for (const key of ['cacheRead', 'cacheWrite', 'uncachedInput', 'output', 'reasoning']) {
        const btn = container.querySelector(`button[data-series="${key}"]`) as HTMLButtonElement
        fireEvent.click(btn)
      }

      expect(getByTestId('usage-chart-y-max')).toHaveTextContent('0')
      expect(container.querySelectorAll('[data-testid="usage-chart-y-max"]')).toHaveLength(1)
      const yTickTexts = Array.from(svg.querySelectorAll('text[data-ts-key^="y-tick-label:"]'))
        .map(el => el.textContent)
      expect(yTickTexts).toEqual(['0'])

      // Middle empty day stays on the X-axis even when all series are hidden
      const xTickLabelsAfter = Array.from(svg.querySelectorAll('text[data-ts-key^="x-tick-label:"]'))
        .map(el => el.textContent)
      expect(xTickLabelsAfter).toContain('Dec 2')

      // Transparent anchor rows still let keyboard focus inspect buckets when every series is hidden
      fireEvent.focus(svg)
      fireEvent.keyDown(svg, { key: 'ArrowRight' })
      const tip = await findByTestId('usage-chart-tooltip')
      expect(tip.textContent).toContain('Dec 1')
      expect(tip.textContent).toContain('60.0M tok')
    }
    finally {
      matchMedia.restore()
    }
  })

  it('switches between tokens and cost metrics and hides token legend chips in cost mode', () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const [metric, setMetric] = createSignal<UsageChartMetric>('tokens')
    const { container, getByTestId } = render(() => (
      <UsageStackedChart timeSeries={SERIES} totals={SERIES_TOTALS} metric={metric()} granularity="day" />
    ))

    expect(container.querySelector('[data-series="cacheRead"]')).toBeTruthy()
    expect(getByTestId('usage-chart-y-max')).toHaveTextContent('60.0M')

    setMetric('cost')
    expect(container.querySelector('[data-series="cacheRead"]')).toBeNull()
    expect(getByTestId('usage-chart-y-max')).toHaveTextContent('$120')
    const costBars = getByTestId('usage-chart-svg').querySelectorAll('g.ts-chart__bar-y path[data-ts-key*="cost"]')
    expect(costBars.length).toBeGreaterThanOrEqual(2)
  })

  it('supports keyboard focus navigation and shows the frosted tooltip popover', async () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const { getByTestId, findByTestId } = render(() => (
      <UsageStackedChart timeSeries={SERIES} totals={SERIES_TOTALS} metric="tokens" granularity="day" />
    ))

    const svg = getByTestId('usage-chart-svg')
    vi.spyOn(svg, 'getBoundingClientRect').mockReturnValue({
      x: 0,
      y: 0,
      top: 0,
      left: 0,
      right: 640,
      bottom: 220,
      width: 640,
      height: 220,
      toJSON: () => ({}),
    })

    fireEvent.focus(svg)
    fireEvent.keyDown(svg, { key: 'ArrowRight' })

    const tip = await findByTestId('usage-chart-tooltip')
    expect(tip.textContent).toContain('Dec 1')
    expect(tip.textContent).toContain('60.0M tok')
    expect(tip.textContent).toContain('~$120.00')

    // Advancing keyboard focus steps onto the empty middle day (Dec 2), then Dec 3, updating in place.
    const tooltipCardBefore = tip
    fireEvent.keyDown(svg, { key: 'ArrowRight' })
    expect(tip.textContent).toContain('Dec 2')
    expect(tip.textContent).toContain('0 tok')

    fireEvent.keyDown(svg, { key: 'ArrowRight' })
    const updatedTip = await findByTestId('usage-chart-tooltip')
    expect(updatedTip).toBe(tooltipCardBefore)
    expect(updatedTip.textContent).toContain('Dec 3')
    expect(updatedTip.textContent).toContain('10.0M tok')
    expect(updatedTip.textContent).toContain('~$20.00')
  })

  it('renders an empty state when timeSeries is empty', () => {
    const { getByText, queryByTestId } = render(() => (
      <UsageStackedChart timeSeries={[]} totals={tokens(0, 0)} metric="tokens" granularity="day" />
    ))

    expect(getByText('No usage recorded in this period.')).toBeInTheDocument()
    expect(queryByTestId('usage-chart-svg')).toBeNull()
  })

  it('formats token and cost axis values across boundaries', () => {
    expect(formatUsageAxisValue(0, 'tokens')).toBe('0')
    expect(formatUsageAxisValue(-10, 'tokens')).toBe('0')
    expect(formatUsageAxisValue(Number.NaN, 'tokens')).toBe('0')
    expect(formatUsageAxisValue(10_000_000, 'tokens')).toBe('10.0M')
    expect(formatUsageAxisValue(60_000_000, 'tokens')).toBe('60.0M')

    expect(formatUsageAxisValue(0, 'cost')).toBe('$0')
    expect(formatUsageAxisValue(500_000, 'cost')).toBe('$0.50')
    expect(formatUsageAxisValue(2_500_000, 'cost')).toBe('$2.5')
    expect(formatUsageAxisValue(25_000_000, 'cost')).toBe('$25')
    expect(formatUsageAxisValue(150_000_000, 'cost')).toBe('$150')
    expect(formatUsageAxisValue(12_500_000_000, 'cost')).toBe('$12.5K')
  })

  it('keeps empty/unpriced buckets keyboard-navigable, formats screen-reader tooltip aria-labels, shows token breakdown in cost mode, and deduplicates small Y ticks', async () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const { getByTestId, findByTestId, unmount } = render(() => (
      <UsageStackedChart timeSeries={SERIES} totals={SERIES_TOTALS} metric="cost" granularity="day" />
    ))

    const svg = getByTestId('usage-chart-svg')
    vi.spyOn(svg, 'getBoundingClientRect').mockReturnValue({
      x: 0,
      y: 0,
      top: 0,
      left: 0,
      right: 640,
      bottom: 220,
      width: 640,
      height: 220,
      toJSON: () => ({}),
    })

    fireEvent.focus(svg)
    fireEvent.keyDown(svg, { key: 'ArrowRight' })

    const tip = await findByTestId('usage-chart-tooltip')
    // Est. cost mode still shows the 5-category token breakdown alongside Est. cost.
    expect(tip.textContent).toContain('Est. cost')
    expect(tip.textContent).toContain('Cache read')
    expect(tip.textContent).toContain('Uncached input')

    // Screen-reader aria-label on the status tooltip container uses formatted USD, never raw micro-dollars.
    const statusContainer = tip.closest('[role="status"]')
    expect(statusContainer).toBeTruthy()
    expect(statusContainer?.getAttribute('aria-label')).not.toContain('120,000,000')
    expect(statusContainer?.getAttribute('aria-label')).toContain('$120.00')

    // ArrowRight lands on the zero/unpriced middle bucket (Dec 2) instead of skipping to Dec 3.
    fireEvent.keyDown(svg, { key: 'ArrowRight' })
    expect(tip.textContent).toContain('Dec 2')
    unmount()

    // Small positive totals (1 token) must not emit duplicate Y ticks like ['0', '0', '1', '1'].
    const tinySeries = [bucket(1, 0, 1, 1_000n)]
    const tiny = render(() => (
      <UsageStackedChart timeSeries={tinySeries} totals={tokens(0, 1)} metric="tokens" granularity="day" />
    ))
    const tinyYLabels = Array.from(tiny.getByTestId('usage-chart-svg').querySelectorAll('text[data-ts-key^="y-tick-label:"]'))
      .map(el => el.textContent)
    expect(new Set(tinyYLabels).size).toBe(tinyYLabels.length)
  })

  it('enforces a 1px minimum height floor for tiny positive stacked segments without shifting the column top or inflating empty buckets', () => {
    const matchMedia = stubMatchMedia(query => query === '(prefers-reduced-motion: reduce)')
    try {
      const tinyReasoningDay: MergedTimeSeriesBucket = {
        ...bucket(1, 50_000_000, 10_000_000, 120_000_000n),
        tokens: tokens(50_000_000, 10_000_000, { reasoning: 500 }),
        totalTokens: 60_000_500n,
      }
      const emptyDay = bucket(2, 0, 0, null)
      const { getByTestId } = render(() => (
        <UsageStackedChart
          timeSeries={[tinyReasoningDay, emptyDay]}
          totals={tokens(50_000_000, 10_000_000, { reasoning: 500 })}
          metric="tokens"
          granularity="day"
        />
      ))

      const svg = getByTestId('usage-chart-svg')
      const inputBounds = pathYBounds(svg.querySelector('g.ts-chart__bar-y path[data-ts-key*="2026-12-01:uncachedInput"]')!)
      const reasoningBounds = pathYBounds(svg.querySelector('g.ts-chart__bar-y path[data-ts-key*="2026-12-01:reasoning"]')!)
      const cacheReadBounds = pathYBounds(svg.querySelector('g.ts-chart__bar-y path[data-ts-key*="2026-12-01:cacheRead"]')!)
      const emptyBounds = pathYBounds(svg.querySelector('g.ts-chart__bar-y path[data-ts-key*="2026-12-02:__empty"]')!)

      // 500 reasoning tokens on a 60M scale must remain visible (>= 1px), flush between input and cache read.
      expect(reasoningBounds.height).toBeGreaterThanOrEqual(0.99)
      expect(reasoningBounds.bottom).toBeCloseTo(inputBounds.top, 1)
      expect(cacheReadBounds.bottom).toBeCloseTo(reasoningBounds.top, 1)
      // Empty zero-token anchor stays 0px tall.
      expect(emptyBounds.height).toBe(0)
    }
    finally {
      matchMedia.restore()
    }
  })
})
