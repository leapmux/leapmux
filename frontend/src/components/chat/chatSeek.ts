import type { ScrollContext } from './useChatScroll'
import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import type { SavedViewportScroll, ScrollAnchor } from '~/stores/chatTypes'
import { batch } from 'solid-js'
import { firstMessageSeq, lastMessageSeq } from '~/stores/chatMessageOrder'
import { ROW_ALIGN_OFFSET_PX } from './chatLayoutShift'

// ---------------------------------------------------------------------------
// Scroll-rail seek (jumpToSeq / previewScrollTo)
//
// The seek machine a scroll-rail dot click / track click / thumb release drives: an
// in-window aligned landing, or a fetch-around-seq window swap then land. Extracted from
// useChatScroll so the landing logic has a named home + a test seam
// (useChatScroll.seek.test.ts), mirroring the sibling rail/scroll units. The fetch of a
// seek outside the window is the pending history jump of the hook (see
// ScrollContext.beginHistoryJump): a later command, or an input by which the reader takes
// control, aborts it. Reads the scroll primitives through the shared ScrollContext plus an
// `extras` bag for its other deps.
//
// The row of a seek can be staged: loaded, and not measured yet (see chatRowAdmission). So
// the landing asks the hook for the place of the row (ScrollContext.requestPlace), and the
// view moves once, when the row and the rows of its view are measured.
// ---------------------------------------------------------------------------

export type SeekLanding = 'nearest' | 'at-or-after' | 'exact'
export type SeekOutcome = 'moved' | 'unchanged' | 'failed'

export interface ChatSeek {
  /**
   * Seek to a message seq: an in-window aligned landing, or a fetch-around-seq window swap
   * then land. `alignOffsetPx` defaults to {@link ROW_ALIGN_OFFSET_PX}. Resolves to `'moved'`
   * when the landing changed `scrollTop`, `'unchanged'` when placement ran at the current
   * `scrollTop`, or `'failed'` when no placement ran (detached/hidden, no row, aborted, or
   * fetch failed).
   */
  jumpToSeq: (seq: bigint, alignOffsetPx?: number, landing?: SeekLanding, signal?: AbortSignal) => Promise<SeekOutcome>
  /** Place an exact source already fetched by the caller, without fetching a replacement. */
  jumpToLoadedMessage: (seq: bigint, messageId: string) => Promise<SeekOutcome>
  /**
   * Seek to a saved row anchor with its offset inside the row (and align offset 0).
   * Fetches the page around `anchor.seq` when the row is outside the loaded window.
   */
  jumpToAnchor: (anchor: { seq: bigint, offsetWithinRow: number }, signal?: AbortSignal) => Promise<SeekOutcome>
  /**
   * A placement for in-window rail thumb-drag live-scroll, at the content coordinate
   * `top`. A `top` at the content top (0) places the view at the top of the scroller,
   * above the inset of the spacer. An own write, like the landing, so the `scroll` event of
   * each placement reads as no move: it samples no speed and reports no momentum. The
   * scroll handler still tops up the buffer for the new position, as it does for every
   * event.
   */
  previewScrollTo: (top: number) => void
}

/**
 * The deps that only createChatSeek reads, beyond the shared {@link ScrollContext}: the
 * live message list, and the callbacks of the host that swap the window and save the
 * viewport.
 */
export interface ChatSeekExtras {
  /** Live loaded transcript messages. */
  messages: () => AgentChatMessage[]
  /**
   * Replace the window with a page centered on `seq` (the out-of-window seek). Resolves
   * `true` only when that page replaced the window (see PaginationCallbacks.onJumpToLatest).
   */
  onJumpToSeq: ((seq: bigint, signal?: AbortSignal) => Promise<boolean> | undefined) | undefined
  /** Hand a hidden-mid-jump target to the SavedViewportScroll restore path. */
  onSaveViewportScroll: ((state: SavedViewportScroll) => void) | undefined
}

