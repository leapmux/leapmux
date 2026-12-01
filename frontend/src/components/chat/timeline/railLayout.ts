import type { RailRange } from '../chatScrollRailGeometry'
import type { LandmarkRole, TimelineEntry } from './landmark'
import { clamp } from '~/lib/clamp'
import { centerAxisY, safeSeqDeltaNumber, seqSpan } from '../chatScrollRailGeometry'
import { LANDMARK_LANES, LANDMARK_PRIORITY } from './landmark'
import { sameLocalDay } from './landmarkTime'
import { RAIL_DENSITY_PITCH_PX, RAIL_MARK_PITCH_PX } from './railDimensions'

export const RAIL_DAY_TICK_MIN_GAP_PX = 16

export interface RailMark {
  lane: 'reader' | 'attention'
  /** A multiple of {@link RAIL_MARK_PITCH_PX}. */
  topPx: number
  /** The role of the highest priority in the mark. */
  role: LandmarkRole
  count: number
  firstSeq: bigint
}

export interface RailDensityCell {
  topPx: number
  level: 1 | 2 | 3
  hasError: boolean
}

export interface RailLayout {
  /** Ascending by `topPx` inside each lane. */
  marks: readonly RailMark[]
  density: readonly RailDensityCell[]
  dayTicksPx: readonly number[]
}

export const EMPTY_LAYOUT: RailLayout = {
  marks: [],
  density: [],
  dayTicksPx: [],
}

function seqFractionForSpan(seq: bigint, minSeq: bigint, span: number): number | null {
  const offset = seq >= minSeq
    ? safeSeqDeltaNumber(seq - minSeq)
    : null
  if (offset === null)
    return null
  return clamp((offset + 0.5) / span, 0, 1)
}

/**
 * The rail fraction [0, 1] for `seq` (centred on its band), or null when `seqSpan` refuses
 * the range or `seq` lies below `range.minSeq`.
 */
export function seqFraction(seq: bigint, range: RailRange): number | null {
  const metrics = seqSpan(range)
  if (metrics === null)
    return null
  return seqFractionForSpan(seq, range.minSeq, metrics.span)
}

/**
 * The y coordinate of `seq` on the centre axis of the rail, in rail pixels.
 * Null when {@link seqFraction} returns null.
 */
export function railYOfSeq(
  seq: bigint,
  range: RailRange,
  railHeightPx: number,
  thumbHeightPx: number,
): number | null {
  const frac = seqFraction(seq, range)
  if (frac === null)
    return null
  return centerAxisY(frac, railHeightPx, thumbHeightPx)
}

function pitchCell(y: number, pitchPx: number, railHeightPx: number): number {
  const maxCell = Math.floor(Math.max(railHeightPx - 1, 0) / pitchPx) * pitchPx
  return Math.min(Math.floor(Math.max(y, 0) / pitchPx) * pitchPx, maxCell)
}

function densityLevel(count: number): 1 | 2 | 3 {
  if (count <= 1)
    return 1
  if (count <= 3)
    return 2
  return 3
}

/** Lay out the marks, ambient density cells, and day ticks of the scroll rail. */
export function layoutRail(
  entries: readonly TimelineEntry[],
  range: RailRange,
  railHeightPx: number,
  thumbHeightPx: number,
): RailLayout {
  if (railHeightPx <= 0 || entries.length === 0)
    return EMPTY_LAYOUT
  const metrics = seqSpan(range)
  if (metrics === null)
    return EMPTY_LAYOUT

  const readerMarks: RailMark[] = []
  const attentionMarks: RailMark[] = []
  const rawDensity: Array<{ topPx: number, count: number, hasError: boolean }> = []
  const dayTicksPx: number[] = []

  let lastDayMs = 0

  for (const entry of entries) {
    if (entry.seq < range.minSeq || entry.seq > range.maxSeq)
      continue
    const frac = seqFractionForSpan(entry.seq, range.minSeq, metrics.span)
    if (frac === null)
      continue
    const y = centerAxisY(frac, railHeightPx, thumbHeightPx)

    if (entry.atMs > 0) {
      if (lastDayMs === 0) {
        lastDayMs = entry.atMs
      }
      else if (!sameLocalDay(entry.atMs, lastDayMs)) {
        lastDayMs = entry.atMs
        const prevTick = dayTicksPx[dayTicksPx.length - 1]
        if (prevTick === undefined || y - prevTick >= RAIL_DAY_TICK_MIN_GAP_PX)
          dayTicksPx.push(y)
      }
    }

    const lane = LANDMARK_LANES[entry.role]
    if (lane === 'reader' || lane === 'attention') {
      const target = lane === 'reader'
        ? readerMarks
        : attentionMarks
      const topPx = pitchCell(y, RAIL_MARK_PITCH_PX, railHeightPx)
      const prev = target[target.length - 1]
      if (prev !== undefined && prev.topPx === topPx) {
        prev.count++
        if (LANDMARK_PRIORITY[entry.role] > LANDMARK_PRIORITY[prev.role])
          prev.role = entry.role
      }
      else {
        target.push({
          lane,
          topPx,
          role: entry.role,
          count: 1,
          firstSeq: entry.seq,
        })
      }
    }
    else {
      const topPx = pitchCell(y, RAIL_DENSITY_PITCH_PX, railHeightPx)
      const isCountedFailedRow = entry.role === 'failed-row' && entry.countsAsError
      const prev = rawDensity[rawDensity.length - 1]
      if (prev !== undefined && prev.topPx === topPx) {
        prev.count++
        if (isCountedFailedRow)
          prev.hasError = true
      }
      else {
        rawDensity.push({
          topPx,
          count: 1,
          hasError: isCountedFailedRow,
        })
      }
    }
  }

  const density: RailDensityCell[] = rawDensity.map(cell => ({
    topPx: cell.topPx,
    level: densityLevel(cell.count),
    hasError: cell.hasError,
  }))

  return {
    marks: [
      ...readerMarks,
      ...attentionMarks,
    ],
    density,
    dayTicksPx,
  }
}

/** Structural equality for {@link RailLayout}, used as a Solid memo comparator. */
export function railLayoutsEqual(a: RailLayout, b: RailLayout): boolean {
  if (a === b)
    return true
  if (
    a.marks.length !== b.marks.length
    || a.density.length !== b.density.length
    || a.dayTicksPx.length !== b.dayTicksPx.length
  ) {
    return false
  }
  for (let i = 0; i < a.marks.length; i++) {
    const am = a.marks[i]!
    const bm = b.marks[i]!
    if (
      am.lane !== bm.lane
      || am.topPx !== bm.topPx
      || am.role !== bm.role
      || am.count !== bm.count
      || am.firstSeq !== bm.firstSeq
    ) {
      return false
    }
  }
  for (let i = 0; i < a.density.length; i++) {
    const ad = a.density[i]!
    const bd = b.density[i]!
    if (ad.topPx !== bd.topPx || ad.level !== bd.level || ad.hasError !== bd.hasError)
      return false
  }
  for (let i = 0; i < a.dayTicksPx.length; i++) {
    if (a.dayTicksPx[i] !== b.dayTicksPx[i])
      return false
  }
  return true
}
