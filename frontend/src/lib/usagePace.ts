import type { UsagePaceMode } from '~/lib/browserPreferences'
import { UsageQuotaProvenance } from '~/generated/proto/leapmux/v1/usage_pb'

/** Quota snapshots older than 15 minutes are treated as stale in UI indicators. */
export const USAGE_QUOTA_STALE_MS = 15 * 60 * 1000

const MINUTE_MS = 60 * 1000
const HOUR_MS = 60 * MINUTE_MS
const DAY_MS = 24 * HOUR_MS

export interface UsagePaceInput {
  /** Current utilization ratio in `[0, 1]` (or `> 1` when in overage). Undefined means unknown. */
  utilization: number | undefined
  /** Rolling window duration in seconds (for example `18000` for 5h or `604800` for 7d). */
  windowDurationSecs: number
  /** RFC 3339 reset timestamp marking the end of the current window. */
  resetsAt?: string
  /** RFC 3339 timestamp when the snapshot was last observed. */
  observedAt?: string
  /** Snapshot provenance enum (used to flag `DISK_CACHE` snapshots as stale). */
  sourceProvenance?: UsageQuotaProvenance
  /** Pace mode: `'workday'` (Mon–Fri local calendar) or `'continuous'` (24/7). Defaults to `'workday'`. */
  paceMode?: UsagePaceMode
  /** Reference instant (`Date` or epoch ms). Defaults to `Date.now()`. */
  now?: Date | number
}

export interface UsageQuotaStaleness {
  /** True when `observedAt` is older than 15m or `sourceProvenance === DISK_CACHE`. */
  isStale: boolean
  /** Reason for staleness when `isStale` is true. */
  staleReason: 'disk_cache' | 'aged' | null
  /** Milliseconds elapsed since `observedAt` (clamped `>= 0`), or null when `observedAt` is absent/invalid. */
  observedAgeMs: number | null
}

export interface UsagePaceMetrics extends UsageQuotaStaleness {
  /** Elapsed share of the window in `[0, 1]` under continuous wall-clock time, or null. */
  elapsedContinuous: number | null
  /** Expected utilization share in `[0, 1]` under 24/7 continuous pace, or null. */
  continuousPace: number | null
  /** Expected utilization share in `[0, 1]` under Mon–Fri local-calendar workday pace, or null. */
  workdayPace: number | null
  /** Active pace tick in `[0, 1]` for the requested `paceMode`, or null. */
  paceTick: number | null
  /** Active pace tick as a percentage in `[0, 100]`, or null. */
  pacePercent: number | null
  /** Signed difference `utilization - paceTick` (positive = ahead of pace), or null. */
  paceDelta: number | null
  /** Estimated milliseconds until 100% exhaustion at current linear burn rate, or null. */
  exhaustionEtaMs: number | null
  /** True when linear projection predicts reaching 100% before `resetsAt`. */
  runsOutBeforeReset: boolean
  /** Human-readable projection label (`Runs out in ~34m`, `Lasts to reset`, `Limit reached`), or null. */
  etaLabel: string | null
  /** Remaining milliseconds until `resetsAt` (clamped `>= 0`), or null. */
  remainingMs: number | null
}

function toEpochMs(value: Date | number | undefined): number {
  if (value === undefined)
    return Date.now()
  return typeof value === 'number'
    ? value
    : value.getTime()
}

function parseIsoMs(iso: string | undefined): number | null {
  if (!iso)
    return null
  const ms = Date.parse(iso)
  return Number.isFinite(ms)
    ? ms
    : null
}

function clamp01(value: number): number {
  if (value <= 0)
    return 0
  if (value >= 1)
    return 1
  return value
}

/**
 * Counts local-calendar workday (Mon–Fri) wall-clock milliseconds within
 * `[startMs, endMs)`. Steps from local midnight to local midnight so DST
 * spring-forward (23h) and fall-back (25h) days measure exact elapsed time.
 */
