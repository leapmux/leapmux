import type { ScrollAnchor } from '~/stores/chatTypes'
import { clamp } from '~/lib/clamp'

// ---------------------------------------------------------------------------
// Scroll-anchor math
//
// The pure capture/resolve of a viewport's scroll position as a ROW ANCHOR (a row
// id + a fractional position into it), independent of the virtualizer's offset
// engine and ResizeObserver glue. Extracted from useChatVirtualizer so the
// proportional within-row resolve, the in-gap fraction, and the trimmed-row
// nearest-survivor recovery are unit-testable against a fake geometry -- mirroring
// the createRowMeasurer extraction. The virtualizer supplies an AnchorOffsetGeometry
// (its index/offset accessors over the current row list); these functions read no
// reactive state of their own.
// ---------------------------------------------------------------------------

/** The minimum a row must expose for the anchor math: id + (server) seq for ordering. */
export interface AnchorRow {
  id: string
  seq?: bigint
}

/** The offset-engine surface the anchor math reads, over the CURRENT row list. */
export interface AnchorOffsetGeometry {
  /** The rows in display order (for id/seq lookups + the nearest-survivor scan). */
  list: readonly AnchorRow[]
  /** Index of the row whose vertical span contains offset `y` (clamped to [0, n-1]). */
  indexAtOffset: (y: number) => number
  /** Index of the row with `id`, or -1 when it is not in the current list. */
  indexOfId: (id: string) => number
  /** Cumulative offset (top, px) of the row at `index`. */
  offsetOfIndex: (index: number) => number
  /** The height (px) of the row at `index` (excludes the gap). */
  heightOfIndex: (index: number) => number
  /** Inter-row gap (px) below the row at `index` (0 for the last row). */
  gapAfter: (index: number) => number
}

/**
 * The scroll anchor for a viewport whose top edge sits at the content coordinate
 * `contentTop`: the offset from the top of the first row, the coordinate of
 * `offsetOfIndex`. Under a layout shift a `scrollTop` is not one; the virtualizer
 * converts it first (contentTopOf). The anchor holds the row at that offset, the pixels
 * from the row's top to the viewport top (clamped to the row body), the row's height as
 * the proportional basis, and how far into the gap below the row the top sat (as a [0,1]
 * fraction). Null for an empty list.
 */
export function anchorAtOffset(geo: AnchorOffsetGeometry, contentTop: number): ScrollAnchor | null {
  const n = geo.list.length
  if (n === 0)
    return null
  let idx = geo.indexAtOffset(contentTop)
  // At a shared offset, prefer the first row. Zero-height rows can share
  // an offset with the next row. Anchoring to the first row keeps later growth
  // below the anchor, so that growth does not move the viewport.
  //
  // Keep the selected row when contentTop sits inside its body. A zero-height
  // row above it would lose that within-row offset during the round trip.
  const anchorOffset = geo.offsetOfIndex(idx)
  if (contentTop <= anchorOffset) {
    while (idx > 0 && geo.offsetOfIndex(idx - 1) === anchorOffset)
      idx--
  }
  // Floor at 0 for a transient NEGATIVE contentTop -- some browsers report a negative
  // scrollTop during elastic/rubber-band overscroll at the top, which indexAtOffset
  // floors to row 0, yielding a negative `within` that would store a negative offset and
  // restore above the top.
  const within = Math.max(0, contentTop - geo.offsetOfIndex(idx))
  // Clamp `within` to the row's height and record that
  // height as the basis. Clamping restricts the stored fraction (within / basisHeight)
  // to [0, 1], so scrollTopForAnchor's proportional resolve can never overshoot the
  // row body.
  const basisHeight = geo.heightOfIndex(idx)
  const offsetWithinRow = Math.min(within, basisHeight)
  // When contentTop landed PAST the row body, it sat in the inter-row gap below the
  // row. Record how far into the gap as a fraction so the restore can reproduce a
  // viewport parked mid-gap (instead of snapping to the row bottom), re-applied
  // against the CURRENT gap so it stays gap-size-independent. 0 within the body.
  const gap = geo.gapAfter(idx)
  const overflow = within - basisHeight
  const gapFraction = overflow > 0 && gap > 0
    ? Math.min(1, overflow / gap)
    : 0
  // `idx` came from indexAtOffset (clamped to [0, n-1]) and only walked back, and n > 0 above, so the row is present; `?? { id: '' }` is the type-level guard alone.
  const row: AnchorRow = geo.list[idx] ?? { id: '' }
  return {
    id: row.id,
    offsetWithinRow,
    basisHeight,
    gapFraction,
    ...(row.seq !== undefined
      ? { seq: row.seq }
      : {}),
  }
}

/**
 * The distance (px) from the top edge of the row of `anchor` to the place of the anchor
 * inside the row, for a row that is `rowHeight` tall now. `offsetWithinRow` is resolved
 * PROPORTIONALLY against the current height, so a height change between capture and
 * resolve scales the offset with the row. The in-gap fraction of the anchor is not part
 * of it.
 *
 * The row admission asks with the same function how much of the row lies above the
 * viewport top of a row target, so its fill rule and the placement agree.
 */
