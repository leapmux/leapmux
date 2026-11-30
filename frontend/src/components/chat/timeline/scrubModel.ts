import type { RailRange } from '../chatScrollRailGeometry'
import type { TimelineEntry } from './landmark'
import { lowerBoundBySeq, smallestIndexWhere } from '~/lib/binarySearch'
import { clamp } from '~/lib/clamp'
import { railYToSeq, seqSpan } from '../chatScrollRailGeometry'
import { railYOfSeq } from './railLayout'

export const LENS_REACH_PX = 10
export const LENS_NEIGHBOURS = 3
export const LENS_FINE_DISTANCE_PX = 64
export const LENS_FINE_HYSTERESIS_PX = 12
export const LENS_FINE_GAIN_MAX = 0.125
export const LENS_FINE_GAIN_MIN = 0.015625
export const LENS_FINE_TARGET_PX_PER_LANDMARK = 16

export type ScrubLevel = 0 | 1

export type ScrubTarget
  = | { kind: 'landmark', entry: TimelineEntry }
    | { kind: 'origin' }
    | { kind: 'position', seq: bigint }

export interface ScrubOrigin {
  /** The centre of the thumb at the press, in rail pixels. */
  px: number
  /** The sequence at the top of the view at the press. */
  seq: bigint
}

export interface ScrubCandidates {
  /** Level 0: entries of the reader lane and the attention lane. Level 1: every entry. */
  entries: readonly TimelineEntry[]
  /** Present for a track scrub only. */
  origin: ScrubOrigin | undefined
}

export interface LensRow {
  target: ScrubTarget
  /** The row that a release now would act on. */
  current: boolean
}

export interface ScrubGeometry {
  range: RailRange
  railHeightPx: number
  thumbHeightPx: number
}

/**
 * The stretch of the rail that holds the lens card. It is centred on the caret and reaches the
 * nearer rail edge, so its height is twice the distance from the caret to that edge.
 */
export interface CardLane {
  /** The top edge of the lane (rail px). */
  topPx: number
  /** The height of the lane (px). */
  heightPx: number
  /** The rail edge that the lane touches. A card taller than the lane keeps its own edge on it. */
  edge: 'top' | 'bottom'
}

/** The lane of the lens card for a caret at `dotTopPx` on a rail that is `railHeightPx` tall. */
export function cardLaneFor(dotTopPx: number, railHeightPx: number): CardLane {
  const railPx = Math.max(railHeightPx, 0)
  const centerPx = clamp(dotTopPx, 0, railPx)
  const reachPx = Math.min(centerPx, railPx - centerPx)
  return {
    topPx: centerPx - reachPx,
    heightPx: 2 * reachPx,
    edge: centerPx <= railPx / 2
      ? 'top'
      : 'bottom',
  }
}

/** Resolve the fine-stepping level from the previous level and horizontal distance from the rail left edge. */
export function scrubLevel(previous: ScrubLevel, distanceFromRailPx: number): ScrubLevel {
  if (previous === 0) {
    return distanceFromRailPx >= LENS_FINE_DISTANCE_PX
      ? 1
      : 0
  }
  return distanceFromRailPx < LENS_FINE_DISTANCE_PX - LENS_FINE_HYSTERESIS_PX
    ? 0
    : 1
}

function bigintAbs(n: bigint): bigint {
  return n < 0n
    ? -n
    : n
}

function validEntryLimits(entries: readonly TimelineEntry[], range: RailRange): { start: number, end: number } | null {
  if (seqSpan(range) === null || entries.length === 0)
    return null
  const start = lowerBoundBySeq(entries, range.minSeq)
  const end = lowerBoundBySeq(entries, range.maxSeq + 1n)
  if (start >= end)
    return null
  return { start, end }
}

/** Count the entries whose sequence lies within `range`. */
export function countValidEntries(entries: readonly TimelineEntry[], range: RailRange): number {
  const limits = validEntryLimits(entries, range)
  return limits === null
    ? 0
    : limits.end - limits.start
}