export function createChatSeek(ctx: ScrollContext, extras: ChatSeekExtras): ChatSeek {
  // Shared order helpers supply the window sequences. The rail and the window use
  // the same values for the in-window seek decision.

  /**
   * Land the viewport on the loaded visible row nearest `seq`, its top ROW_ALIGN_OFFSET_PX
   * below the viewport top, once that row and the rows of its view are measured (see
   * ScrollContext.requestPlace). Instant, not animated. The resolved scroll coordinate counts the
   * inset of the spacer (see chatLayoutShift), so the row lands that far below the top of
   * the visible area. The first loaded row resolves to the top of the scroller (see
   * placementScrollTop), so a landing on it writes 0 and shows the inset above it. A list
   * shorter than the view cannot scroll, so a landing there writes 0. The layout shift
   * then holds the top edge of that row where it landed while the fresh rows around it
   * measure: the shift rule gives the top edge of a row whose top lies that far below the
   * viewport top (see rowCutAt), also when the viewport top lies inside the row above it.
   *
   * Resolves to a {@link SeekOutcome}:
   *
   * - `'moved'` when the landing changed `scrollTop` (a scroll event and metrics settle follow).
   * - `'unchanged'` when placement ran and the target was already at the current `scrollTop`.
   * - `'failed'` when no placement ran:
   *   - The container is detached or hidden.
   *   - No target row resolves.
   *   - The wait for the row ended without its placement (replaced, reader input, or row left).
   *   - Placement returned `null` (target row gone before write).
   *
   * The rail's drag-release hold uses `outcome === 'moved'` to know whether to wait for a metrics
   * settle or to clear immediately, so it never sticks when the landing scrolls nowhere.
   * The promise settles on every path, because that of requestPlace does.
   */
  const resolveLoadedRowId = (seq: bigint, landing: SeekLanding): string | undefined => {
    if (landing === 'exact')
      return ctx.loadedRows.exactId?.(seq)
    if (landing === 'at-or-after' && ctx.loadedRows.firstAtOrAfterId)
      return ctx.loadedRows.firstAtOrAfterId(seq) ?? ctx.loadedRows.nearestId(seq)
    return ctx.loadedRows.nearestId(seq)
  }

  const landOn = (
    seq: bigint,
    offsetWithinRow: number,
    alignOffsetPx: number,
    landing: SeekLanding,
    expectedId?: string,
    signal?: AbortSignal,
  ): Promise<SeekOutcome> => {
    if (signal?.aborted)
      return Promise.resolve('failed')
    if (!ctx.getVisibleEl())
      return Promise.resolve('failed')
    const id = resolveLoadedRowId(seq, landing)
    if (!id || (expectedId !== undefined && id !== expectedId))
      return Promise.resolve('failed')
    ctx.cancelScrollAnimation()
    // Resolve the row's top via the anchor resolver after the rebase of the placement, so
    // the resolved position holds under the shift that the write lands in.
    // scrollTopNearAnchor resolves the row itself first, and the nearest survivor by seq
    // when the id is not in the current offset map.
    const anchor: ScrollAnchor = { id, offsetWithinRow, seq }
    let placed: boolean | null = null
    return ctx.requestPlace({ kind: 'row', anchor }, () => {
      placed = ctx.placeAt(() => {
        if (landing === 'exact' && ctx.loadedRows.exactId?.(seq) !== id)
          return null
        const resolved = ctx.virt.scrollTopNearAnchor(anchor)
        return resolved == null
          ? null
          : resolved - alignOffsetPx
      })
    }, signal).then((shown): SeekOutcome => {
      if (signal?.aborted || !shown || placed === null)
        return 'failed'
      return placed
        ? 'moved'
        : 'unchanged'
    })
  }

  /**
   * Shared seek implementation for `jumpToSeq` and `jumpToAnchor`.
   * In-window: land on the row. Out-of-window: fetch a page centered on `seq`
   * (`onJumpToSeq`), then land once the window has swapped.
   */
  const seekTo = (
    seq: bigint,
    offsetWithinRow: number,
    alignOffsetPx: number,
    landing: SeekLanding,
    externalSignal?: AbortSignal,
  ): Promise<SeekOutcome> => {
    if (externalSignal?.aborted)
      return Promise.resolve('failed')
    const el = ctx.getEl()
    if (!el)
      return Promise.resolve('failed')
    ctx.beginScrollCommand()
    const msgs = extras.messages()
    const firstS = firstMessageSeq(msgs)
    const lastS = lastMessageSeq(msgs)
    // In-window: the seq sits within the loaded server span. Re-take control (clear the
    // filler pause and settle flags, same as forceScrollToBottom) and land.
    if (firstS !== undefined && lastS !== undefined && seq >= firstS && seq <= lastS) {
      return batch(() => {
        // This jump needs no fetch, but it still supersedes one already running: without the
        // abort, that page would land afterwards and swap the window out from under this
        // landing. The abort comes before the landing: it also ends the wait of an earlier
        // seek.
        ctx.abandonHistoryJump()
        ctx.retakeScrollControl()
        return landOn(seq, offsetWithinRow, alignOffsetPx, landing, undefined, externalSignal)
      })
    }
    // Out-of-window: swap the window to a page centered on the seq, then land. The
    // preamble re-takes control and ends the request for the tail before the fetch, so the
    // auto-scroll effect does not stick for the swap. A swap that makes the tail live under
    // a reader at the loaded bottom enters follow mode again (see the hasNewerMessages effect
    // of the hook), and the landing then replaces that place. The centered fetch handles the
    // tail case too (BEFORE seq+1 returns the latest page when seq >= maxSeq).
    let fetchSettled = false
    const { signal: jumpSignal, fetched } = batch(() => {
      ctx.cancelScrollAnimation()
      ctx.retakeScrollControl()
      ctx.leaveFollow()
      // Supersede any history jump already in flight -- abort its fetch, not just its
      // landing. The signal reaches the page fetch itself (onJumpToSeq passes it to the
      // paginator), so a seek that nobody wants any more ends its request instead of
      // completing and swapping the window.
      const nextSignal = ctx.beginHistoryJump()
      return {
        signal: nextSignal,
        fetched: extras.onJumpToSeq?.(seq, nextSignal),
      }
    })
    const onExternalAbort = () => {
      if (!fetchSettled && !jumpSignal.aborted)
        ctx.abandonHistoryJump()
    }
    externalSignal?.addEventListener('abort', onExternalAbort, { once: true })
    const detachExternalAbort = () => {
      fetchSettled = true
      externalSignal?.removeEventListener('abort', onExternalAbort)
    }
    // Each branch of the landing runs in one batch: it ends the pending jump of the hook
    // and asks for its place together (see ScrollContext.settleHistoryJump).
    return Promise.resolve(fetched)
      .then((applied): SeekOutcome | Promise<SeekOutcome> => batch(() => {
        detachExternalAbort()
        // Superseded by a newer jump, or abandoned by an input of the reader.
        if (!ctx.settleHistoryJump(jumpSignal) || externalSignal?.aborted)
          return 'failed'
        // Another history fetch of the store replaced this one, or no handler exists: the
        // window does not hold the page of this seek, so nothing lands on it.
        if (applied !== true)
          return 'failed'
        if (ctx.getVisibleEl()) {
          // Visible: the store already swapped the window, so the loaded rows hold the
          // page of the seek. The landing waits for the measure of its rows (see landOn).
          return landOn(seq, offsetWithinRow, alignOffsetPx, landing, undefined, externalSignal)
        }
        // Hidden mid-jump (tab switched away): hand the target to the SavedViewportScroll
        // restore path so the seek lands when the tab returns, instead of snapping to tail.
        // SavedViewportScroll has no field for an align offset, so restore lands by
        // offsetWithinRow alone.
        const id = resolveLoadedRowId(seq, landing)
        if (id) {
          extras.onSaveViewportScroll?.({
            anchor: { id, offsetWithinRow, seq },
            atBottom: false,
            hasMoreNewer: ctx.hasNewerMessages(),
          })
        }
        return 'failed'
      }))
      .catch((): SeekOutcome => batch(() => {
        detachExternalAbort()
        // An aborted seek checks nothing: the reader, or a later command, has the view.
        if (ctx.settleHistoryJump(jumpSignal) && !externalSignal?.aborted)
          ctx.checkPosition()
        return 'failed'
      }))
  }

  const jumpToSeq = (
    seq: bigint,
    alignOffsetPx = ROW_ALIGN_OFFSET_PX,
    landing: SeekLanding = 'nearest',
    signal?: AbortSignal,
  ): Promise<SeekOutcome> =>
    seekTo(seq, 0, alignOffsetPx, landing, signal)

  const jumpToLoadedMessage = (seq: bigint, messageId: string): Promise<SeekOutcome> =>
    batch(() => {
      if (ctx.loadedRows.exactId?.(seq) !== messageId)
        return Promise.resolve('failed')
      ctx.beginScrollCommand()
      ctx.abandonHistoryJump()
      ctx.retakeScrollControl()
      return landOn(seq, 0, ROW_ALIGN_OFFSET_PX, 'exact', messageId)
    })

  const jumpToAnchor = (
    anchor: { seq: bigint, offsetWithinRow: number },
    signal?: AbortSignal,
  ): Promise<SeekOutcome> =>
    seekTo(anchor.seq, anchor.offsetWithinRow, 0, 'nearest', signal)

  const previewScrollTo = (top: number) => {
    if (!ctx.getEl())
      return
    ctx.cancelScrollAnimation()
    // `top` is a content coordinate. The resolver converts it after the rebase of the
    // placement, which can leave a shift below one pixel in place. The ends of a scrub reach
    // the ends of the scroller: the content top goes to the top of the scroller while the
    // first row of the list is the first loaded row (see placementScrollTop), and the
    // browser clamps a target past the bottom.
    ctx.placeAt(() => ctx.virt.placementScrollTopOf(top))
  }

  return {
    jumpToSeq,
    jumpToLoadedMessage,
    jumpToAnchor,
    previewScrollTo,
  }
}
