import { describe, expect, it } from 'vitest'
import { UsageQuotaProvenance } from '~/generated/proto/leapmux/v1/usage_pb'
import {
  computeContinuousElapsedRatio,
  computeUsagePace,
  computeWorkdayElapsedRatio,
  formatEtaDuration,
  isQuotaStale,
  USAGE_QUOTA_STALE_MS,
  workdayMsBetween,
} from '~/lib/usagePace'
import { PINNED_TEST_TIMEZONE } from '../../vitest.node'

describe('the pinned test timezone', () => {
  it('runs in America/New_York with DST transitions active', () => {
    expect(new Intl.DateTimeFormat().resolvedOptions().timeZone).toBe(PINNED_TEST_TIMEZONE)
    expect(new Date(2030, 0, 1).getTimezoneOffset()).toBe(300)
    expect(new Date(2030, 6, 1).getTimezoneOffset()).toBe(240)
  })
})

describe('workdayMsBetween and elapsed ratios', () => {
  it('excludes weekend hours in workday mode while continuous mode advances through Saturday and Sunday', () => {
    // 7-day window: Mon Jan 7 2030 09:00 EST -> Mon Jan 14 2030 09:00 EST (all standard time).
    const startMs = new Date(2030, 0, 7, 9, 0, 0).getTime()
    const endMs = new Date(2030, 0, 14, 9, 0, 0).getTime()
    const totalWorkdayMs = workdayMsBetween(startMs, endMs)
    // Mon 15h + Tue..Fri 96h + next Mon 9h = 120h.
    expect(totalWorkdayMs).toBe(120 * 3600 * 1000)

    const satNoon = new Date(2030, 0, 12, 12, 0, 0).getTime()
    const sunNoon = new Date(2030, 0, 13, 12, 0, 0).getTime()

    // Workday elapsed stops at Friday 24:00 (111h / 120h = 0.925) across the whole weekend.
    expect(computeWorkdayElapsedRatio(startMs, endMs, satNoon)).toBeCloseTo(111 / 120, 6)
    expect(computeWorkdayElapsedRatio(startMs, endMs, sunNoon)).toBeCloseTo(111 / 120, 6)

    // Continuous 24/7 elapsed keeps advancing across Saturday and Sunday.
    expect(computeContinuousElapsedRatio(startMs, endMs, satNoon)).toBeCloseTo((5 * 24 + 3) / 168, 6)
    expect(computeContinuousElapsedRatio(startMs, endMs, sunNoon)).toBeCloseTo((6 * 24 + 3) / 168, 6)
  })

  it('falls back to continuous ratio when an entire short window lies inside a weekend', () => {
    // Saturday 10:00 -> Saturday 15:00 (5h window, 0 workday ms).
    const startMs = new Date(2030, 0, 12, 10, 0, 0).getTime()
    const endMs = new Date(2030, 0, 12, 15, 0, 0).getTime()
    const midday = new Date(2030, 0, 12, 12, 30, 0).getTime()

    expect(workdayMsBetween(startMs, endMs)).toBe(0)
    expect(computeWorkdayElapsedRatio(startMs, endMs, midday)).toBeCloseTo(0.5, 6)
  })

  it('computes exact wall-clock workday elapsed ratios across DST spring-forward and fall-back transitions', () => {
    // Spring-forward: Sun Mar 10 2030 (23-hour day).
    // Window: Fri Mar 8 2030 00:00 EST -> Fri Mar 15 2030 00:00 EDT (167 real hours, 120 workday hours).
    const springStart = new Date(2030, 2, 8, 0, 0, 0).getTime()
    const springEnd = new Date(2030, 2, 15, 0, 0, 0).getTime()
    expect(springEnd - springStart).toBe(167 * 3600 * 1000)
    expect(workdayMsBetween(springStart, springEnd)).toBe(120 * 3600 * 1000)

    const monAfterSpring = new Date(2030, 2, 11, 12, 0, 0).getTime()
    // Fri (24h) + Mon morning (12h) = 36h of 120h = 30%.
    expect(computeWorkdayElapsedRatio(springStart, springEnd, monAfterSpring)).toBeCloseTo(36 / 120, 6)

    // Fall-back: Sun Nov 3 2030 (25-hour day).
    // Window: Fri Nov 1 2030 00:00 EDT -> Fri Nov 8 2030 00:00 EST (169 real hours, 120 workday hours).
    const fallStart = new Date(2030, 10, 1, 0, 0, 0).getTime()
    const fallEnd = new Date(2030, 10, 8, 0, 0, 0).getTime()
    expect(fallEnd - fallStart).toBe(169 * 3600 * 1000)
    expect(workdayMsBetween(fallStart, fallEnd)).toBe(120 * 3600 * 1000)

    const monAfterFall = new Date(2030, 10, 4, 12, 0, 0).getTime()
    expect(computeWorkdayElapsedRatio(fallStart, fallEnd, monAfterFall)).toBeCloseTo(36 / 120, 6)
  })
})

