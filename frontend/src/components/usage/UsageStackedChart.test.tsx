import type { UsageChartMetric } from './UsageStackedChart'
import type { MergedTimeSeriesBucket, TokenBucketTotals } from '~/lib/usageAggregation'
import { fireEvent, render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { preloadChartRuntimeForTest } from '~/components/charts/chartRuntime'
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

describe('usageStackedChart', () => {
  beforeAll(async () => {
    await preloadChartRuntimeForTest()
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('grows the bars from the baseline on initial mount via keyed motion', () => {
    const rafSpy = vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const { getByTestId } = render(() => (
      <UsageStackedChart timeSeries={SERIES} totals={SERIES_TOTALS} metric="tokens" granularity="day" />
    ))

    const svg = getByTestId('usage-chart-svg')
    expect(svg.tagName.toLowerCase()).toBe('svg')
    expect(svg).toHaveAttribute('role', 'img')
    expect(svg.querySelectorAll('g.ts-chart__bar-y path[data-ts-key]')).toHaveLength(4)
    expect(rafSpy).toHaveBeenCalled()
  })

  it('rescales the Y-axis and preserves surviving bar elements when toggling a series', () => {
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1)
    const { container, getByRole, getByTestId } = render(() => (
      <UsageStackedChart timeSeries={SERIES} totals={SERIES_TOTALS} metric="tokens" granularity="day" />
    ))

    const svgBefore = getByTestId('usage-chart-svg')
    expect(getByTestId('usage-chart-y-max')).toHaveTextContent('60.0M')
    expect(container.querySelectorAll('[data-testid="usage-chart-y-max"]')).toHaveLength(1)

    const survivingInputBarBefore = svgBefore.querySelector(
      'g.ts-chart__bar-y path[data-ts-key*="2026-12-01:uncachedInput"]',
    )
    expect(survivingInputBarBefore).toBeTruthy()

    const cacheReadBtn = getByRole('button', { name: /Cache read/ })
    fireEvent.click(cacheReadBtn)

    expect(getByTestId('usage-chart-svg')).toBe(svgBefore)
    expect(getByTestId('usage-chart-y-max')).toHaveTextContent('10.0M')
    expect(container.querySelectorAll('[data-testid="usage-chart-y-max"]')).toHaveLength(1)

    const survivingInputBarAfter = svgBefore.querySelector(
      'g.ts-chart__bar-y path[data-ts-key*="2026-12-01:uncachedInput"]',
    )
    expect(survivingInputBarAfter).toBe(survivingInputBarBefore)

    // Second click restores the 60.0M scale
    fireEvent.click(cacheReadBtn)
    expect(getByTestId('usage-chart-y-max')).toHaveTextContent('60.0M')
    expect(container.querySelectorAll('[data-testid="usage-chart-y-max"]')).toHaveLength(1)
  })

  it('preserves zero-token middle buckets on the X-axis and renders a single 0 tick when all series are hidden', () => {
    const originalMatchMedia = window.matchMedia
    window.matchMedia = vi.fn().mockImplementation((query: string) => ({
      matches: query === '(prefers-reduced-motion: reduce)',
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })) as unknown as typeof window.matchMedia

    try {
      const { container, getByTestId } = render(() => (
        <UsageStackedChart timeSeries={SERIES} totals={SERIES_TOTALS} metric="tokens" granularity="day" />
      ))

      const svg = getByTestId('usage-chart-svg')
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
    }
    finally {
      window.matchMedia = originalMatchMedia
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

    // Advancing keyboard focus to the next non-empty bucket updates the tooltip content reactively
    fireEvent.keyDown(svg, { key: 'ArrowRight' })
    const updatedTip = await findByTestId('usage-chart-tooltip')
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
})
