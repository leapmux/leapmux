import type { MergedTimeSeriesBucket, TokenBucketTotals } from '~/lib/usageAggregation'
import { fireEvent, render } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { UsageStackedChart } from './UsageStackedChart'

function tokens(cacheRead: number, input: number): TokenBucketTotals {
  return {
    uncachedInputTokens: BigInt(input),
    cacheReadTokens: BigInt(cacheRead),
    cacheWriteTokens: 0n,
    nonReasoningOutputTokens: 0n,
    reasoningTokens: 0n,
  }
}

function bucket(day: number, cacheRead: number, input: number): MergedTimeSeriesBucket {
  const key = `2026-12-${String(day).padStart(2, '0')}`
  return {
    key,
    localDayKey: key,
    label: key,
    epochMs: Date.UTC(2026, 11, day),
    tokens: tokens(cacheRead, input),
    turnCount: 1n,
    subagentTokens: 0n,
    overageTokens: 0n,
    zeroCacheTurns: 0n,
    cacheSavingsUsdMicros: 0n,
    costUsdMicros: null,
    totalTokens: BigInt(cacheRead + input),
    pricedTokens: 0n,
    unpricedTokens: BigInt(cacheRead + input),
    pricedRatio: 0,
    isPartialCost: false,
    isEstimatedCost: false,
  } as MergedTimeSeriesBucket
}

const SERIES = [
  bucket(1, 900, 100),
  bucket(2, 300, 50),
]

/** Queue animation frames, so a case can look at the chart before and after them. */
function queueFrames(): () => void {
  const queued: FrameRequestCallback[] = []
  vi.spyOn(window, 'requestAnimationFrame').mockImplementation((callback) => {
    queued.push(callback)
    return queued.length
  })
  vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
  return () => {
    while (queued.length > 0)
      queued.shift()!(0)
  }
}

describe('usageStackedChart', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  function mount() {
    return render(() => (
      <UsageStackedChart timeSeries={SERIES} totals={tokens(1200, 150)} metric="tokens" granularity="day" />
    ))
  }

  // The first frame paints the bars on the baseline, and the transition grows them from there.
  it('grows the bars from the baseline after the first frames', () => {
    const flushFrames = queueFrames()
    const { container } = mount()
    const segment = container.querySelector('rect[data-series-rect="cacheRead"]') as SVGRectElement
    expect(segment.style.transform).toBe('translateY(0px) scaleY(0)')
    flushFrames()
    expect(segment.style.transform).not.toBe('translateY(0px) scaleY(0)')
    expect(segment.style.transform).toMatch(/^translateY\(-?[\d.]+px\) scaleY\([\d.]+\)$/)
  })

  // The transform draws the segment between its top and its bottom: the plot's full height,
  // scaled about the baseline and moved up to the top of the segments below it.
  it('draws each segment at its height through the transform', () => {
    const flushFrames = queueFrames()
    const { container } = mount()
    flushFrames()
    const column = container.querySelector('[data-col="0"]')!
    const input = column.querySelector('rect[data-series-rect="uncachedInput"]') as SVGRectElement
    const cacheRead = column.querySelector('rect[data-series-rect="cacheRead"]') as SVGRectElement
    const inputHeight = Number(input.dataset.height)
    const cacheReadHeight = Number(cacheRead.dataset.height)
    expect(inputHeight).toBeGreaterThan(0)
    expect(cacheReadHeight).toBeGreaterThan(inputHeight)
    // The base rect spans the plot, so the scale is the share of the plot that the segment takes.
    const plotHeight = Number(input.getAttribute('height'))
    expect(input.style.transform).toBe(`translateY(0px) scaleY(${inputHeight / plotHeight})`)
    expect(cacheRead.style.transform).toBe(`translateY(${-inputHeight}px) scaleY(${cacheReadHeight / plotHeight})`)
  })

  it('keeps the segment elements when a series is toggled', () => {
    const flushFrames = queueFrames()
    const { container, getByRole } = mount()
    flushFrames()
    const before = container.querySelector('rect[data-series-rect="uncachedInput"]') as SVGRectElement
    const heightBefore = Number(before.dataset.height)
    fireEvent.click(getByRole('button', { name: /Cache Read/ }))
    const after = container.querySelector('rect[data-series-rect="uncachedInput"]') as SVGRectElement
    expect(after).toBe(before)
    // Without Cache Read, the axis rescales and the input segment takes more of the plot.
    expect(Number(after.dataset.height)).toBeGreaterThan(heightBefore)
  })
})