/**
 * Compute the level-1 fine-scrub gain so dense transcripts allocate roughly
 * {@link LENS_FINE_TARGET_PX_PER_LANDMARK} vertical pointer pixels per landmark,
 * clamped to `[LENS_FINE_GAIN_MIN, LENS_FINE_GAIN_MAX]`.
 */
export function fineScrubGain(candidateCount: number, travelPx: number): number {
  if (!Number.isFinite(candidateCount) || !Number.isFinite(travelPx) || candidateCount <= 1 || travelPx <= 0)
    return LENS_FINE_GAIN_MAX
  return clamp(
    (travelPx / candidateCount) / LENS_FINE_TARGET_PX_PER_LANDMARK,
    LENS_FINE_GAIN_MIN,
    LENS_FINE_GAIN_MAX,
  )
}

function targetSeq(target: ScrubTarget, candidates: ScrubCandidates, range: RailRange): bigint {
  if (target.kind === 'landmark')
    return target.entry.seq
  if (target.kind === 'origin')
    return candidates.origin?.seq ?? range.minSeq
  return target.seq
}

/**
 * Step one landmark forward (`1`) or backward (`-1`) from `target` within `range`.
 * Returns `null` when no candidate lies inside the range.
 */
export function stepScrubTarget(
  target: ScrubTarget,
  direction: -1 | 1,
  candidates: ScrubCandidates,
  range: RailRange,
): TimelineEntry | null {
  const limits = validEntryLimits(candidates.entries, range)
  if (limits === null)
    return null
  const { start, end } = limits
  const refSeq = targetSeq(target, candidates, range)
  const idx = direction === 1
    ? lowerBoundBySeq(candidates.entries, refSeq + 1n)
    : lowerBoundBySeq(candidates.entries, refSeq) - 1
  return candidates.entries[clamp(idx, start, end - 1)]!
}

function firstEntryIndexAtOrBelowY(
  entries: readonly TimelineEntry[],
  start: number,
  end: number,
  targetY: number,
  geometry: ScrubGeometry,
): number {
  const count = end - start
  const rel = smallestIndexWhere(count, (offset) => {
    const y = railYOfSeq(entries[start + offset]!.seq, geometry.range, geometry.railHeightPx, geometry.thumbHeightPx)
    return y !== null && y >= targetY
  }, count)
  return start + rel
}

/**
 * Resolve which target a release at `caretPx` commits.
 * Uses binary search over `candidates.entries` so nothing is allocated for candidates outside reach.
 */
export function resolveScrubTarget(
  caretPx: number,
  candidates: ScrubCandidates,
  geometry: ScrubGeometry,
): ScrubTarget {
  const caretSeq = railYToSeq(caretPx, geometry.railHeightPx, geometry.thumbHeightPx, geometry.range)
  const originDist = candidates.origin !== undefined
    ? Math.abs(candidates.origin.px - caretPx)
    : Number.POSITIVE_INFINITY

  let bestEntry: TimelineEntry | undefined
  let bestDist = Number.POSITIVE_INFINITY
  let bestSeqDist = 0n

  const limits = validEntryLimits(candidates.entries, geometry.range)
  if (limits !== null && caretSeq !== null) {
    const { start, end } = limits
    const minY = caretPx - LENS_REACH_PX
    const maxY = caretPx + LENS_REACH_PX

    const firstIdx = firstEntryIndexAtOrBelowY(candidates.entries, start, end, minY, geometry)

    for (let i = firstIdx; i < end; i++) {
      const entry = candidates.entries[i]!
      const y = railYOfSeq(entry.seq, geometry.range, geometry.railHeightPx, geometry.thumbHeightPx)
      if (y === null)
        continue
      if (y > maxY)
        break
      const dist = Math.abs(y - caretPx)
      if (dist > LENS_REACH_PX)
        continue
      const seqDist = bigintAbs(entry.seq - caretSeq)
      if (
        bestEntry === undefined
        || dist < bestDist
        || (dist === bestDist && seqDist < bestSeqDist)
      ) {
        bestEntry = entry
        bestDist = dist
        bestSeqDist = seqDist
      }
    }
  }

  if (originDist <= LENS_REACH_PX && originDist <= bestDist)
    return { kind: 'origin' }
  if (bestEntry !== undefined)
    return { kind: 'landmark', entry: bestEntry }
  return { kind: 'position', seq: caretSeq ?? geometry.range.minSeq }
}