export function workdayMsBetween(startMs: number, endMs: number): number {
  if (!Number.isFinite(startMs) || !Number.isFinite(endMs) || endMs <= startMs)
    return 0

  let total = 0
  let cursor = startMs
  const localDate = new Date(cursor)
  while (cursor < endMs) {
    localDate.setTime(cursor)
    const dayOfWeek = localDate.getDay()
    localDate.setHours(24, 0, 0, 0)
    const nextMidnight = localDate.getTime()
    // Guard against any non-advancing clock edge.
    const segmentEnd = Math.min(
      endMs,
      nextMidnight > cursor
        ? nextMidnight
        : cursor + HOUR_MS,
    )
    if (dayOfWeek >= 1 && dayOfWeek <= 5)
      total += segmentEnd - cursor
    cursor = segmentEnd
  }
  return total
}

/** Computes the continuous 24/7 elapsed ratio in `[0, 1]` for `[startMs, endMs]`. */
export function computeContinuousElapsedRatio(startMs: number, endMs: number, nowMs: number): number {
  if (!Number.isFinite(startMs) || !Number.isFinite(endMs) || endMs <= startMs)
    return 0
  return clamp01((nowMs - startMs) / (endMs - startMs))
}

/**
 * Computes the workday-aware (Mon–Fri local timezone) elapsed ratio in `[0, 1]`
 * for `[startMs, endMs]`. Falls back to continuous wall-clock ratio when the
 * entire window falls on a weekend (`totalWorkdayMs === 0`).
 */
export function computeWorkdayElapsedRatio(startMs: number, endMs: number, nowMs: number): number {
  if (!Number.isFinite(startMs) || !Number.isFinite(endMs) || endMs <= startMs)
    return 0
  const totalWorkdayMs = workdayMsBetween(startMs, endMs)
  if (totalWorkdayMs <= 0)
    return computeContinuousElapsedRatio(startMs, endMs, nowMs)
  if (nowMs <= startMs)
    return 0
  if (nowMs >= endMs)
    return 1
  const elapsedWorkdayMs = workdayMsBetween(startMs, nowMs)
  return clamp01(elapsedWorkdayMs / totalWorkdayMs)
}

/** Evaluates staleness for a quota snapshot (`DISK_CACHE` provenance or age > 15m). */
export function isQuotaStale(
  observedAt: string | undefined,
  sourceProvenance: UsageQuotaProvenance | undefined,
  now?: Date | number,
  staleThresholdMs = USAGE_QUOTA_STALE_MS,
): UsageQuotaStaleness {
  const nowMs = toEpochMs(now)
  const observedMs = parseIsoMs(observedAt)
  const observedAgeMs = observedMs !== null
    ? Math.max(0, nowMs - observedMs)
    : null

  if (sourceProvenance === UsageQuotaProvenance.DISK_CACHE) {
    return {
      isStale: true,
      staleReason: 'disk_cache',
      observedAgeMs,
    }
  }
  if (observedAgeMs !== null && observedAgeMs > staleThresholdMs) {
    return {
      isStale: true,
      staleReason: 'aged',
      observedAgeMs,
    }
  }
  return {
    isStale: false,
    staleReason: null,
    observedAgeMs,
  }
}

/** Formats a positive duration in ms concisely for ETA labels (`<1m`, `34m`, `1h 52m`, `2d 4h`). */
export function formatEtaDuration(durationMs: number): string {
  const clamped = Math.max(0, durationMs)
  const totalMinutes = Math.round(clamped / MINUTE_MS)
  if (totalMinutes < 1)
    return '<1m'
  if (totalMinutes < 60)
    return `${totalMinutes}m`
  if (clamped < DAY_MS) {
    const hours = Math.floor(totalMinutes / 60)
    const minutes = totalMinutes % 60
    return minutes > 0
      ? `${hours}h ${minutes}m`
      : `${hours}h`
  }
  const totalHours = Math.round(clamped / HOUR_MS)
  const days = Math.floor(totalHours / 24)
  const hours = totalHours % 24
  return hours > 0
    ? `${days}d ${hours}h`
    : `${days}d`
}

/**
 * Computes elapsed window share, continuous and workday-aware pace ticks,
 * linear exhaustion ETA, and staleness flags for one rolling quota snapshot.
 */