describe('computeUsagePace', () => {
  it('projects linear exhaustion ETA when burning faster than pace', () => {
    // 5-hour weekday window: Tue Jan 8 2030 09:00 -> 14:00 EST.
    // At 12:00 (180m elapsed, 120m remaining), utilization is 84% (0.84).
    // Remaining to 100% = 180 * (0.16 / 0.84) = 34.2857m -> ~34m.
    const resetsAt = new Date(2030, 0, 8, 14, 0, 0).toISOString()
    const now = new Date(2030, 0, 8, 12, 0, 0)
    const observedAt = new Date(now.getTime() - 2 * 60 * 1000).toISOString()

    const metrics = computeUsagePace({
      utilization: 0.84,
      windowDurationSecs: 5 * 3600,
      resetsAt,
      observedAt,
      sourceProvenance: UsageQuotaProvenance.PASSIVE_STREAM,
      paceMode: 'workday',
      now,
    })

    expect(metrics.elapsedContinuous).toBeCloseTo(0.6, 6)
    expect(metrics.paceTick).toBeCloseTo(0.6, 6)
    expect(metrics.pacePercent).toBeCloseTo(60, 4)
    expect(metrics.paceDelta).toBeCloseTo(0.24, 6)
    expect(metrics.runsOutBeforeReset).toBe(true)
    expect(metrics.etaLabel).toBe('Runs out in ~34m')
    expect(metrics.isStale).toBe(false)
    expect(metrics.staleReason).toBeNull()
  })

  it('reports lasting to reset when burning below pace or at zero utilization', () => {
    const resetsAt = new Date(2030, 0, 8, 14, 0, 0).toISOString()
    const now = new Date(2030, 0, 8, 12, 0, 0)

    const low = computeUsagePace({
      utilization: 0.25,
      windowDurationSecs: 5 * 3600,
      resetsAt,
      observedAt: now.toISOString(),
      sourceProvenance: UsageQuotaProvenance.ACTIVE_RPC,
      paceMode: 'continuous',
      now,
    })
    expect(low.runsOutBeforeReset).toBe(false)
    expect(low.exhaustionEtaMs).toBeNull()
    expect(low.etaLabel).toBe('Lasts to reset')

    const zero = computeUsagePace({
      utilization: 0,
      windowDurationSecs: 5 * 3600,
      resetsAt,
      observedAt: now.toISOString(),
      sourceProvenance: UsageQuotaProvenance.ACTIVE_RPC,
      now,
    })
    expect(zero.runsOutBeforeReset).toBe(false)
    expect(zero.etaLabel).toBe('Lasts to reset')
  })

  it('reports limit reached immediately at 100% or overage utilization', () => {
    const resetsAt = new Date(2030, 0, 8, 14, 0, 0).toISOString()
    const now = new Date(2030, 0, 8, 12, 0, 0)

    const full = computeUsagePace({
      utilization: 1,
      windowDurationSecs: 5 * 3600,
      resetsAt,
      observedAt: now.toISOString(),
      now,
    })
    expect(full.runsOutBeforeReset).toBe(true)
    expect(full.exhaustionEtaMs).toBe(0)
    expect(full.etaLabel).toBe('Limit reached')
  })

  it('distinguishes workday vs continuous exhaustion risk heading into a weekend', () => {
    // 7-day window: Mon Jan 7 09:00 -> Mon Jan 14 09:00 EST.
    // On Friday 21:00 EST: 108 workday hours elapsed of 120 (90% workday pace),
    // while continuous elapsed is 108 / 168 = 64.29%.
    // At 80% utilization: workday mode predicts lasting to reset, continuous predicts running out.
    const resetsAt = new Date(2030, 0, 14, 9, 0, 0).toISOString()
    const now = new Date(2030, 0, 11, 21, 0, 0)

    const workday = computeUsagePace({
      utilization: 0.8,
      windowDurationSecs: 7 * 86400,
      resetsAt,
      observedAt: now.toISOString(),
      paceMode: 'workday',
      now,
    })
    const continuous = computeUsagePace({
      utilization: 0.8,
      windowDurationSecs: 7 * 86400,
      resetsAt,
      observedAt: now.toISOString(),
      paceMode: 'continuous',
      now,
    })

    expect(workday.workdayPace).toBeCloseTo(0.9, 6)
    expect(workday.runsOutBeforeReset).toBe(false)
    expect(workday.etaLabel).toBe('Lasts to reset')

    expect(continuous.continuousPace).toBeCloseTo(108 / 168, 6)
    expect(continuous.runsOutBeforeReset).toBe(true)
    expect(continuous.etaLabel).toMatch(/^Runs out in ~/)
  })

  it('returns null pace metrics when utilization or reset window is absent', () => {
    const metrics = computeUsagePace({
      utilization: undefined,
      windowDurationSecs: 0,
      now: Date.UTC(2030, 0, 8, 17, 0, 0),
    })

    expect(metrics.elapsedContinuous).toBeNull()
    expect(metrics.paceTick).toBeNull()
    expect(metrics.pacePercent).toBeNull()
    expect(metrics.paceDelta).toBeNull()
    expect(metrics.etaLabel).toBeNull()
    expect(metrics.runsOutBeforeReset).toBe(false)
  })
})