interface PositionedRow {
  y: number
  seq: bigint
  row: LensRow
}

function insertOrdered(list: PositionedRow[], item: PositionedRow): void {
  let idx = list.length
  while (idx > 0) {
    const prev = list[idx - 1]!
    if (prev.y < item.y || (prev.y === item.y && prev.seq <= item.seq))
      break
    idx--
  }
  list.splice(idx, 0, item)
}

/**
 * Build the rows of the lens around `caretPx`: up to {@link LENS_NEIGHBOURS} candidates above
 * and below the centre, ordered by rail y (then sequence), with `target` marked `current: true`.
 */
export function lensRows(
  target: ScrubTarget,
  caretPx: number,
  candidates: ScrubCandidates,
  geometry: ScrubGeometry,
): LensRow[] {
  const limits = validEntryLimits(candidates.entries, geometry.range)
  const above: PositionedRow[] = []
  const below: PositionedRow[] = []

  const yOf = (entry: TimelineEntry): number =>
    railYOfSeq(entry.seq, geometry.range, geometry.railHeightPx, geometry.thumbHeightPx) ?? caretPx

  const centerY = target.kind === 'landmark'
    ? yOf(target.entry)
    : target.kind === 'origin'
      ? (candidates.origin?.px ?? caretPx)
      : caretPx
  const centerSeq = targetSeq(target, candidates, geometry.range)
  const center: PositionedRow = {
    y: centerY,
    seq: centerSeq,
    row: { target, current: true },
  }

  if (limits !== null) {
    const { start, end } = limits
    let splitBefore: number
    let splitAfter: number
    if (target.kind === 'landmark') {
      const idx = lowerBoundBySeq(candidates.entries, target.entry.seq)
      splitBefore = Math.min(idx, end)
      splitAfter = idx < end && candidates.entries[idx]!.seq === target.entry.seq
        ? idx + 1
        : splitBefore
    }
    else {
      splitBefore = firstEntryIndexAtOrBelowY(candidates.entries, start, end, centerY, geometry)
      splitAfter = splitBefore
    }

    for (let i = Math.max(start, splitBefore - LENS_NEIGHBOURS); i < splitBefore; i++) {
      const entry = candidates.entries[i]!
      above.push({
        y: yOf(entry),
        seq: entry.seq,
        row: {
          target: { kind: 'landmark', entry },
          current: false,
        },
      })
    }
    for (let i = splitAfter; i < Math.min(end, splitAfter + LENS_NEIGHBOURS); i++) {
      const entry = candidates.entries[i]!
      below.push({
        y: yOf(entry),
        seq: entry.seq,
        row: {
          target: { kind: 'landmark', entry },
          current: false,
        },
      })
    }
  }

  if (target.kind !== 'origin' && candidates.origin !== undefined) {
    const originItem: PositionedRow = {
      y: candidates.origin.px,
      seq: candidates.origin.seq,
      row: {
        target: { kind: 'origin' },
        current: false,
      },
    }
    if (candidates.origin.px < centerY || (candidates.origin.px === centerY && candidates.origin.seq < centerSeq)) {
      insertOrdered(above, originItem)
      if (above.length > LENS_NEIGHBOURS)
        above.shift()
    }
    else {
      insertOrdered(below, originItem)
      if (below.length > LENS_NEIGHBOURS)
        below.pop()
    }
  }

  return [
    ...above.map(p => p.row),
    center.row,
    ...below.map(p => p.row),
  ]
}