export function computeUsagePace(input: UsagePaceInput): UsagePaceMetrics {
  const nowMs = toEpochMs(input.now)
  const paceMode: UsagePaceMode = input.paceMode ?? 'workday'
  const staleness = isQuotaStale(input.observedAt, input.sourceProvenance, nowMs)

  const resetsAtMs = parseIsoMs(input.resetsAt)
  const windowDurationMs = Number.isFinite(input.windowDurationSecs) && input.windowDurationSecs > 0
    ? input.windowDurationSecs * 1000
    : 0
  const hasValidWindow = resetsAtMs !== null && windowDurationMs > 0
  const startMs = hasValidWindow
    ? resetsAtMs - windowDurationMs
    : null
  const remainingMs = resetsAtMs !== null
    ? Math.max(0, resetsAtMs - nowMs)
    : null

  const elapsedContinuous = hasValidWindow && startMs !== null
    ? computeContinuousElapsedRatio(startMs, resetsAtMs, nowMs)
    : null
  const continuousPace = elapsedContinuous

  let totalWorkdayMs = 0
  let elapsedWorkdayMs = 0
  let workdayPace: number | null = null
  if (hasValidWindow && startMs !== null) {
    totalWorkdayMs = workdayMsBetween(startMs, resetsAtMs)
    if (totalWorkdayMs <= 0) {
      workdayPace = elapsedContinuous
    }
    else if (nowMs <= startMs) {
      elapsedWorkdayMs = 0
      workdayPace = 0
    }
    else if (nowMs >= resetsAtMs) {
      elapsedWorkdayMs = totalWorkdayMs
      workdayPace = 1
    }
    else {
      elapsedWorkdayMs = workdayMsBetween(startMs, nowMs)
      workdayPace = clamp01(elapsedWorkdayMs / totalWorkdayMs)
    }
  }
  const paceTick = paceMode === 'workday'
    ? workdayPace
    : continuousPace
  const pacePercent = paceTick !== null
    ? paceTick * 100
    : null

  const util = typeof input.utilization === 'number' && Number.isFinite(input.utilization)
    ? input.utilization
    : undefined
  const paceDelta = util !== undefined && paceTick !== null
    ? util - paceTick
    : null

  let exhaustionEtaMs: number | null = null
  let runsOutBeforeReset = false
  let etaLabel: string | null = null

  if (util !== undefined) {
    if (util >= 1) {
      exhaustionEtaMs = 0
      runsOutBeforeReset = true
      etaLabel = 'Limit reached'
    }
    else if (util <= 0) {
      if (remainingMs !== null && remainingMs > 0)
        etaLabel = 'Lasts to reset'
    }
    else if (hasValidWindow && startMs !== null && remainingMs !== null && remainingMs > 0) {
      const useWorkday = paceMode === 'workday' && totalWorkdayMs > 0
      const effectiveElapsedMs = useWorkday
        ? elapsedWorkdayMs
        : Math.max(0, Math.min(nowMs, resetsAtMs) - startMs)
      const effectiveRemainingMs = useWorkday
        ? Math.max(0, totalWorkdayMs - effectiveElapsedMs)
        : remainingMs

      if (effectiveElapsedMs > 0 && effectiveRemainingMs > 0) {
        const projectedRemainingToFullMs = Math.round(effectiveElapsedMs * ((1 - util) / util))
        if (projectedRemainingToFullMs < effectiveRemainingMs) {
          exhaustionEtaMs = projectedRemainingToFullMs
          runsOutBeforeReset = true
          etaLabel = `Runs out in ~${formatEtaDuration(projectedRemainingToFullMs)}`
        }
        else {
          etaLabel = 'Lasts to reset'
        }
      }
    }
  }

  return {
    ...staleness,
    elapsedContinuous,
    continuousPace,
    workdayPace,
    paceTick,
    pacePercent,
    paceDelta,
    exhaustionEtaMs,
    runsOutBeforeReset,
    etaLabel,
    remainingMs,
  }
}
