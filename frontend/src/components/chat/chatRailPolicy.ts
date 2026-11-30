import type { RailRange } from './chatScrollRailGeometry'
import { SCROLLBAR_OVERFLOW_TOLERANCE_PX } from './chatScrollGeometry'
import { seqSpan } from './chatScrollRailGeometry'

// ---------------------------------------------------------------------------
// Scroll-rail policy
//
// The rail ownership decisions layered on top of the pure coordinate math in
// chatScrollRailGeometry: which scrollbar owns the viewport and whether a seq-space
// thumb can be drawn. The dependency is one-way (policy -> geometry, never back).
// ---------------------------------------------------------------------------

/**
 * Whether the rail can render a seq-space thumb, over a PRECOMPUTED rowStartSeqs. The caller
 * memoizes rowStartSeqs (the scroll-owner resolution in ChatView) and reuses it here instead of
 * re-deriving the O(n) row-seq map on every evaluation -- so the owner decision stays O(1) on a
 * scroll frame or a streaming-height commit, which leave the item list (and thus rowStartSeqs)
 * unchanged. `rowSeqs === null` (no server anchor) is the only structural gate beyond the range
 * guards; single-seq (maxSeq === minSeq) still reports drawable here -- the "can't scrub a point"
 * rule is resolveScrollbarOwner's, not the geometry's (see its `maxSeq > minSeq` term).
 */
export function canRenderSeqRailThumb(rowSeqs: number[] | null, range: RailRange): boolean {
  if (range.maxSeq <= 0n)
    return false
  if (rowSeqs === null)
    return false
  // seqSpan folds in the inverted-range (maxSeq < minSeq) and unsafe-seq guards.
  return seqSpan(range) !== null
}

/**
 * Which scrollbar owns the viewport: the native one, the seq-space rail, or neither (content
 * fits). The SINGLE decision behind both the rail's self-hide (ChatScrollRail.hidden) and the
 * native-scrollbar hide (ChatView.hideNativeScrollbar). To make the "never zero or two
 * scrollbars" invariant STRUCTURAL rather than a coincidence, ChatView resolves this ONCE and
 * hands the rail its result (see ChatView.railOwner): a shared pure function is not enough if the
 * two consumers feed it inputs from two reactive sources -- notably viewport height, where the
 * native-hide once read the content-box height and the rail read its own padding-box
 * clientHeight, so a whole-history conversation overflowing by up to the container's vertical
 * padding could hide BOTH bars. Rules:
 *   - not loaded -> native (the rail isn't ready to take over).
 *   - whole history loaded AND content fits -> none (nothing to scroll; both hide).
 *   - the rail can scroll every pixel -> rail; otherwise -> native.
 * "The rail can scroll every pixel" requires a drawable thumb AND a whole-history seq span of
 * MORE than one seq: a single distinct seq (maxSeq === minSeq) collapses the thumb-drag to a
 * point, so a lone message taller than the viewport must keep the native scrollbar rather than
 * strand behind a frozen rail.
 *
 * TOUCH EXCEPTION. On `(pointer: coarse)` the native bar is suppressed on the chat list
 * UNCONDITIONALLY (see messageList in ChatView.css.ts), so a touch viewport that resolves to
 * 'native' here shows NEITHER bar. That is intentional: Chrome Android's ::-webkit-scrollbar
 * styling forces an always-painted classic 8px bar that eats layout width from a phone-width
 * text column, and a finger scrolls by direct manipulation with no thumb to grab. The invariant
 * this function enforces is therefore "never TWO scrollbars, and never zero on a FINE pointer".
 * The 'rail' / 'none' / 'native' resolution below is itself unchanged.
 */
export type ScrollbarOwner = 'native' | 'rail' | 'none'

export interface ScrollbarOwnerInputs {
  /** True once the landmarks RPC has seeded the rail (ChatTimelineData.loaded). */
  loaded: boolean
  /** Count of visible virtual rows; 0 = empty window (nothing to scroll, so neither bar shows). */
  itemCount: number
  /**
   * rowStartSeqs of the visible rows (null when the window holds no server row). Passed in
   * PRECOMPUTED -- the caller memoizes it on the item list -- so this O(1) resolution never
   * triggers the O(n) row-seq scan on a scroll frame or a streaming-height commit, both of which
   * leave the item list (and thus rowStartSeqs) unchanged.
   */
  rowSeqs: number[] | null
  /** The whole-history seq range the rail spans. */
  range: RailRange
  /** Whether older/newer messages remain unfetched beyond the loaded window. */
  hasMoreOlder: boolean
  hasMoreNewer: boolean
  /** Total virtual content height (px). */
  totalHeight: number
  /**
   * The viewport CONTENT-box height (px) -- the same coordinate space totalHeight is measured in,
   * NOT the padding-box `clientHeight`. Content overflows iff totalHeight > content-box (the
   * scroll container's vertical padding cancels out of `scrollHeight > clientHeight`), so feeding
   * clientHeight here would over-report the fit by that padding and hide the rail over overflowing
   * content. ChatView passes its ResizeObserver's contentRect.height (see viewportHeight).
   */
  viewportHeight: number
}

export function resolveScrollbarOwner(inp: ScrollbarOwnerInputs): ScrollbarOwner {
  if (!inp.loaded)
    return 'native'
  // No rows loaded: nothing to scroll, so neither scrollbar is needed. Structural (independent of a
  // possibly-unmeasured height) so an empty window never flickers a native bar over no content.
  if (inp.itemCount === 0)
    return 'none'
  const contentFits = inp.totalHeight <= inp.viewportHeight + SCROLLBAR_OVERFLOW_TOLERANCE_PX
  const railCanScroll = inp.range.maxSeq > inp.range.minSeq && canRenderSeqRailThumb(inp.rowSeqs, inp.range)
  if (railCanScroll) {
    // The rail scrubs the whole seq-space, so it owns scrolling whenever there is any -- it
    // self-hides only when the whole history is loaded AND fits (nothing to scroll anywhere).
    const wholeHistoryLoaded = !inp.hasMoreOlder && !inp.hasMoreNewer
    return wholeHistoryLoaded && contentFits
      ? 'none'
      : 'rail'
  }
  // The rail can't scrub (no server row, or a single-seq history): the native bar owns scrolling,
  // needed only when content actually overflows; otherwise nothing scrolls.
  return contentFits ? 'none' : 'native'
}
