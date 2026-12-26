import type { MergedBucketRow } from '~/lib/usageAggregation'
import { fireEvent, render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { HIDE_DELAY_MS, SHOW_DELAY_MS } from '~/components/common/Tooltip'
import { UsageHeatmap } from './UsageHeatmap'

function dayBucket(localDayKey: string, totalTokens: bigint): MergedBucketRow {
  return {
    localDayKey,
    totalTokens,
  } as MergedBucketRow
}

// Saturday, Dec 26, 2026: current week is Mon Dec 21 .. Sun Dec 27 (Dec 27 is future).
const FIXED_TODAY = new Date(2026, 11, 26)

describe('UsageHeatmap', () => {
  it('renders 56 focusable button cells covering active opacity tiers, zero, no-data, and future states', () => {
    const buckets: MergedBucketRow[] = [
      dayBucket('2026-12-25', 100_000n), // 100% -> opacity 1 (peak)
      dayBucket('2026-12-24', 70_000n), // 70% -> opacity 0.78
      dayBucket('2026-12-23', 40_000n), // 40% -> opacity 0.55
      dayBucket('2026-12-22', 10_000n), // 10% -> opacity 0.3
    ]

    const { container, getByTestId } = render(() => (
      <UsageHeatmap
        buckets={buckets}
        now={FIXED_TODAY}
        noDataDates={new Set(['2026-12-21'])}
        rangeStartDayKey="2026-12-15"
        retentionDays={30}
        paceMode="workday"
      />
    ))

    const root = getByTestId('usage-heatmap')
    const buttons = root.querySelectorAll<HTMLButtonElement>('button[data-heatmap-date]')
    expect(buttons).toHaveLength(56)
    expect(root.querySelector('svg')).toBeNull()

    const byDate = (date: string) => container.querySelector<HTMLButtonElement>(`button[data-heatmap-date="${date}"]`)!

    // Active intensity tiers (encoded in background-color alpha, never button opacity)
    expect(byDate('2026-12-25')).toHaveAttribute('data-heatmap-state', 'active')
    expect(byDate('2026-12-25')).toHaveAttribute('data-heatmap-tier', '4')
    expect(byDate('2026-12-25').style.opacity).toBe('')
    expect(byDate('2026-12-25')).toHaveAttribute('aria-label', 'Dec 25: 100.0K tokens')

    expect(byDate('2026-12-24')).toHaveAttribute('data-heatmap-state', 'active')
    expect(byDate('2026-12-24')).toHaveAttribute('data-heatmap-tier', '3')

    expect(byDate('2026-12-23')).toHaveAttribute('data-heatmap-state', 'active')
    expect(byDate('2026-12-23')).toHaveAttribute('data-heatmap-tier', '2')

    expect(byDate('2026-12-22')).toHaveAttribute('data-heatmap-state', 'active')
    expect(byDate('2026-12-22')).toHaveAttribute('data-heatmap-tier', '1')

    // Zero day within range and retention
    expect(byDate('2026-12-26')).toHaveAttribute('data-heatmap-state', 'zero')
    expect(byDate('2026-12-26')).toHaveAttribute('aria-label', 'Dec 26: 0 tokens')

    // Explicit noDataDates
    expect(byDate('2026-12-21')).toHaveAttribute('data-heatmap-state', 'no-data')
    expect(byDate('2026-12-21')).toHaveAttribute('aria-label', 'Dec 21: No Worker data')

    // Earlier than rangeStartDayKey -> no-data
    expect(byDate('2026-12-14')).toHaveAttribute('data-heatmap-state', 'no-data')

    // Future day (Sun Dec 27)
    expect(byDate('2026-12-27')).toHaveAttribute('data-heatmap-state', 'future')
    expect(byDate('2026-12-27')).toHaveAttribute('aria-label', 'Dec 27: Future')

    // Header best day and stats
    expect(root.textContent).toContain('Best day: Dec 25 (100.0K)')
    expect(root.textContent).toContain('Weekday-heavy pattern (100% Mon–Fri)')
    expect(root.textContent).toContain('Workday-aware pace enabled (5d/wk schedule)')
    expect(root.textContent).toContain('Retention: 30 days')
  })

  it('updates the inline hover summary on keyboard focus and clears it on blur', () => {
    const { container, getByTestId, queryByTestId } = render(() => (
      <UsageHeatmap
        buckets={[dayBucket('2026-12-25', 50_000n)]}
        now={FIXED_TODAY}
      />
    ))

    expect(queryByTestId('usage-heatmap-hover')).toBeNull()

    const activeBtn = container.querySelector<HTMLButtonElement>('button[data-heatmap-date="2026-12-25"]')!
    fireEvent.focus(activeBtn)
    expect(getByTestId('usage-heatmap-hover')).toHaveTextContent('Dec 25: 50.0K tokens')

    const futureBtn = container.querySelector<HTMLButtonElement>('button[data-heatmap-date="2026-12-27"]')!
    fireEvent.focus(futureBtn)
    expect(getByTestId('usage-heatmap-hover')).toHaveTextContent('Dec 27: Future')

    fireEvent.blur(futureBtn)
    expect(queryByTestId('usage-heatmap-hover')).toBeNull()

    // Mouse hover and leave update and clear the inline summary too
    fireEvent.mouseEnter(activeBtn)
    expect(getByTestId('usage-heatmap-hover')).toHaveTextContent('Dec 25: 50.0K tokens')
    fireEvent.mouseLeave(activeBtn)
    expect(queryByTestId('usage-heatmap-hover')).toBeNull()
  })

  it('treats explicit zero-token buckets as zero state rather than active', () => {
    const { container } = render(() => (
      <UsageHeatmap
        buckets={[dayBucket('2026-12-25', 0n)]}
        now={FIXED_TODAY}
      />
    ))
    const cell = container.querySelector<HTMLButtonElement>('button[data-heatmap-date="2026-12-25"]')!
    expect(cell).toHaveAttribute('data-heatmap-state', 'zero')
    expect(cell).toHaveAttribute('aria-label', 'Dec 25: 0 tokens')
  })

  it('classifies balanced weekday/weekend activity and renders empty buckets cleanly', () => {
    // Dec 25 is Friday (weekday), Dec 26 is Saturday (weekend) -> 50% weekday -> Balanced
    const balanced = render(() => (
      <UsageHeatmap
        buckets={[
          dayBucket('2026-12-25', 50_000n),
          dayBucket('2026-12-26', 50_000n),
        ]}
        now={FIXED_TODAY}
        paceMode="continuous"
        retentionDays={0}
      />
    ))
    expect(balanced.getByTestId('usage-heatmap').textContent).toContain('Balanced pattern (50% Mon–Fri)')
    expect(balanced.getByTestId('usage-heatmap').textContent).toContain('Continuous pace enabled (24/7 schedule)')
    expect(balanced.getByTestId('usage-heatmap').textContent).toContain('Kept on the Worker without a limit')
    balanced.unmount()

    // Empty buckets
    const empty = render(() => (
      <UsageHeatmap buckets={[]} now={FIXED_TODAY} />
    ))
    const emptyText = empty.getByTestId('usage-heatmap').textContent ?? ''
    expect(emptyText).toContain('Slashed cell = no Worker data')
    expect(emptyText).not.toContain('Best day:')
    expect(emptyText).not.toContain('pattern')
  })

  it('marks zero-token days older than retentionDays as no-data independently of rangeStartDayKey', () => {
    // 30-day retention inclusive of Dec 26 sets cutoff at Nov 27 (Nov 26 is outside retention).
    const { container } = render(() => (
      <UsageHeatmap
        buckets={[dayBucket('2026-11-25', 25_000n)]}
        now={FIXED_TODAY}
        retentionDays={30}
      />
    ))
    const byDate = (date: string) => container.querySelector<HTMLButtonElement>(`button[data-heatmap-date="${date}"]`)!
    expect(byDate('2026-11-26')).toHaveAttribute('data-heatmap-state', 'no-data')
    expect(byDate('2026-11-27')).toHaveAttribute('data-heatmap-state', 'zero')
    // Active data older than retentionDays still renders as active
    expect(byDate('2026-11-25')).toHaveAttribute('data-heatmap-state', 'active')
  })

  it('keeps button opacity at full contrast for focus rings and refreshes hovered summary when buckets update', () => {
    vi.useFakeTimers()
    try {
      const [buckets, setBuckets] = createSignal<MergedBucketRow[]>([
        dayBucket('2026-12-25', 100_000n),
        dayBucket('2026-12-22', 10_000n), // low-activity tier (< 25%)
      ])
      const { container, getByTestId } = render(() => (
        <UsageHeatmap buckets={buckets()} now={FIXED_TODAY} />
      ))

      const lowBtn = container.querySelector<HTMLButtonElement>('button[data-heatmap-date="2026-12-22"]')!
      // Low-activity cells must not dim the whole <button> (and its :focus-visible outline) with inline opacity.
      expect(lowBtn.style.opacity).toBe('')
      expect(lowBtn).toHaveAttribute('data-heatmap-tier', '1')

      fireEvent.focus(lowBtn)
      expect(getByTestId('usage-heatmap-hover')).toHaveTextContent('Dec 22: 10.0K tokens')
      vi.advanceTimersByTime(SHOW_DELAY_MS)

      // Single shared anchored tooltip renders for the active cell (never 56 tooltip nodes).
      const tooltips = document.querySelectorAll('[role="tooltip"]')
      expect(tooltips).toHaveLength(1)
      expect(tooltips[0]).toHaveTextContent('Dec 22: 10.0K tokens')

      // Live data refresh while focused updates both inline summary and shared tooltip without recreating the button.
      setBuckets([
        dayBucket('2026-12-25', 100_000n),
        dayBucket('2026-12-22', 45_000n),
      ])
      expect(container.querySelector('button[data-heatmap-date="2026-12-22"]')).toBe(lowBtn)
      expect(getByTestId('usage-heatmap-hover')).toHaveTextContent('Dec 22: 45.0K tokens')
      expect(document.querySelector('[role="tooltip"]')).toHaveTextContent('Dec 22: 45.0K tokens')

      // Blur dismisses the shared tooltip cleanly after the hide delay.
      fireEvent.blur(lowBtn)
      vi.advanceTimersByTime(HIDE_DELAY_MS)
      expect(document.querySelectorAll('[role="tooltip"]')).toHaveLength(0)
    }
    finally {
      vi.useRealTimers()
    }
  })
})