export function anchorOffsetInRow(anchor: Pick<ScrollAnchor, 'offsetWithinRow' | 'basisHeight'>, rowHeight: number): number {
  // The fraction stays in [0, 1] by anchorAt's clamp, so the scaled offset stays
  // inside the row. An anchor from old persistence carries no basisHeight; fall back to
  // absolute clamping against the current height.
  const within = anchor.basisHeight && anchor.basisHeight > 0
    ? anchor.offsetWithinRow * (rowHeight / anchor.basisHeight)
    : anchor.offsetWithinRow
  return clamp(within, 0, rowHeight)
}

/**
 * Resolve an anchor back to a content coordinate (the coordinate of `offsetOfIndex`, which
 * the virtualizer converts to a `scrollTop` under a layout shift), or null when its row id
 * is no longer in the list. offsetWithinRow is resolved PROPORTIONALLY against the row's
 * CURRENT height so a height change between capture and resolve scales the offset with
 * the row instead of truncating (yanking up) or overshooting it; the in-gap fraction is
 * re-added against the current gap.
 */
export function resolveAnchorScrollTop(geo: AnchorOffsetGeometry, anchor: ScrollAnchor): number | null {
  const idx = geo.indexOfId(anchor.id)
  if (idx < 0)
    return null
  const top = geo.offsetOfIndex(idx) + anchorOffsetInRow(anchor, geo.heightOfIndex(idx))
  // Re-add the in-gap fraction (the viewport top sat in the gap below the row at
  // capture), scaled to the CURRENT gap below the row so a gap-size change scales with
  // it. The within-body clamp lands `top` at the row bottom for such an anchor
  // (offsetWithinRow == basisHeight), so adding the gap offset places it back in the
  // gap. 0 / a now-absent gap (the row became the tail) cleanly falls back to the row
  // bottom. Absent on a pre-gapFraction anchor -> the prior pin-to-bottom.
  if (anchor.gapFraction)
    return top + anchor.gapFraction * geo.gapAfter(idx)
  return top
}

/**
 * Index of the row whose sequence is nearest `target`, or -1 when no row has a sequence.
 * This is the single home for the "nearest surviving row by sequence"
 * scan shared by the trim-restore recovery ({@link resolveNearestAnchorScrollTop}) and the
 * scroll rail's out-of-window seek landing (landOnSeq in chatSeek), so the two can't
 * drift on the skip rule or the tie-break (strict `<` keeps the first/oldest on a tie).
 * Linear over a list with a size limit; callers run it only on a rare restore/seek.
 */
export function nearestServerRowIndexBySeq(rows: readonly { seq?: bigint }[], target: bigint): number {
  let bestIdx = -1
  let bestDelta = 0n
  for (let i = 0; i < rows.length; i++) {
    // The loop limit keeps `i` in range; `?.` is the type-level guard alone (and `s == null` skips it either way).
    const s = rows[i]?.seq
    if (s == null)
      continue
    const delta = s > target
      ? s - target
      : target - s
    if (bestIdx < 0 || delta < bestDelta) {
      bestIdx = i
      bestDelta = delta
    }
  }
  return bestIdx
}

/**
 * Index of the first row whose sequence is at or after `target`, or -1 when none qualifies.
 * Used when landing on the first unread row after a return point across gaps or hidden rows.
 */
export function firstServerRowIndexAtOrAfterSeq(rows: readonly { seq?: bigint }[], target: bigint): number {
  for (let i = 0; i < rows.length; i++) {
    const s = rows[i]?.seq
    if (s != null && s >= target)
      return i
  }
  return -1
}

/**
 * Resolve an anchor to a content coordinate, as resolveAnchorScrollTop does, recovering
 * when its row was TRIMMED away (id gone) by landing on the NEAREST surviving row by seq.
 * Returns the exact resolveAnchorScrollTop when the row still resolves; otherwise, if the
 * anchor carries a seq and the list has a row, the offset of the surviving row whose
 * sequence is closest to the anchor.
 * Returns null when the row is gone and no sequence is available.
 */
export function resolveNearestAnchorScrollTop(geo: AnchorOffsetGeometry, anchor: ScrollAnchor): number | null {
  const exact = resolveAnchorScrollTop(geo, anchor)
  if (exact != null)
    return exact
  // A persisted anchor from an older client can lack a sequence.
  if (anchor.seq == null)
    return null
  // A trim/replacement drops a contiguous run, so the nearest survivor is normally the
  // list's oldest (anchor older) or newest (anchor newer) row; the general nearest also
  // handles a mid-list drop.
  const bestIdx = nearestServerRowIndexBySeq(geo.list, anchor.seq)
  return bestIdx < 0
    ? null
    : geo.offsetOfIndex(bestIdx)
}