describe('isQuotaStale', () => {
  it('flags DISK_CACHE provenance as stale even when observed seconds ago', () => {
    const now = Date.UTC(2030, 0, 8, 17, 0, 0)
    const observedAt = new Date(now - 5_000).toISOString()
    const result = isQuotaStale(observedAt, UsageQuotaProvenance.DISK_CACHE, now)

    expect(result.isStale).toBe(true)
    expect(result.staleReason).toBe('disk_cache')
    expect(result.observedAgeMs).toBe(5_000)
  })

  it('flags snapshots older than 15 minutes as aged and keeps fresh ones non-stale', () => {
    const now = Date.UTC(2030, 0, 8, 17, 0, 0)
    const fresh = isQuotaStale(
      new Date(now - USAGE_QUOTA_STALE_MS).toISOString(),
      UsageQuotaProvenance.PASSIVE_STREAM,
      now,
    )
    expect(fresh.isStale).toBe(false)
    expect(fresh.staleReason).toBeNull()

    const aged = isQuotaStale(
      new Date(now - USAGE_QUOTA_STALE_MS - 1_000).toISOString(),
      UsageQuotaProvenance.PASSIVE_STREAM,
      now,
    )
    expect(aged.isStale).toBe(true)
    expect(aged.staleReason).toBe('aged')
    expect(aged.observedAgeMs).toBe(USAGE_QUOTA_STALE_MS + 1_000)
  })
})

describe('formatEtaDuration', () => {
  it('formats sub-minute, minute, hour, and day durations cleanly', () => {
    expect(formatEtaDuration(15_000)).toBe('<1m')
    expect(formatEtaDuration(34 * 60_000)).toBe('34m')
    expect(formatEtaDuration(112 * 60_000)).toBe('1h 52m')
    expect(formatEtaDuration(2 * 3600_000)).toBe('2h')
    expect(formatEtaDuration(52 * 3600_000)).toBe('2d 4h')
  })
})
