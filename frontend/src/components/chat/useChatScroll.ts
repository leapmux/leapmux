import type { Accessor } from 'solid-js'
import type { AdmissionRequest, AdmissionTarget, AdmissionViewAnchor, RowAdmission } from './chatRowAdmission'
import type { AnchorRow } from './chatScrollAnchor'
import type { ChatScrollController } from './chatScrollPreserve'
import type { ScrollObservation } from './chatScrollSeenPosition'
import type { SeekLanding, SeekOutcome } from './chatSeek'
import type { UseChatVirtualizerResult, ViewportLead } from './useChatVirtualizer'
import type { AgentChatMessage, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import type { HistoryPagePurpose, LandingRefillPages, SavedViewportScroll, ScrollAnchor, ViewportHistoryIntent } from '~/stores/chatTypes'
import { batch, createEffect, createMemo, createRenderEffect, createSignal, on, onCleanup, onMount, untrack } from 'solid-js'
import { trailingDebounce } from '~/lib/debounce'
import { monotonicNow } from '~/lib/monotonicNow'
import { createRafCoalescer } from '~/lib/rafCoalesce'
import { shallowEqualArrays } from '~/lib/shallowEqual'
import { firstMessageSeq, lastMessageSeq } from '~/stores/chatMessageOrder'
import { messageIdOfRow } from './chatPendingRows'
import { createScrollBufferFiller } from './chatScrollBufferFiller'
import { cannotScroll, clampScrollTop, distFromBottom, EDGE_INTENT_TOLERANCE_PX, FOLLOW_TOLERANCE_PX, inferScrollDirection, maxScrollTopOf, readLogicalScrollTop, warnSlowScrollPhase } from './chatScrollGeometry'
import { createHmrSettleWindow } from './chatScrollHmrSettleWindow'
import { createScrollInput, innerScrollerTakes, isListScrollKey } from './chatScrollInput'
import { createScrollInputActivity } from './chatScrollInputActivity'
import { createChatPaginationPolicy } from './chatScrollPaginationPolicy'
import { registerChatScrollController } from './chatScrollPreserve'
import { createScrollRest } from './chatScrollRest'
import { createSeenScrollPosition, currentDelta, directDelta, isElastic, outsideBottomTolerance } from './chatScrollSeenPosition'
import { createStaleNativeScrollTranslator } from './chatScrollStaleNative'
import { createStickyBottom } from './chatScrollSticky'
import { createChatTailFollower } from './chatScrollTailFollower'
import { createScrollVelocity, VELOCITY_IDLE_MS } from './chatScrollVelocity'
import { createViewportRestore } from './chatScrollViewportRestore'
import { createChatSeek } from './chatSeek'

/** Saved/queried scroll position — anchored to a message, see SavedViewportScroll. */
export type ChatScrollState = SavedViewportScroll

/**
 * The geometry surface useChatScroll needs from the virtualizer. The scroll hook decides
 * the scroll position; the virtualizer owns the offset map and the layout shift that
 * keeps the content under the reader in place across a geometry change (see
 * chatLayoutShift). Declared as a `Pick` so it stays provably a subset of the
 * virtualizer's surface — a signature change there breaks here at compile time instead
 * of silently diverging. Every member is REQUIRED: the testkit supplies no-op defaults.
 */
export type ChatScrollVirtualizer = Pick<
  UseChatVirtualizerResult,
  'totalHeight' | 'updateViewport' | 'anchorAt' | 'scrollTopForAnchor' | 'scrollTopNearAnchor' | 'geometryVersion'
  | 'anchorAtContent' | 'contentTopForAnchor'
  | 'layoutShift' | 'rebase' | 'contentTopOf' | 'scrollTopOf' | 'placementScrollTopOf' | 'setFastScrollActive'
  | 'showsHeight' | 'notePlacement'
>

/**
 * What the scroll hook reads from the row admission (see chatRowAdmission): the staged
 * rows around the rows of the list, and the request for a target.
 */
export type ChatScrollAdmission = Pick<
  RowAdmission,
  'stagedOlder' | 'stagedNewer' | 'awaitingFirstView' | 'holdsTail' | 'request'
>

/**
 * The loaded visible rows: the rows of the loaded window that are not hidden, both the
 * admitted and the staged rows. The virtualizer holds only the admitted rows, so the hook
 * asks here for a row that a place can wait for.
 */
export interface ChatLoadedRows {
  /** Whether `id` is a loaded visible row. */
  has: (id: string) => boolean
  /** The id of the loaded visible row nearest `seq`, or `undefined` with no such row. */
  nearestId: (seq: bigint) => string | undefined
  /** The id of the first loaded visible row at or after `seq`, or `undefined` with no such row. */
  firstAtOrAfterId?: (seq: bigint) => string | undefined
  /** The id of the loaded visible row at the exact sequence. */
  exactId?: (seq: bigint) => string | undefined
  /** The first loaded visible row, with its seq when it has one, or `undefined` with no row. */
  first: () => AnchorRow | undefined
}

/**
 * The row place for `anchor` among the loaded visible rows `rows`: the anchor itself when
 * its row is loaded, else the loaded row nearest its seq with an offset of 0, else
 * `undefined`.
 */
export function placeForAnchor(rows: ChatLoadedRows, anchor: ScrollAnchor): AdmissionTarget | undefined {
  if (rows.has(anchor.id))
    return { kind: 'row', anchor }
  if (anchor.seq === undefined)
    return undefined
  const id = rows.nearestId(anchor.seq)
  return id === undefined
    ? undefined
    : {
        kind: 'row',
        anchor: { id, seq: anchor.seq, offsetWithinRow: 0 },
      }
}

/**
 * What the extracted helpers of useChatScroll share, as one value:
 *
 * - The scroll primitives: the element, the virtualizer, the own writes, and the rebase
 * - The reader place: `requestPlace`, `showWaitingPlace`, `placeForAnchor`, the request
 *   for the tail, and the pending history jump
 * - The reads of the row admission: `loadedRows`, `stagedNewer`, and `awaitingFirstView`
 * - The other hook actions that two or more helpers call
 *
 * The helpers are createStickyBottom, createChatTailFollower, createScrollInput,
 * createViewportRestore, and createChatSeek. The hook builds the context ONCE and passes
 * it to each helper. Each helper except createStickyBottom also takes an `extras` object
 * for the other deps that only it reads. stickToBottom and forceScrollToBottom are not
 * members: the hook builds them from this context, so a helper that calls them takes them
 * in its `extras` object.
 */
export interface ScrollContext {
  /** The list element while it is attached, shown or hidden. */
  getEl: () => HTMLDivElement | undefined
  /**
   * The list element while it is attached and shown, else undefined. A hidden pane
   * (`display: none`) reads clientHeight and scrollTop as 0, so a position read from it
   * means nothing, and a write to it does not move the view.
   */
  getVisibleEl: () => HTMLDivElement | undefined
  virt: ChatScrollVirtualizer
  /**
   * Follow mode: the reader place is the tail (a tail that waits does not count), the tail
   * is loaded and its jump has settled. Outside the bottom tolerance, an undelivered
   * upward move or a direct drag in either direction blocks automatic placement.
   * This protects the reader during a layout shift before the scroll event arrives.
   * A fresh command accepts earlier movement before requesting the tail.
   * With no shown list element, it is the request at the live tail.
   */
  isFollowing: () => boolean
  /**
   * Whether the reader's request for the live tail stands: the reader place is the tail,
   * or a tail that waits for its rows. It stays set while the newer pages are on their
   * way, so it can hold while isFollowing() is false.
   */
  followRequested: () => boolean
  /** Whether newer messages exist beyond the loaded window: the window is paged away from the live tail. */
  hasNewerMessages: () => boolean
  /**
   * Record the visible range without consuming movement. A content shrink or a
   * taller viewport can clamp the list. Record the clamp before more content
   * hides it from the delayed scroll event. Skip hidden or absent lists.
   */
  noteScrollRange: () => void
  /** True while a scroll animation is running. */
  isAnimating: () => boolean
  /**
   * Record the reader's request for the live tail: the reader place becomes the tail. It
   * keeps a tail that waits, and it ends a wait for a row or for the top.
   */
  followTail: () => void
  /**
   * End the reader's request for the live tail, and record the anchor of the view: the
   * reader place becomes the position. It changes nothing while a row or the top waits.
   */
  leaveFollow: () => void
  /**
   * The position check. It publishes the atBottom signal, enters follow mode at the bottom
   * of the live tail, and records the anchor of a reader who does not follow. It never ends
   * follow mode: it also runs after an own write, and an own write is no move of the
   * reader. Each own write runs it after the write, each step of the scroll animation
   * included. Does nothing for an absent or hidden element.
   *
   * While a place waits, it does not change the reader place: an empty list reads as "at
   * the bottom". It still records the anchor: that is the position that the view shows.
   * While loaded rows exist and none is in the list, it only publishes atBottom.
   */
  checkPosition: () => void
  /** Accept earlier motion once, when a navigation command starts. */
  beginScrollCommand: () => void
  /** Stop the running scroll animation, if one runs. */
  cancelScrollAnimation: () => void
  /**
   * End the pause of the buffer fill that a forced stop (a press, a touch, or a wheel event
   * that cancels momentum) or an HMR remount started. A jump, a landing, or a page is a
   * command of the reader, as a scroll is, but its `scroll` event is an own write, and only
   * a move of the reader ends the pause.
   */
  retakeScrollControl: () => void
  /** Remove the layout shift with no visible change (see LayoutShiftSurface.rebase). */
  rebase: () => void
  /**
   * Place the view: rebase (a `scrollTop` write when the shift is SCROLL_ROUNDING_MAX_PX
   * or more), then call `resolve` for the scroll coordinate, then write it and record the
   * write. A placement that writes is a command, so it ends the request for the tail,
   * except a tail that waits: the placement of that place writes after the place is shown.
   * Returns `null` when the element is absent or hidden (nothing is written) or when
   * `resolve` returned `null` (only the rebase wrote), and otherwise whether `scrollTop`
   * changed.
   */
  placeAt: (resolve: () => number | null) => boolean | null
  /**
   * Write `top` to `scrollTop`, and record the position after the write, so the `scroll`
   * event of the write reads as no move, whatever distance it moved. Every own write goes
   * through it, except the rebase and the translation of a stale native event, which record
   * their writes in their own way. The record also ends a held anchor (see releaseAnchorHold)
   * and runs the position check. With `refresh`, it then refreshes the rendered rows, also
   * inside a flush of the row measurer: the measurer observes a row that mounts during its
   * flush in the next frame (see RowMeasurer.attachRow). Does nothing for an absent or
   * hidden element.
   *
   * It does not clamp `top`. A write of `scrollHeight` relies on the browser, which clamps
   * it to the maximum position, and that maximum can be fractional.
   */
  writeOwnScrollTop: (top: number, opts: { refresh: boolean }) => void
  /**
   * Refresh the rendered rows after a resize. Record the position only when the
   * resize restores a hidden view or no movement awaits delivery.
   */
  recordPosition: () => void
  /**
   * Start a history jump: a command that replaces the loaded window with another page
   * (Home, End with newer pages, a seek outside the window). It aborts the pending jump
   * of any kind, and returns the signal of the new one, which the command passes to its
   * fetch. The hook owns one pending jump, so the latest command of the reader stops
   * each earlier fetch. It also drops the per-window state of the buffer filler: the page
   * of the jump replaces the message window.
   *
   * While the jump is pending, the first-view rule of the hook asks for no place: the page
   * of the jump replaces the rows, and its landing asks for the place.
   */
  beginHistoryJump: (externalSignal?: AbortSignal) => AbortSignal
  /**
   * The fetch of the history jump with `signal` ended: the jump is pending no more.
   * Returns whether its landing may run: `false` for a jump that a later command or an
   * input of the reader aborted.
   *
   * A landing calls it first, in one batch with the request for its place. The first-view
   * rule then sees the place of the landing, and not the moment between the two.
   */
  settleHistoryJump: (signal: AbortSignal) => boolean
  /**
   * Abort the pending history jump, so that its page cannot arrive and replace the
   * window, and its landing cannot move the view. Each input by which the reader takes
   * control calls it, and so does each command that starts no fetch of its own.
   *
   * Like beginHistoryJump, it also ends the request for the tail of a jump to the latest
   * page that did not settle: that request has no fetch left. Both also end a place that
   * waits, except while loaded rows exist and none is in the list (see readerTookControl).
   */
  abandonHistoryJump: () => void
  /**
   * Ask the view to show `place`: the entry of every command that goes to another place.
   * The rows of the place can be staged (loaded, and not measured yet), so the place waits
   * until the admission reports its target as reached. Then one effect of the hook runs
   * `show`, the placement that puts the view there. With no `show`, the hook uses the
   * placement of the kind: a stick to the bottom, the top of the scroller, or the anchor.
   *
   * For a call outside every Solid update (an event handler, a promise callback, a frame
   * callback), the effect runs before this call returns, so a place whose rows are in the
   * list is shown at once. For a call inside an update, it runs when the outermost update
   * completes, after the DOM bindings of the new rows.
   *
   * A request for the tail by a reader whose place is the tail already, over rows that
   * hold the live tail, waits for nothing: its placement runs at once. Only new messages
   * can be staged below such a reader, and follow mode shows each of them when it is
   * measured.
   *
   * Resolves `true` when the placement ran, and `false` when the wait ended without it:
   * another request replaced it, the reader took control, the row left the loaded rows,
   * the placement threw, or the hook was disposed. Never rejects.
   */
  requestPlace: (place: AdmissionTarget, show?: () => void, signal?: AbortSignal) => Promise<boolean>
  /**
   * Show the place that waits, when its target is reached and the list has a layout box:
   * `'shown'`. `'waiting'` for a place that still waits, and `'none'` with no place. The
   * flush of a pane that is shown again calls it, because the effect of the hook shows no
   * place while the pane counts as hidden.
   */
  showWaitingPlace: () => 'shown' | 'waiting' | 'none'
  /**
   * The row place for `anchor`: the anchor itself when its row is a loaded visible row,
   * else the loaded visible row nearest its seq with an offset of 0, else `undefined`.
   */
  placeForAnchor: (anchor: ScrollAnchor) => AdmissionTarget | undefined
  /**
   * Whether a place for a row or for the top waits for its rows. Only a command or an
   * input of the reader ends such a wait, so it is newer than every saved viewport.
   */
  positionPlaceWaits: () => boolean
  /** The loaded visible rows (see ChatLoadedRows). */
  loadedRows: ChatLoadedRows
  /**
   * Whether the last loaded row is not in the list: loaded rows wait below the rows of the
   * list, or no row is in the list (see RowAdmission.stagedNewer).
   */
  stagedNewer: () => boolean
  /** Whether loaded rows exist and none is in the list (see RowAdmission.awaitingFirstView). */
  awaitingFirstView: () => boolean
}

/**
 * True ONLY for the synchronous burst of component remounts Vite triggers right after an
 * HMR module swap -- the one case that opens the settle window of the buffer fill (see
 * createHmrSettleWindow). It stays here, because it marks the swap of this module. Vite runs
 * `dispose` on the OLD module instance before evaluating the NEW one, persisting a marker
 * across the swap via `import.meta.hot.data`; a cold page load / refresh evaluates this
 * module fresh with empty `data`, so this stays false and the cold-load pre-fetch runs
 * immediately (matching prod). That is the fix for the half-empty-on-refresh bug the old
 * blanket `import.meta.env.DEV` gate caused: it armed the settle on EVERY mount, and since
 * the timer that clears it is a non-reactive write that never re-kicks fill(), a
 * hidden-heavy newest page (its few visible rows fit the viewport, so nothing scrolls)
 * stayed stranded half-empty until a scroll or a new message. Cleared on the next
 * macrotask so a LATER mount (a newly-opened tab on the same module instance) isn't
 * mistaken for an HMR remount. `import.meta.hot` is undefined in prod (false there) and
 * never HMR-disposes under vitest (false in tests), so this is dev-server-only.
 */
let hmrRemount = !!import.meta.hot?.data?.remountFromHmr
if (import.meta.hot) {
  import.meta.hot.dispose((data) => {
    data.remountFromHmr = true
  })
  if (hmrRemount) {
    setTimeout(() => {
      hmrRemount = false
    }, 0)
  }
}
/**
 * Scroll speed (px/ms) at or above which a move of the reader starts a fast scroll:
 * rows that enter the window then mount as skeletons (see the virtualizer's
 * fastScrollActive), and no pivot element is recorded until the scroll position holds
 * for a frame (see createLayoutPivot). A fling fires events tens of px apart every ~16ms
 * (well above 1 px/ms); a deliberate scroll creeps a few px per event.
 */
const FAST_SCROLL_PX_PER_MS = 1
/**
 * Render-ahead look-ahead window (ms) for the fling overscan: the rendered slice is
 * extended in the scroll direction by `velocity * this`, covering the distance the
 * viewport travels between the compositor scrolling a frame and the next range
 * update. Sized to a few frames of lag (scroll events can coalesce under load) while
 * keeping the cap small enough that an extreme flick cannot mount dozens of rows in
 * one synchronous scroll commit. The same lead widens the margin of a rebase near the
 * reachable top (see needsRebaseDuringScroll).
 *
 * NO-SKIP INVARIANT -- a fast fling STALLS, it never SKIPS a message. Three
 * mechanisms together guarantee every message in a fling's path is shown:
 *  1. The scrollable area IS the rows of the list (the spacer is sized to the admitted
 *     rows, see chatRowAdmission), so the browser clamps scrollTop at the edge of the
 *     list -- a fling physically cannot scroll INTO rows that are not measured, or into
 *     not-yet-loaded history.
 *  2. The admission adds the staged rows of the loaded window as they are measured, and
 *     the buffer filler (createScrollBufferFiller) grows that loaded window ahead of the
 *     viewport as it nears an edge, so the edge keeps moving outward.
 *  3. This render-ahead paints the loaded rows the fling is ABOUT to reach, so the
 *     1-frame compositor lag can't flash an unrendered (blank) loaded row.
 * Net: a fling that outruns the FETCH buffer stalls at the loading edge until the
 * next page lands -- it cannot jump past unloaded or unrendered content. This is why
 * we do NOT cap the native scroll velocity: the loaded-window scroll bound already
 * turns any overrun into a stall, not a skip, and capping momentum would just make
 * fast scrolling feel broken. Tune the buffer (SCROLL_BUFFER_SCREENS) to make the
 * stall rarer, never a velocity clamp.
 */
const FLING_OVERSCAN_LOOKAHEAD_MS = 100
/**
 * Fling render-ahead cap, in SCREENS of the live pane (k x clientHeight), bounded by a
 * hard px ceiling. The cap was previously an ABSOLUTE px constant re-tuned against one
 * ~733px pane (4000 -> 1200 -> 1800): 4000px mounted 30+ rows in one viewport update
 * (30ms+ scroll commits); 1200px was too tight under coalesced momentum events (a
 * plausible blank-spacer gap when the compositor advanced farther before the next
 * main-thread range commit); 1800px -- about 2.5 screens there -- worked. But an
 * absolute value degrades toward ONE screen of coverage as panes get taller, re-entering
 * the blank-gap regime the raises were fixing. Deriving from clientHeight keeps the
 * SCREENS of forward coverage the tuning always reasoned in (2.5 reproduces the tuned
 * 1800px on the calibration pane); the hard ceiling bounds the row-mount burst a very
 * tall pane could otherwise request in a single commit.
 */
export const FLING_OVERSCAN_SCREENS = 2.5
export const FLING_OVERSCAN_HARD_CAP_PX = 3600
/** The fling render-ahead cap (px) for a pane of the given height. */
export function flingOverscanCapPx(clientHeight: number): number {
  return Math.min(FLING_OVERSCAN_SCREENS * clientHeight, FLING_OVERSCAN_HARD_CAP_PX)
}
/**
 * The render-ahead lead (px) of a scroll at `speed` (px/ms) in a pane of the given height:
 * the travel in FLING_OVERSCAN_LOOKAHEAD_MS, capped by flingOverscanCapPx.
 */
function renderAheadLeadPx(clientHeight: number, speed: number): number {
  return Math.min(flingOverscanCapPx(clientHeight), speed * FLING_OVERSCAN_LOOKAHEAD_MS)
}
/**
 * Screens of VISIBLE content the buffer filler keeps loaded beyond the viewport in
 * each direction (see createScrollBufferFiller). Big enough that a deliberate scroll
 * never reaches a short edge before the next page lands; the window's raw CEILING
 * (chat.store) bounds how many hidden rows this can pull in to reach it.
 */
const SCROLL_BUFFER_SCREENS = 3
/**
 * Frame budget for the animated scroll-to-bottom. The step halves the remaining
 * distance each frame, so a normal jump converges in well under this; the cap
 * only bites when the target keeps growing (active streaming), at which point we
 * hand off to sticky-bottom (~1s at 60fps) instead of chasing forever.
 */
const SCROLL_TO_BOTTOM_MAX_FRAMES = 60

/**
 * Rows the oldest-end trim must KEEP, counted from a given keep-from `anchor` (and its
 * resolved index `anchorIdx` in `msgs`, -1 when absent) down to the tail:
 *  - no anchor: 0, so the store applies the normal base cap. The sole production caller
 *    (the auto-scroll trim) never takes this path -- it derives a buffer-top anchor from
 *    the viewport position and maps an UNRESOLVABLE one to the whole window itself -- so
 *    this is just the neutral default for a null keep-from.
 *  - anchor set but UNRESOLVABLE in `msgs` (displaced / not present): the whole window,
 *    so no still-visible row is trimmed (the store clamps to the hard ceiling so memory
 *    stays bounded).
 *  - anchor resolvable: the rows from the anchor down to the tail.
 */
export function computeKeepNewest(msgs: AgentChatMessage[], anchor: ScrollAnchor | null, anchorIdx: number): number {
  if (!anchor)
    return 0
  if (anchorIdx < 0)
    return msgs.length
  return msgs.length - anchorIdx
}

/**
 * The oldest-end trim's keep-newest count, derived from the live buffer geometry so a
 * tail append can't reap content the buffer filler surfaced ABOVE the viewport.
 *
 * The trim must KEEP the viewport PLUS the older pre-fetch buffer the filler maintains
 * above it -- otherwise every tail append reaps the rows the filler just fetched (or the
 * hidden-page auto-advance just surfaced) and the filler refetches them: a trim/refetch
 * loop in a hidden-heavy stream. Hidden rows have zero height, so `viewportContentTop` (the
 * content above the viewport top, in content coordinates) measures the VISIBLE content
 * above the viewport top; the keep-from anchor sits one buffer (`bufferTargetPx`) above
 * it. The result is a SUPERSET of the viewport span -- it can only keep MORE rows, never
 * reaping a visible one -- and the store clamps it to [base, ceiling], so a NORMAL
 * followed tail still trims to the lean base while a hidden-heavy window holds what the
 * filler surfaced up to the ceiling.
 *
 * Pure given its inputs: the caller passes live DOM reads and an (untracked) anchor
 * resolver, so the branch logic is unit-testable in isolation. `anchorAt(bufTop)`
 * returns the row at the content coordinate `bufTop`, or null when the offset map can't
 * locate it.
 */
export function computeBufferAwareKeepNewest(
  msgs: AgentChatMessage[],
  viewportContentTop: number,
  clientHeight: number,
  bufferTargetPx: number,
  anchorAt: (bufTop: number) => ScrollAnchor | null,
): number {
  // A pane with no layout box: the viewport and buffer can't be measured. Apply the lean
  // base cap (keepNewest 0); a later restore re-evaluates when the pane gets a layout box.
  if (clientHeight === 0)
    return 0
  const bufTop = viewportContentTop - bufferTargetPx
  // Less than a buffer of visible content sits above the viewport top (a hidden-heavy /
  // all-hidden window, or the viewport is near the top): keep the WHOLE window so the
  // trim never reaps content the filler surfaced. The store's base clamp still bounds a
  // small window; the ceiling bounds a grown one.
  if (bufTop <= 0)
    return msgs.length
  // A resolved buffer-top anchor delegates to computeKeepNewest (which itself keeps the
  // whole window if the row is no longer in msgs). An UNRESOLVABLE buffer top (anchorAt
  // returned null) keeps the whole window too -- never reap when we can't locate the
  // buffer's top edge.
  const bufTopAnchor = anchorAt(bufTop)
  if (bufTopAnchor === null)
    return msgs.length
  const bufferMessageId = messageIdOfRow(bufTopAnchor.id)
  return computeKeepNewest(msgs, bufTopAnchor, msgs.findIndex(message => message.id === bufferMessageId))
}

/**
 * The pagination action callbacks the host (TileRenderer -> ChatView) wires to the
 * store's windowing methods. Shared by `ChatViewProps` and `UseChatScrollOptions`
 * so the callback contract is declared once and can't drift between the two
 * layers. The boolean SIGNALS (hasOlder/hasNewer/fetching*) are deliberately NOT
 * shared: ChatView passes them as plain values while the hook takes accessors, so
 * their wrapper types genuinely differ.
 */
export interface PaginationCallbacks {
  /** Spend the remaining landing refill or clear the limit after reader input. */
  onSetLandingRefillPages?: (pages: LandingRefillPages | undefined) => void
  /** Called when the user scrolls near the top and older messages should be loaded. */
  onLoadOlderMessages?: (purpose?: HistoryPagePurpose) => void
  /** Called when the user scrolls near the bottom and newer messages should be loaded. */
  onLoadNewerMessages?: (purpose?: HistoryPagePurpose) => void
  /**
   * Fetch a latest landing. The background reconciler can finish a gap left after it.
   *
   * Each of the three jump callbacks takes the signal of the pending history jump of the
   * hook (see ScrollContext.beginHistoryJump): an abort abandons the fetch, so the page
   * must not arrive and replace the window under a reader who moved on. Each resolves
   * `true` only when its page replaced the window, and `false` when the signal aborted
   * or another history fetch of the store replaced the jump. A result of `undefined`
   * means that the host has no handler.
   */
  onJumpToLatest?: (signal?: AbortSignal) => Promise<boolean> | undefined
  /** Re-fetch the earliest page and snap to the first message (Home). */
  onJumpToOldest?: (signal?: AbortSignal) => Promise<boolean> | undefined
  /**
   * Replace the window with a page centered on `seq` (the scroll rail's out-of-window
   * seek). Resolves once the window swapped, so the hook can land on the row.
   */
  onJumpToSeq?: (seq: bigint, signal?: AbortSignal) => Promise<boolean> | undefined
  /**
   * Cap the in-memory window on a live-tail append. `minKeepNewest` is the count of
   * newest messages the trim must retain to leave a scrolled-up reader's viewport
   * intact (the anchored row down to the tail); 0 while following the bottom. The
   * store clamps it to [cap, ceiling] -- see trimOldestToViewport.
   */
  onTrimOldMessages?: (minKeepNewest: number) => void
}

export interface UseChatScrollOptions extends PaginationCallbacks {
  messages: Accessor<AgentChatMessage[]>
  landingRefillPages?: Accessor<LandingRefillPages | undefined>
  messageVersion?: Accessor<number | undefined>
  agentWorking?: Accessor<boolean | undefined>
  /**
   * Agent lifecycle status. Tracked in the auto-scroll signature so a
   * STARTING transition (e.g. /clear's "Restarting <Provider>…" banner
   * appearing below the message list) scrolls the new banner into view.
   * Without this, the banner is added below the visible viewport and the
   * user has to scroll manually to see it.
   */
  agentStatus?: Accessor<AgentStatus | undefined>
  hasOlderMessages?: Accessor<boolean | undefined>
  fetchingOlder?: Accessor<boolean | undefined>
  /** Whether newer messages exist beyond the in-memory window (windowed away from tail). */
  hasNewerMessages?: Accessor<boolean | undefined>
  /** Whether a forward fetch / jump-to-latest is in progress. */
  fetchingNewer?: Accessor<boolean | undefined>
  /** Whether the window is within a page of the raw ceiling (can't grow); see chatStore.atWindowCeiling / createScrollBufferFiller's atCeiling dep. */
  atWindowCeiling?: Accessor<boolean | undefined>
  /** Virtualizer geometry surface. Required for virtualized rendering. */
  virtualizer: ChatScrollVirtualizer
  /**
   * The row admission: which loaded rows are in the list of the virtualizer. Required:
   * a default would hide the invariant that the host always passes it.
   */
  admission: ChatScrollAdmission
  /** The loaded visible rows, admitted or staged. Required, as `admission`. */
  loadedRows: ChatLoadedRows
  savedViewportScroll?: Accessor<ChatScrollState | undefined>
  onClearSavedViewportScroll?: () => void
  /**
   * Called on unmount with the final viewport scroll state so the host can persist it
   * for the NEXT mount of the same agent -- a tile split/merge or workspace switch
   * recreates ChatView over a still-populated store, and the fresh instance restores
   * through savedViewportScroll (restoreOnMount for a visible remount, the RO
   * hidden->visible path otherwise). NOT called when the pane is unmeasurable at
   * cleanup (hidden pane, detached ref): an unmeasurable unmount carries no position,
   * and clobbering an existing save (e.g. from a tab switch-away) would lose one.
   */
  onSaveViewportScroll?: (state: ChatScrollState) => void
  /**
   * Called for passive movement such as momentum after a flick or a native scroll
   * from a wheel or key. Movement before a stationary press remains passive even
   * when the event arrives during the press. A direct drag, a browser clamp alone
   * and the echo of the hook's own write never trigger this callback.
   *
   * It exists because only this hook can tell a move of the reader from its own writes.
   * The scroll rail keeps itself lit on it, so a fling holds the rail for however long it
   * coasts.
   */
  onMomentumScroll?: () => void
  /**
   * Whether the owning chat tab is currently on screen (visible to the user).
   * Hidden panes keep `clientHeight > 0` under `visibility: hidden`, so
   * controlling streaming auto-scroll and layout reads on `tabActive` avoids
   * forcing layout on background streaming chats and flushes once synchronously
   * when the tab returns.
   */
  tabActive?: Accessor<boolean>
}

export interface UseChatScrollResult {
  /** Whether the view is at the bottom of the content, as of the last position check. */
  atBottom: Accessor<boolean>
  /** The current request to follow the live tail, including while its rows are pending. */
  followRequestedTracked: Accessor<boolean>
  readHistoryIntent: () => ViewportHistoryIntent | undefined
  /**
   * Follow mode: the reader place is the tail (a tail that waits does not count), the tail
   * is loaded, the jump settled and no pending input blocks follow mode
   * (see ScrollContext.isFollowing). ChatView passes it to
   * the virtualizer, whose layout shift holds the bottom of the content while it is true.
   *
   * It reads the reader place untracked, so an effect or a function that reads it gets no
   * dependency on the place. A memo reads isFollowingTracked instead.
   */
  isFollowing: () => boolean
  /**
   * isFollowing for a memo: it also reads the reader place and the pending history jump
   * tracked, so the memo runs again when follow mode starts or ends with no `scroll`
   * event. An effect that reads it runs for each change of the reader place, so an effect
   * reads isFollowing.
   */
  isFollowingTracked: Accessor<boolean>
  /**
   * True only while the view is stalled hard against the loaded TOP edge waiting on an
   * in-flight older fetch (a scroll outran the pre-fetch buffer). Drives the "Loading
   * older messages..." indicator -- it stays dark during background pre-fetches.
   */
  stalledOlder: Accessor<boolean>
  /**
   * True only while the view is stalled hard against the loaded BOTTOM edge waiting on
   * an in-flight newer fetch. Drives the "Loading newer messages…" indicator AND hides
   * the scroll-to-bottom button (the indicator takes the same bottom-center slot).
   */
  stalledNewer: Accessor<boolean>
  /**
   * True while the view is at the top edge of the list and loaded rows above it wait for
   * their measure. False while no row is in the list.
   */
  atStagedTopEdge: Accessor<boolean>
  /**
   * True while the view is at the bottom edge of the list, loaded rows below it wait for
   * their measure, and the reader is no follower. False while no row is in the list.
   */
  atStagedBottomEdge: Accessor<boolean>
  /**
   * What the view shows, for the row admission: the tail for a follower, else the row of
   * the last anchor that the hook recorded for the reader, else `undefined`. While a place
   * waits, that anchor holds the position that the view still shows. Not reactive.
   */
  viewAnchor: () => AdmissionViewAnchor | undefined
  attachListRef: (el: HTMLDivElement | undefined) => void
  /**
   * The floating scroll-to-bottom button's windowing-aware jump: forces a jump to
   * the latest page when windowed away from the live tail (the tail isn't loaded),
   * else an animated scroll. Owned here -- the hook holds the windowing state -- so
   * the view doesn't encode which primitive applies in which window state.
   */
  scrollToBottom: () => void
  /** Jump instantaneously to the live tail without animation; cancellable via `signal`. */
  jumpToTail: (signal?: AbortSignal) => Promise<SeekOutcome>
  /**
   * Seek to a message seq (a scroll-rail dot click, track click, or thumb release):
   * an in-window aligned landing, or a fetch-around-seq window swap then land. Resolves
   * to a {@link SeekOutcome} (`'moved'`, `'unchanged'`, or `'failed'`).
   */
  jumpToSeq: (seq: bigint, alignOffsetPx?: number, landing?: SeekLanding, signal?: AbortSignal) => Promise<SeekOutcome>
  jumpToLoadedMessage: (seq: bigint, messageId: string) => Promise<SeekOutcome>
  /**
   * Seek to a saved row anchor with its offset inside the row (and align offset 0).
   * Fetches the page around `anchor.seq` when the row is outside the loaded window.
   */
  jumpToAnchor: (anchor: { seq: bigint, offsetWithinRow: number }, signal?: AbortSignal) => Promise<SeekOutcome>
  /**
   * A placement for in-window rail thumb-drag live-scroll, at the content coordinate
   * `top`. A `top` at the content top (0) places the view at the top of the scroller,
   * above the inset of the spacer. An own write, so the `scroll` event of each placement
   * reads as no move: it samples no speed and reports no momentum. The scroll handler still
   * tops up the buffer for the new position, as it does for every event.
   */
  previewScrollTo: (top: number) => void
  /**
   * Take an input of the reader that the hook cannot see by itself, such as a rail gesture
   * that moved on. The reader takes control: the pending history jump of any kind is
   * aborted, so neither its page nor its landing can arrive afterwards (see
   * ScrollContext.abandonHistoryJump), and a place that waits ends. It changes nothing
   * while loaded rows exist and none is in the list.
   */
  takeReaderInput: () => void
  /**
   * Whether the pane counts as hidden: it has no layout box, or the flush of its show did
   * not decide yet where the view goes (see ViewportRestore.paneHidden). Reactive. ChatView
   * gives the row admission a view height of 0 meanwhile, so no target is reached before
   * that flush.
   */
  paneHidden: Accessor<boolean>
  /**
   * Re-stick to the bottom while follow mode applies and content below the viewport just
   * grew. For tail content that is NOT a virtualizer row -- the streaming-markdown block
   * and the thinking indicator, rendered as siblings of the virtual spacer -- whose growth
   * no ResizeObserver here observes (the virtualizer only measures rows, the scroll
   * container's content-box is fixed). ChatView calls this after that content renders.
   * Position-only and idempotent, so it is safe to call on every streaming frame. It
   * writes nothing while the browser moved the view up and the scroll handler did not see
   * that move yet: follow mode does not apply then (see ScrollContext.isFollowing).
   */
  restickIfAtBottom: () => void
  /** Observe the list synchronously after the submitted draft clears. */
  noteScrollRange: () => void
  /** Capture the current viewport scroll position for tab-switch restoration. */
  getScrollState: () => ChatScrollState | undefined
  /** Imperative scroll-to-bottom (e.g. when the user sends a message). */
  forceScrollToBottom: () => void
  /** Page-wise scroll for keyboard navigation. */
  pageScroll: (direction: -1 | 1) => void
  handlers: {
    onScroll: () => void
    onWheel: (event: WheelEvent) => void
    onKeyDown: (event: KeyboardEvent) => void
    onTouchStart: (event: TouchEvent) => void
    onTouchMove: (event: TouchEvent) => void
    onTouchEnd: (event: TouchEvent) => void
    onTouchCancel: (event: TouchEvent) => void
    onPointerDown: (event: PointerEvent) => void
    onPointerMove: (event: PointerEvent) => void
    onPointerUp: (event: PointerEvent) => void
    onPointerCancel: (event: PointerEvent) => void
  }
}

/** The wait for a place that the view does not show yet. */
interface PlaceWait {
  place: AdmissionTarget
  /** The placement that puts the view on the place. */
  show: () => void
  /** The request of the admission for the target of the place. */
  request: AdmissionRequest
  /** The reading position that a save records while the place waits. Absent for the tail. */
  anchor: ScrollAnchor | undefined
  /** Resolves the promise of `requestPlace`. */
  settle: (shown: boolean) => void
}

/**
 * What the reader asked the view to show, as one value:
 *
 * - `tail`: the reader requests the live tail. Follow mode applies while the tail is
 *   loaded and the jump to it settled (see ScrollContext.isFollowing).
 * - `position`: the view stays where the reader left it.
 * - `waiting`: the reader asked for a place that the view does not show yet: the tail,
 *   the top, or a row. The value holds the wait for that place.
 *
 * One value cannot hold a row that waits and a request for the tail at the same time, and
 * it cannot keep a request whose wait ended, so no rule has to keep two values in step.
 */
type ReaderPlace
  = | { kind: 'tail' }
    | { kind: 'position' }
    | { kind: 'waiting', wait: PlaceWait }

// One object for each of the two places with no wait, so a write of the place that the
// signal already holds notifies no effect.
const TAIL_PLACE: ReaderPlace = { kind: 'tail' }
const POSITION_PLACE: ReaderPlace = { kind: 'position' }

/** What the scroll controller of `chatScrollPreserve` restores after a heavy re-render. */
interface PreservedScroll {
  /**
   * Where the view was: the anchor of the row at the viewport top, or for a window with no
   * row, the scroll position. The restore resolves the anchor again, and writes the scroll
   * position back as it is.
   */
  position: { anchor: ScrollAnchor } | { emptyWindowTop: number }
  /** The count of the reader's moves at the snapshot. */
  moves: number
  /** The reader's request for the live tail at the snapshot. */
  requested: boolean
  /** The signal of the latest-page jump that was pending at the snapshot. */
  jump: AbortSignal | null
}

/**
 * Manages all scroll behavior for the chat message list: follow mode at the live tail,
 * auto-scroll on new content, the rebase of the layout shift that keeps the view in place
 * across a geometry change, viewport restoration on tab switch, and load-older on
 * overscroll for touch/wheel/keyboard.
 *
 * Each write records its position immediately. The tracker compares adjacent samples
 * to separate browser clamps from reader movement. A scroll event or the final
 * release delivers a pending drag once, even if a clamp changed the coordinates.
 *
 * Attaches via ref callbacks so the same refs feed event handlers, effects,
 * and the imperative `getScrollState`/`forceScrollToBottom`/`pageScroll`
 * methods exposed on the result.
 */
export function useChatScroll(opts: UseChatScrollOptions): UseChatScrollResult {
  let messageListRef: HTMLDivElement | undefined
  const virt = opts.virtualizer

  // Keep the host accessor behind a hook-owned memo. Solid cleans this memo before
  // owner cleanups. The unmount save reads the plain snapshot. Reading the host
  // accessor there can update a stale parent and re-enter disposal.
  let hasNewerMessagesSnapshot = false
  const hasNewerMessages = createMemo(() => {
    hasNewerMessagesSnapshot = !!opts.hasNewerMessages?.()
    return hasNewerMessagesSnapshot
  })

  // What the reader asked the view to show (see ReaderPlace). A mount on a window that is
  // paged away from the live tail requests no tail. The placement effect, the first-view
  // rule, and the tracked viewport accessors subscribe to the signal.
  // Imperative callers read it through `readerPlace`. Its two writers
  // are setReaderPlace and showWaitingPlace.
  const [readerPlaceSignal, writeReaderPlace] = createSignal<ReaderPlace>(untrack(hasNewerMessages)
    ? POSITION_PLACE
    : TAIL_PLACE)
  const readerPlace = (): ReaderPlace => untrack(readerPlaceSignal)
  const followRequestedTracked = (): boolean => {
    const place = readerPlaceSignal()
    return place.kind === 'tail' || (place.kind === 'waiting' && place.wait.place.kind === 'tail')
  }
  /** See ScrollContext.followRequested. */
  const followRequested = () => untrack(followRequestedTracked)
  // Whether loaded rows exist and none is in the list: no row shows a position then.
  const awaitingFirstView = (): boolean => untrack(opts.admission.awaitingFirstView)
  // The first-view effect maintains this for the unmount save. Cleanup must
  // not read an admission accessor whose owner has already been disposed.
  let awaitingFirstViewSnapshot = false
  // Set by the cleanup of the hook: a microtask that a write of the reader place queued
  // must do nothing after it.
  let disposed = false
  // Whether the view is at the bottom, as of the last position check, which is its one
  // writer. It starts as the request: a mount on a window that is paged away ran no
  // position check yet, and it is not at the bottom of the tail.
  const [atBottom, setAtBottom] = createSignal(followRequested())
  // A monotonic tick bumped whenever the viewport's geometry (or its availability)
  // changes WITHOUT a signal of its own: every scroll event (a position-only edge
  // clamp/unclamp), every own write, and the ref (un)attaching (messageListRef is a plain
  // ref, so a memo that reads it can't react to it). The stall memos (stalledOlder /
  // stalledNewer) read the DOM fresh; this tick is the dependency that triggers that
  // re-read.
  const [geomTick, setGeomTick] = createSignal(0)
  const bumpGeomTick = (): void => {
    setGeomTick(tick => tick + 1)
  }

  // The position that the scroll handler or an own write saw last (see
  // createSeenScrollPosition). An own write notes its position at once, so the `scroll`
  // event of the write reads as no move.
  const seen = createSeenScrollPosition()
  // Count each reader move delivered by a scroll event or the final release.
  // The controller of chatScrollPreserve compares it across a re-render to learn whether
  // the view moved.
  let moveCount = 0
  // The user's most recent scroll/keyboard intent. Drives pagination when the viewport
  // can't scroll (content fits, e.g. an all-hidden window page), the auto-advance through
  // hidden-only pages, and the stale-native translation after a large rebase.
  let lastScrollDir: 'older' | 'newer' = 'older'
  // The anchor of the reader's last position while follow mode does not apply. A resize
  // restores it after the pane was hidden (see createViewportRestore).
  let lastAnchor: ScrollAnchor | null = null
  // An anchor that a placement resolved while its row did not show its height yet (see
  // UseChatVirtualizerResult.showsHeight), until the first read of the row (see
  // releaseAnchorHold). A move of the reader ends the hold, also a move whose `scroll`
  // event did not arrive yet, and so does every other own write that places the view.
  let heldAnchor: ScrollAnchor | null = null
  let scrollAnimationId: number | null = null
  let savedScrollRecheckRaf = 0
  let autoScrollFirstSeq: bigint | undefined
  let autoScrollLastSeq: bigint | undefined
  let lastAutoScrollSig: unknown[] = []
  let lastTrimMessageCount: number | undefined
  let resizeObserver: ResizeObserver | undefined
  // The scroll-buffer filler's fill() and rearm(), assigned where the unit is created
  // (after the auto-scroll effect -- see the wiring comment at the creation site). A no-op
  // until wired, so an early scroll event is simply ignored.
  let fillScrollBuffer: () => void = () => {}
  let rearmScrollBufferFiller: () => void = () => {}
  // The buffer filler's resumeAfterWait(), assigned with the two above.
  let resumeFillAfterWait: () => void = () => {}
  // stickToBottom of createStickyBottom, assigned where that unit is created. The
  // placement of a tail that waits reads it, and no place can show before then.
  let stickToBottomNow: () => void = () => {}
  // The controller of the pending history jump (see ScrollContext.beginHistoryJump), or
  // null while no jump is pending. A signal, so that the first-view rule and a memo over
  // isFollowingTracked run again when a jump begins and when it ends. The buffer filler
  // waits for its placement, and the viewport accessor reports the pending reader command.
  const [historyJump, setHistoryJump] = createSignal<AbortController | null>(null)
  let detachHistoryJumpExternalAbort: (() => void) | undefined
  // The jump to the latest page that did not settle (see ChatTailFollower.pendingJump),
  // assigned where the tail follower is created. No jump is pending before that.
  let pendingLatestJump: () => AbortSignal | null = () => null

  // The pointers and the fingers that are down on the list (see createScrollInputActivity).
  // When the last one goes up, the scroller can enter rest (see noteInputEnded).
  const inputActivity = createScrollInputActivity({
    onInputStarted() {
      const el = visibleListEl()
      if (el)
        seen.beginInput(el)
    },
    getList: () => messageListRef,
    loadAtEdge: loadAtDraggedEdge,
    onInputEnded: noteInputEnded,
  })

  // True between a forced stop (grab/tap) and the user's next genuine scroll: pauses
  // the buffer fill so a stop also stops the older/newer pre-fetch ("stop = stop
  // loading too"). The scroll handler clears it on the next move of the reader, so a
  // fling or a slow scroll resumes pre-fetching; the pause does not block the explicit
  // wheel/key-at-edge loads, so the user can always still page at the very edge.
  let bufferFillPaused = false
  const landingRefillPages = () => untrack(() => opts.landingRefillPages?.())
  const resumePrefetchAfterLanding = (): void => {
    if (landingRefillPages() !== undefined)
      opts.onSetLandingRefillPages?.(undefined)
  }
  // DEV-SERVER-ONLY: the buffer fill of a mount after an HMR module swap waits until the
  // re-measure of the whole list settles (see createHmrSettleWindow). A move of the reader
  // and a command of the reader end the window sooner.
  const hmrSettle = createHmrSettleWindow(hmrRemount)

  // monotonicNow prefers perf.now() and falls back to Date.now() where `performance` is
  // absent (SSR / some test envs).
  const velocity = createScrollVelocity({ now: monotonicNow, idleMs: VELOCITY_IDLE_MS })

  /**
   * The anchor of the row at the viewport top, or null with no element or no row.
   * Untracked: no caller means to subscribe to the geometry that the anchor reads.
   */
  const anchorAtViewportTop = (): ScrollAnchor | null => {
    const el = messageListRef
    return el
      ? untrack(() => virt.anchorAt(readLogicalScrollTop(el)))
      : null
  }

  /**
   * The list element while it is attached and has a layout box, even when the
   * owning tab is hidden under `visibility: hidden`. Used by `captureScrollState`
   * so unmounting a warm hidden pane still preserves its reading position.
   */
  function measuredListEl(): HTMLDivElement | undefined {
    const el = messageListRef
    return el !== undefined && el.clientHeight > 0
      ? el
      : undefined
  }

  /**
   * The list element while it is attached, on screen (`tabActive !== false`),
   * and laid out, else undefined. A `display: none` pane reads clientHeight and
   * scrollTop as 0, and a `visibility: hidden` background tab must not force
   * layout or write `scrollTop` while off screen.
   */
  function visibleListEl(): HTMLDivElement | undefined {
    if (untrack(() => opts.tabActive?.()) === false)
      return undefined
    return measuredListEl()
  }

  /** Fresh DOM measurement — true when the view is within FOLLOW_TOLERANCE_PX of the bottom. */
  const isAtBottom = () =>
    !!messageListRef && maxScrollTopOf(messageListRef) - Math.max(0, messageListRef.scrollTop) <= FOLLOW_TOLERANCE_PX

  function directDisplacement(observation: ScrollObservation): number {
    return directDelta(observation) || observation.priorDirectDelta
  }

  /** Direct displacement since the last press, command or delivery, in CSS pixels. */
  function pendingDirectDrag(observation: ScrollObservation, inputActive: boolean): number {
    if (!inputActive || awaitingFirstView() || paneHidden())
      return 0
    return directDisplacement(observation)
  }

  function hasDirectDrag(): boolean {
    const el = visibleListEl()
    return !!el && inputActivity.isActive() && pendingDirectDrag(seen.preview(el, true), true) !== 0
  }

  function blocksLiveFollow(observation: ScrollObservation, drag: number): boolean {
    return seen.hasUnseenUpwardMove(observation)
      || (drag !== 0 && outsideBottomTolerance(observation))
  }

  function pendingMoveBlocksFollow(el: HTMLElement): boolean {
    const active = inputActivity.isActive()
    const observation = seen.preview(el, active)
    return blocksLiveFollow(observation, pendingDirectDrag(observation, active))
  }

  function hasPendingMotion(el: HTMLElement, sampled?: ScrollObservation): boolean {
    if (seen.hasUnseenRawMove(el))
      return true
    // A contraction can return the view to the delivered raw position after a drag.
    const active = inputActivity.isActive()
    const observation = sampled ?? seen.preview(el, active)
    return currentDelta(observation) !== 0 || observation.priorDelta !== 0 || pendingDirectDrag(observation, active) !== 0
  }

  /**
   * See ScrollContext.isFollowing. Follow mode exists only at the live tail: the loaded
   * bottom of a window that is paged away is not the tail, and following it would chase
   * every newer append.
   */
  const isFollowing = (): boolean => {
    // A tail that waits is no follow mode: the hook would stick the view to the bottom of
    // the measured rows at each height commit, before the tail is reached.
    if (readerPlace().kind !== 'tail' || hasNewerMessages())
      return false
    // The store clears its newer-pages flag when the page of a jump arrives, and the
    // landing of the jump runs after that. Between the two, the rows of the page can be
    // staged, and the bottom of the measured rows is not the tail.
    if (pendingLatestJump() !== null)
      return false
    const el = visibleListEl()
    return el === undefined || !pendingMoveBlocksFollow(el)
  }

  /** See UseChatScrollResult.isFollowingTracked. */
  const isFollowingTracked = (): boolean => {
    // The two signals whose change can start or end follow mode with no `scroll` event.
    // The jump to the latest page is pending only while it is the history jump of the hook
    // (see ChatTailFollower.pendingJump), so the history jump covers each change of it.
    readerPlaceSignal()
    historyJump()
    return isFollowing()
  }

  /** See ScrollContext.noteScrollRange. */
  function noteScrollRange(): void {
    const el = visibleListEl()
    if (el)
      seen.noteRange(el, inputActivity.isActive())
  }

  /** The content height above the viewport top, in content coordinates. */
  const viewportContentTop = () => messageListRef
    ? virt.contentTopOf(readLogicalScrollTop(messageListRef))
    : 0

  /**
   * Hard against the very TOP / BOTTOM edge of the loaded rows, within
   * EDGE_INTENT_TOLERANCE_PX (see chatScrollGeometry). The one home for the read each
   * edge uses (the content above the viewport top; distFromBottom at the bottom), shared
   * by the explicit edge-intent loaders, the stall indicators, and the overscroll-drag
   * gate so they can't drift asymmetrically.
   */
  const isAtTopEdge = () =>
    !!messageListRef && viewportContentTop() <= EDGE_INTENT_TOLERANCE_PX
  const isAtBottomEdge = () =>
    !!messageListRef && distFromBottom(messageListRef) <= EDGE_INTENT_TOLERANCE_PX

  // Stale-native-scroll translator: recognizes a compositor-delayed OLD-COORDINATE
  // momentum event after a large rebase during a scroll and rewrites it into the current
  // coordinate space (see createStaleNativeScrollTranslator). Every own write reports to
  // it (rebase and notePosition). A recorded clamp invalidates the translation.
  const staleNativeTranslator = createStaleNativeScrollTranslator({
    getEl: () => messageListRef,
    isScrollInputActive: inputActivity.isActive,
    isOwnWriteEvent: () => {
      const el = visibleListEl()
      return el !== undefined && !seen.hasUnseenRawMove(el)
    },
    // Same pane-derived render-ahead cap the fling overscan uses, so the stale-native
    // window covers the full fling travel on any pane height (see flingOverscanCapPx).
    flingOverscanCapPx,
  })

  // The rest timer tracks reader movement and elastic travel. A clamp alone
  // leaves the current deadline intact.
  const rest = createScrollRest({
    isInputActive: inputActivity.isActive,
    hasUnseenMove: () => {
      const el = visibleListEl()
      return el !== undefined && hasPendingMotion(el)
    },
    onRest: () => rebase(),
  })

  /**
   * The last pointer or finger went up: the scroller can enter rest. The input tracker,
   * created above `rest`, calls it from an event listener only, after the hook body ran.
   */
  function noteInputEnded(): void {
    const el = visibleListEl()
    if (el) {
      // The tracker already removed the last contact. Measure this last sample
      // in its gesture before passive momentum can arrive in the same frame.
      const observation = seen.preview(el, true)
      const drag = pendingDirectDrag(observation, true)
      if (drag !== 0 || pureClamp(observation, drag)) {
        staleNativeTranslator.invalidate()
        batch(() => deliverScroll(el, observation, drag))
      }
    }
    rest.noteInputEnded()
  }

  /** See ScrollContext.checkPosition. */
  function checkPosition(sampled?: ScrollObservation): void {
    const el = visibleListEl()
    if (!el)
      return
    // The check can enter follow mode at a bottom that a shrink clamped. Record that clamp,
    // or isFollowing() reads it as an unseen move of the reader once the content grows again.
    const observation = sampled ?? seen.noteRange(el, inputActivity.isActive())
    untrack(() => {
      const atBottomNow = isAtBottom()
      // No row shows a position while loaded rows exist and none is in the list: the empty
      // list reads as "at the bottom", and the anchor that the first-view rule reads must
      // stay.
      if (awaitingFirstView()) {
        setAtBottom(atBottomNow)
        return
      }
      enterTailAtBottom(atBottomNow)
      setAtBottom(atBottomNow)
      // The second condition keeps the anchor of the reader while the browser moved
      // scrollTop and the handler did not see that move yet, as after a pane was hidden
      // and shown. While a place waits, the anchor is the position that the view shows.
      if (!hasPendingMotion(el, observation) && !isFollowing())
        recordViewAnchor()
    })
  }

  /**
   * Make the tail the reader place for a reader who holds a position at the bottom of the
   * live tail. Returns whether it did. `atBottomNow` is the result of a position check.
   *
   * Only at the bottom of rows that hold the tail (see RowAdmission.holdsTail). A reader
   * at the bottom end of the rows of the list did not ask for the tail while other rows
   * are staged below: rows that the list showed before a width change, or the rows of a
   * newer page. A place that waits stays as it is.
   */
  function enterTailAtBottom(atBottomNow: boolean): boolean {
    if (!atBottomNow || readerPlace().kind !== 'position' || untrack(hasNewerMessages) || !untrack(opts.admission.holdsTail))
      return false
    setReaderPlace(TAIL_PLACE)
    return true
  }

  /**
   * Record an own `scrollTop` write: the position it wrote, so its `scroll` event reads as
   * no move, the velocity baseline, and the position check. A hidden pane reads scrollTop
   * as 0, and that value must not become the recorded position.
   */
  function recordOwnWrite(): void {
    const el = visibleListEl()
    if (!el)
      return
    const observation = seen.note(el)
    velocity.noteWrite()
    checkPosition(observation)
    bumpGeomTick()
  }

  /**
   * Record an own write (see ScrollContext.writeOwnScrollTop): a record of the translator
   * no longer applies, and neither does a held anchor (the write replaces the placement
   * that held it).
   */
  function notePosition(): void {
    if (!visibleListEl())
      return
    heldAnchor = null
    recordOwnWrite()
    staleNativeTranslator.invalidate()
  }

  /**
   * Recompute the rendered row slice for the current scroll position. `lead` extends the
   * rendered slice ahead in the fling direction (see the scroll handler) so a fast scroll
   * paints the rows it is about to reach; other callers pass none and get the symmetric
   * overscan. Untracked: no caller means to subscribe to the geometry it reads.
   */
  function refreshViewport(lead?: ViewportLead): void {
    const el = messageListRef
    if (el)
      untrack(() => virt.updateViewport(readLogicalScrollTop(el), el.clientHeight, lead))
  }

  /** See ScrollContext.writeOwnScrollTop. */
  function writeOwnScrollTop(top: number, opts: { refresh: boolean }): void {
    const el = visibleListEl()
    if (!el)
      return
    el.scrollTop = top
    notePosition()
    if (opts.refresh)
      refreshViewport()
  }

  /** See ScrollContext.recordPosition. */
  function recordPosition(): void {
    const el = visibleListEl()
    if (!el)
      return
    if (paneHidden() || !hasPendingMotion(el)) {
      // A visible resize can precede the first measurement of a restored row.
      if (paneHidden())
        heldAnchor = null
      const observation = seen.note(el)
      staleNativeTranslator.invalidate()
      checkPosition(observation)
      bumpGeomTick()
    }
    refreshViewport()
  }

  /**
   * Remove the layout shift (see LayoutShiftSurface.rebase) and record the write.
   * Report the write to the stale-native translator. While the scroller moves, a
   * rebase can start a translation record. At rest it can only update an active
   * record. Calling notePosition here would erase the offset a second rebase needs.
   */
  function rebase(): void {
    const el = visibleListEl()
    if (!el)
      return
    const beforeTop = el.scrollTop
    const wasResting = rest.isResting()
    if (virt.rebase() === 0)
      return
    recordOwnWrite()
    staleNativeTranslator.noteRebase({
      beforeTop,
      afterTop: el.scrollTop,
      clientHeight: el.clientHeight,
      dir: lastScrollDir,
    }, wasResting)
  }

  /**
   * Whether the layout shift must go while the scroller moves. Otherwise it waits for
   * rest (see createScrollRest):
   *
   * - A shift larger than the view near the reachable top. A negative shift leaves loaded
   *   rows above scroll coordinate 0, out of reach; a positive one puts a blank band above
   *   the first row. A prepended page is such a shift. The margin is the view plus the
   *   render-ahead lead of the current speed, so a fling meets the grown range in time.
   * - The viewport top above the first row: the reader would see the blank band.
   *
   * A smaller shift waits for rest: the first measure of each row changes the shift by a
   * few pixels, and a write for each one ends the momentum in iOS WebKit.
   *
   * No shift must go while the browser moved the view and the `scroll` event of that move
   * did not arrive yet, as ScrollRest.isResting states: the rebase would record the moved
   * position as seen, so the late event would read as no move. The handler asks again at
   * that event.
   */
  function needsRebaseDuringScroll(): boolean {
    const el = visibleListEl()
    if (!el || hasPendingMotion(el))
      return false
    const shift = untrack(virt.layoutShift)
    if (shift === 0)
      return false
    const scrollTop = readLogicalScrollTop(el)
    if (shift > 0 && scrollTop < shift)
      return true
    const rebaseMarginPx = el.clientHeight + renderAheadLeadPx(el.clientHeight, velocity.speed())
    return Math.abs(shift) > el.clientHeight && scrollTop - Math.max(0, shift) < rebaseMarginPx
  }

  /** See ScrollContext.placeAt. */
  function placeAt(resolve: () => number | null): boolean | null {
    const el = visibleListEl()
    if (!el)
      return null
    const placed = writePlacement(el, resolve)
    if (placed !== null)
      refreshViewport()
    return placed
  }

  /**
   * The write of placeAt, with no refresh of the rendered rows. Returns as placeAt.
   *
   * It tells the virtualizer about the placement (see UseChatVirtualizerResult.notePlacement):
   * the view moved with no move of the reader along the content, so a row that the reader
   * had reached from below can now lie anywhere in the view. A page scroll and a rebase are
   * no placement in that meaning: a page moves the reader along the content, and a rebase
   * moves nothing on screen.
   */
  function writePlacement(el: HTMLDivElement, resolve: () => number | null): boolean | null {
    rebase()
    const top = resolve()
    if (top === null)
      return null
    // A placement is a command, so it ends the request for the tail. It leaves a place that
    // waits: the placement of that place writes through here after the place is shown.
    if (readerPlace().kind === 'tail')
      setReaderPlace(POSITION_PLACE)
    const before = el.scrollTop
    writeOwnScrollTop(clampScrollTop(el, top), { refresh: false })
    virt.notePlacement(readLogicalScrollTop(el))
    return el.scrollTop !== before
  }

  /**
   * Write the reader place. When the old value held a wait, the wait ends without its
   * placement: its request of the admission ends, and its promise resolves `false`.
   *
   * It writes `next` first, so the request that `next` holds is the current one when the
   * old request ends (see RowAdmission.request).
   *
   * When a wait ends and no wait follows, the buffer filler runs the fill that it skipped
   * during the wait, in a microtask, unless a wait exists again by then. So a command that
   * ends a wait and asks for its own place in the same task keeps the skipped fill for the
   * new wait, and no fill runs for the position that the command leaves.
   */
  function setReaderPlace(next: ReaderPlace): void {
    const previous = readerPlace()
    if (previous === next)
      return
    writeReaderPlace(next)
    if (previous.kind !== 'waiting')
      return
    previous.wait.request.end()
    previous.wait.settle(false)
    if (next.kind !== 'waiting') {
      queueMicrotask(() => {
        if (!disposed && readerPlace().kind !== 'waiting')
          resumeFillAfterWait()
      })
    }
  }

  /** See ScrollContext.showWaitingPlace. */
  function showWaitingPlace(): 'shown' | 'waiting' | 'none' {
    const place = readerPlace()
    if (place.kind !== 'waiting')
      return 'none'
    const { wait } = place
    if (hasDirectDrag()) {
      takeReaderInput()
      return 'none'
    }
    if (untrack(wait.request.state) !== 'reached' || !visibleListEl())
      return 'waiting'
    // The place first, and with no `settle(false)`: the placement below writes through
    // placeAt or stickToBottom, whose position check must record the new position for a
    // reader place that waits no more.
    writeReaderPlace(wait.place.kind === 'tail'
      ? TAIL_PLACE
      : POSITION_PLACE)
    // The wait ends also when its placement throws: the request of the admission must not
    // stay as the current one, and the promise must settle.
    let shown = false
    try {
      wait.show()
      shown = true
    }
    finally {
      wait.request.end()
      wait.settle(shown)
      resumeFillAfterWait()
    }
    return 'shown'
  }

  /**
   * Record the position that the view shows as the last anchor of the reader. It records
   * nothing for a hidden pane, which reads scrollTop as 0. It records nothing while loaded
   * rows exist and none is in the list either: no row shows a position then, and the anchor
   * that the first-view rule reads must stay.
   */
  function recordViewAnchor(): void {
    if (visibleListEl() && !awaitingFirstView())
      lastAnchor = anchorAtViewportTop()
  }

  /**
   * Whether the reader has the tail already: the reader place is the tail, the loaded
   * window holds the live tail, and the rows of the list hold its tail (see
   * RowAdmission.holdsTail). A request for the tail then has nothing to wait for.
   */
  const tailShown = (): boolean =>
    readerPlace().kind === 'tail' && !untrack(hasNewerMessages) && untrack(opts.admission.holdsTail)

  /** See ScrollContext.requestPlace. */
  function requestPlace(place: AdmissionTarget, show?: () => void, signal?: AbortSignal): Promise<boolean> {
    if (signal?.aborted)
      return Promise.resolve(false)
    let placement: () => void
    let anchor: ScrollAnchor | undefined
    switch (place.kind) {
      case 'tail':
        // A latest-page jump can settle before the drag's first scroll event.
        if (followRequested() && hasDirectDrag()) {
          leaveFollow()
          return Promise.resolve(false)
        }
        placement = show ?? (() => stickToBottomNow())
        // A wait would end follow mode until the staged message is measured: the view
        // would stop following, and the loaded bottom would count as loading.
        if (tailShown()) {
          placement()
          return Promise.resolve(true)
        }
        break
      case 'top': {
        placement = show ?? (() => {
          placeAt(() => 0)
        })
        // The reading position of a wait for the top: the first loaded row, at its top.
        // Its seq lets a restore find the nearest row when that row left the loaded rows.
        const first = opts.loadedRows.first()
        anchor = first === undefined
          ? undefined
          : {
              id: first.id,
              offsetWithinRow: 0,
              ...(first.seq !== undefined
                ? { seq: first.seq }
                : {}),
            }
        break
      }
      case 'row': {
        const rowAnchor = place.anchor
        placement = show ?? (() => {
          placeAtAnchor(rowAnchor)
        })
        anchor = rowAnchor
        break
      }
    }
    // The position that the view shows during the wait, also for a reader who followed the
    // tail before: the admission keeps the rows of that position (see viewAnchor).
    recordViewAnchor()
    return new Promise<boolean>((resolve) => {
      let settled = false
      let wait!: PlaceWait
      const onAbort = () => {
        const current = untrack(readerPlace)
        if (current.kind === 'waiting' && current.wait === wait) {
          batch(() => {
            setReaderPlace(POSITION_PLACE)
            wait.settle(false)
          })
        }
        else {
          wait.settle(false)
        }
      }
      const settle = (shown: boolean) => {
        if (settled)
          return
        settled = true
        signal?.removeEventListener('abort', onAbort)
        resolve(shown)
      }
      // One update: the new request replaces the old one before the old wait ends, and the
      // effect that shows a place sees only the new wait.
      batch(() => {
        const request = opts.admission.request(place)
        wait = {
          place,
          show: placement,
          request,
          anchor,
          settle,
        }
        setReaderPlace({
          kind: 'waiting',
          wait,
        })
      })
      if (!settled) {
        if (signal?.aborted)
          onAbort()
        else
          signal?.addEventListener('abort', onAbort, { once: true })
      }
    })
  }

  /** See ScrollContext.positionPlaceWaits. */
  function positionPlaceWaits(): boolean {
    const place = readerPlace()
    return place.kind === 'waiting' && place.wait.place.kind !== 'tail'
  }

  /**
   * End the request for the tail, and record where the reader is. A place for a row or
   * for the top that waits stays: only a command, or an input of the reader, ends it (see
   * readerTookControl).
   */
  function leaveFollow(): void {
    if (positionPlaceWaits())
      return
    setReaderPlace(POSITION_PLACE)
    // The function has no test of its own for the state in which loaded rows exist and
    // none is in the list: a command and a failed jump must end a request for the tail
    // then also. Only the record of the anchor waits for a row (see recordViewAnchor).
    recordViewAnchor()
  }

  /**
   * The reader takes control: a place that waits ends without its placement, and the view
   * stays where it is. beginHistoryJump and abandonHistoryJump call it, and no other code.
   *
   * While loaded rows exist and none is in the list, it keeps the wait on purpose. Only a
   * command reaches it then (see takeReaderInput). A command that asks for its place at
   * once replaces the wait. A command that starts a history jump has no place to show
   * before its page arrives, and the wait still stands when that jump fails.
   */
  function readerTookControl(): void {
    if (readerPlace().kind !== 'waiting' || awaitingFirstView())
      return
    setReaderPlace(POSITION_PLACE)
    checkPosition()
  }

  /**
   * Abort the pending history jump. When that jump went to the latest page and did not
   * settle, its request for the tail ends with it, as it does when the jump fails: no
   * fetch is left to fulfill the request. Otherwise the request would stay: a save would
   * record it, and the next mount would run the jump that the reader stopped.
   */
  function abortHistoryJump(): void {
    // Read before the abort: an aborted jump no longer counts as pending.
    const latestJumpWasPending = pendingLatestJump() !== null
    detachHistoryJumpExternalAbort?.()
    detachHistoryJumpExternalAbort = undefined
    untrack(historyJump)?.abort()
    setHistoryJump(null)
    if (latestJumpWasPending)
      leaveFollow()
  }

  /** See ScrollContext.beginHistoryJump. */
  function beginHistoryJump(externalSignal?: AbortSignal): AbortSignal {
    readerTookControl()
    abortHistoryJump()
    rearmScrollBufferFiller()
    const controller = new AbortController()
    if (externalSignal) {
      if (externalSignal.aborted) {
        controller.abort()
      }
      else {
        const onExternalAbort = () => {
          if (untrack(historyJump) === controller && !controller.signal.aborted)
            abandonHistoryJump()
        }
        externalSignal.addEventListener('abort', onExternalAbort, { once: true })
        detachHistoryJumpExternalAbort = () => {
          externalSignal.removeEventListener('abort', onExternalAbort)
        }
      }
    }
    setHistoryJump(controller)
    return controller.signal
  }

  /** See ScrollContext.settleHistoryJump. */
  function settleHistoryJump(signal: AbortSignal): boolean {
    // Each later jump and each abandon aborts the jump before it, so a signal that is not
    // aborted is the signal of the pending jump.
    if (signal.aborted)
      return false
    if (untrack(historyJump)?.signal === signal) {
      detachHistoryJumpExternalAbort?.()
      detachHistoryJumpExternalAbort = undefined
      setHistoryJump(null)
    }
    return true
  }

  /** See ScrollContext.abandonHistoryJump. */
  function abandonHistoryJump(): void {
    readerTookControl()
    abortHistoryJump()
  }

  /**
   * An input of the reader: a wheel, a key, a drag, a touch move, the rail. The reader
   * takes control, so the pending history jump and a place that waits end. While loaded
   * rows exist and none is in the list, an input changes nothing: the reader cannot take
   * control of a view that shows no row.
   */
  function takeReaderInput(): void {
    if (awaitingFirstView())
      return
    cancelScrollAnimation()
    resumePrefetchAfterLanding()
    abandonHistoryJump()
  }

  /**
   * An input of the reader that moves the view away from the bottom: it ends the request
   * for the tail (see leaveFollow). Like takeReaderInput, it changes nothing while loaded
   * rows exist and none is in the list: no row shows a position then.
   */
  function readerLeftBottom(): void {
    if (!awaitingFirstView())
      leaveFollow()
  }

  /** See ScrollContext.followTail. */
  function followTail(): void {
    if (followRequested())
      return
    setReaderPlace(TAIL_PLACE)
  }

  /**
   * Place the view at `anchor` (see ScrollContext.placeAt): at its row, or at the nearest
   * surviving row by seq when its row is gone. When the row does not show its height yet
   * (no read of the mounted row confirmed the height that a hidden copy or the storage
   * measured), the view lands again on the anchor at the first read of the row (see
   * releaseAnchorHold).
   */
  function placeAtAnchor(anchor: ScrollAnchor): boolean | null {
    const placed = placeAt(() => virt.scrollTopNearAnchor(anchor))
    if (placed !== null && untrack(() => virt.scrollTopForAnchor(anchor) !== null && !virt.showsHeight(anchor.id)))
      heldAnchor = anchor
    return placed
  }

  /**
   * Place the view on the held anchor once its row shows its height. The placement resolved
   * the anchor against a height that the reader did not see: a measured height that no
   * read of the mounted row confirmed. The first read of that row keeps the
   * bottom edge of the row in place (the shift rule holds the bottom edge of a row that
   * corrects such a height, see nextLayoutShift). Without this placement, the view would
   * move inside the row by the difference between the two heights. Runs in the geometry
   * effect, in the flush of the read, so the reader sees no move. The effect refreshes the
   * rendered rows in the next frame, so this placement mounts no row inside the flush.
   *
   * A first read that confirms the height changes no geometry, so this function does not
   * run for it. The hold then stays until the next geometry change, which places the view
   * where it is, or until a move of the reader ends it.
   */
  function releaseAnchorHold(): void {
    const anchor = heldAnchor
    const el = visibleListEl()
    if (anchor === null || !el)
      return
    // A request for the tail replaces the restore, and a row that left the list holds
    // nothing. A move of the reader whose `scroll` event did not arrive yet ends the hold
    // too: a placement now would undo that move and record it as seen.
    if (followRequested() || hasPendingMotion(el) || untrack(() => virt.scrollTopForAnchor(anchor)) === null) {
      heldAnchor = null
      return
    }
    if (untrack(() => virt.showsHeight(anchor.id)))
      writePlacement(el, () => untrack(() => virt.scrollTopForAnchor(anchor)))
  }

  /**
   * Recompute the slice in the next frame, once for all the pushes of that frame. The
   * geometry effect pushes it, and that effect can run several times in one frame: in each
   * flush of the row measurer, and for each list change. A synchronous refresh would also
   * be safe inside the flush: the measurer observes a row that mounts during its flush in
   * the next frame (see RowMeasurer.attachRow). So the frame only coalesces the refreshes.
   */
  const viewportRefreshFrame = createRafCoalescer<void>(() => refreshViewport())

  // Fast-scroll flag for the fling skeletons and the pivot record (virt.setFastScrollActive):
  // set on any move of the reader at FAST_SCROLL_PX_PER_MS or faster -- momentum AND
  // direct drags -- and each such move restarts the trailing debounce below, which ends
  // the flag VELOCITY_IDLE_MS after the last fast move. A slower move changes neither the
  // flag nor the debounce. The speed is measured over the last gap between two events, so
  // a fling that decelerates through 1 px/ms reads above and below it on alternate events;
  // the debounce holds the flag through that jitter. The velocity tracker reads 0
  // VELOCITY_IDLE_MS after the last move of any speed, so the flag drops no later than
  // the tracker stops reporting a speed, and earlier when slower moves follow the last fast
  // one.
  const endFastScroll = trailingDebounce(() => virt.setFastScrollActive(false), VELOCITY_IDLE_MS)
  const markFastScroll = () => {
    virt.setFastScrollActive(true)
    endFastScroll()
  }

  function cancelScrollAnimation(): void {
    if (scrollAnimationId !== null) {
      cancelAnimationFrame(scrollAnimationId)
      scrollAnimationId = null
    }
  }

  // Halt all PROGRAMMATIC scroll (a running scroll animation) and pause the buffer-fill
  // pre-fetch until the next move of the reader. Called when the user takes manual
  // control (taps, touches, or sends a momentum-cancel wheel) so a forced stop halts the
  // view -- and the loading -- IMMEDIATELY rather than coasting through one more
  // pre-fetch page.
  const cancelPendingScroll = () => {
    cancelScrollAnimation()
    staleNativeTranslator.invalidate()
    bufferFillPaused = true
  }

  /**
   * Clear the "buffer filler paused / settling" flags -- a deliberate jump (to the bottom,
   * to the top, to a rail seq, a page) is the user re-taking control of position, exactly
   * like a genuine scroll, but its `scroll` event is an own write that never clears them. A
   * jump that replaces the window also drops the per-window state of the filler (see
   * beginHistoryJump).
   */
  const retakeScrollControl = () => {
    bufferFillPaused = false
    hmrSettle.end()
  }

  // Staged rows are loaded content that has no pixels yet, so no side loads a page while
  // rows are staged on it. With no row in the list, both sides count as staged (see
  // RowAdmission.stagedOlder).
  const { stagedOlder, stagedNewer } = opts.admission

  // The state and the actions that the extracted scroll helpers share (see ScrollContext).
  const scrollCtx: ScrollContext = {
    getEl: () => messageListRef,
    getVisibleEl: visibleListEl,
    virt,
    isFollowing,
    followRequested,
    hasNewerMessages,
    noteScrollRange,
    isAnimating: () => scrollAnimationId !== null,
    beginScrollCommand,
    followTail,
    leaveFollow,
    checkPosition,
    cancelScrollAnimation,
    retakeScrollControl,
    rebase,
    placeAt,
    writeOwnScrollTop,
    recordPosition,
    beginHistoryJump,
    settleHistoryJump,
    abandonHistoryJump,
    requestPlace,
    showWaitingPlace,
    placeForAnchor: anchor => placeForAnchor(opts.loadedRows, anchor),
    positionPlaceWaits,
    loadedRows: opts.loadedRows,
    stagedNewer: () => untrack(stagedNewer),
    awaitingFirstView,
  }

  let pendingShowFlush = false
  const { stickToBottom, restickIfAtBottom: restickVisibleIfAtBottom } = createStickyBottom(scrollCtx)
  const restickIfAtBottom = (): void => {
    if (untrack(() => opts.tabActive?.()) === false) {
      if (messageListRef !== undefined)
        pendingShowFlush = true
      return
    }
    restickVisibleIfAtBottom()
  }
  stickToBottomNow = stickToBottom

  // ---- Pagination: maintain a VISIBLE-content buffer beyond the viewport ----
  //
  // Only VISIBLE rows have scroll height: the content above the viewport top is the
  // visible content ABOVE the viewport, distFromBottom the visible content BELOW. In a
  // hidden-heavy stretch a raw page adds almost no visible height, so a "load when within
  // half a screen of the edge" policy thrashed -- the viewport sat permanently in both
  // near-edge bands and every scroll event paginated. Instead, pre-fetch AHEAD: keep
  // SCROLL_BUFFER_SCREENS screens of visible content on each side. loadOlderMessages /
  // loadNewerPage grow the window to the raw CEILING (chat.store), so the buffer actually
  // accumulates rather than sliding. createScrollBufferFiller owns the loop.
  const paginationPolicy = createChatPaginationPolicy({
    getEl: () => messageListRef,
    hasOlder: () => !!opts.hasOlderMessages?.(),
    fetchingOlder: () => !!opts.fetchingOlder?.(),
    hasNewer: hasNewerMessages,
    fetchingNewer: () => !!opts.fetchingNewer?.(),
    geomVersion: geomTick,
    isAtTopEdge,
    isAtBottomEdge,
    onLoadOlder: purpose => opts.onLoadOlderMessages?.(purpose),
    onLoadNewer: purpose => opts.onLoadNewerMessages?.(purpose),
    isAtBottom,
    isFollowing: isFollowingTracked,
    anchorAtViewportTop,
    bufferScreens: SCROLL_BUFFER_SCREENS,
    stagedOlder,
    stagedNewer,
    awaitingFirstView: opts.admission.awaitingFirstView,
  })
  const {
    bufferTargetPx,
    loadOlderMessages,
    tryLoadOlderOnExplicitTopIntent,
    loadNewerMessages,
    tryLoadNewerOnExplicitBottomIntent,
    stalledOlder,
    stalledNewer,
    atStagedTopEdge,
    atStagedBottomEdge,
  } = paginationPolicy

  const scrollToBottomAnimated = () => {
    if (!messageListRef)
      return
    cancelScrollAnimation()

    // A streaming tail can grow on every frame. Limit the chase, then hand the
    // position to sticky-bottom so the animation cannot run without an end.
    let framesLeft = SCROLL_TO_BOTTOM_MAX_FRAMES
    const animate = () => {
      const el = messageListRef
      if (!el) {
        scrollAnimationId = null
        return
      }
      if (hasDirectDrag()) {
        cancelScrollAnimation()
        return
      }
      const remaining = distFromBottom(el)
      if (remaining < 1 || framesLeft <= 0) {
        scrollAnimationId = null
        stickToBottom()
        fillScrollBuffer()
        return
      }
      framesLeft--
      const step = remaining > 48
        ? remaining * 0.5
        : remaining * 0.4
      writeOwnScrollTop(readLogicalScrollTop(el) + Math.ceil(step), { refresh: true })
      scrollAnimationId = requestAnimationFrame(animate)
    }

    scrollAnimationId = requestAnimationFrame(animate)
  }

  const tailFollower = createChatTailFollower(scrollCtx, {
    jumpToLatest: signal => opts.onJumpToLatest?.(signal),
    animateToBottom: scrollToBottomAnimated,
  })
  // Start from the current position and range. A delayed scroll event for
  // earlier movement must neither cancel the request nor prefetch at the old position.
  function beginScrollCommand(): void {
    inputActivity.resetOrigin()
    const el = visibleListEl()
    if (el && !awaitingFirstView() && !paneHidden()) {
      if (hasPendingMotion(el)) {
        heldAnchor = null
        staleNativeTranslator.invalidate()
      }
      seen.note(el)
    }
  }
  const runTailCommand = (command: () => void) => batch(() => {
    beginScrollCommand()
    command()
  })
  const forceScrollToBottom = () => runTailCommand(tailFollower.forceScrollToBottom)
  const scrollToBottom = () => runTailCommand(tailFollower.scrollToBottom)
  const jumpToTail = (signal?: AbortSignal): Promise<SeekOutcome> => batch(() => {
    beginScrollCommand()
    return tailFollower.jumpToTail(signal)
  })
  pendingLatestJump = tailFollower.pendingJump

  // ---- Scroll-rail seek (jumpToSeq / previewScrollTo) ---------------------------------
  // The seek machine (dot/track/thumb -> land, or fetch-around-seq then land) lives in its
  // own tested unit, createChatSeek; wired here where all its deps are in scope. Its fetch
  // is the pending history jump of this hook (see beginHistoryJump).
  const chatSeek = createChatSeek(scrollCtx, {
    messages: opts.messages,
    onJumpToSeq: opts.onJumpToSeq,
    onSaveViewportScroll: opts.onSaveViewportScroll,
  })

  // The keyboard / wheel input layer (createScrollInput). Owns no scroll state -- the
  // shared `lastScrollDir` stays here (the scroll handler reads it) and is written through
  // the setter below.
  const { handleKeyDown, handleWheel, pageScroll } = createScrollInput(scrollCtx, {
    forceScrollToBottom,
    cancelPendingScroll,
    takeReaderInput,
    readerLeftBottom,
    tryLoadOlderOnExplicitTopIntent,
    tryLoadNewerOnExplicitBottomIntent,
    setLastScrollDir: (dir) => {
      lastScrollDir = dir
    },
    hasOlderMessages: () => !!opts.hasOlderMessages?.(),
    onJumpToOldest: opts.onJumpToOldest,
  })

  // Saved-viewport restore + resize handling (createViewportRestore). It owns only the
  // resize bookkeeping (prevClientHeight, the pending rAF).
  const viewportRestore = createViewportRestore(scrollCtx, {
    refreshViewport,
    stickToBottom,
    forceScrollToBottom,
    clearSavedViewportScroll: () => opts.onClearSavedViewportScroll?.(),
    savedViewportScroll: () => opts.savedViewportScroll?.(),
    lastAnchor: () => lastAnchor,
    onGeometrySettled: () => {
      bumpGeomTick()
      if (landingRefillPages() === 1)
        fillScrollBuffer()
    },
  })

  function paneHidden(): boolean {
    return untrack(viewportRestore.paneHidden)
  }

  function pureClamp(observation: ScrollObservation, drag: number): boolean {
    return observation.contactTop !== undefined && !isElastic(observation.sample)
      && drag === 0 && currentDelta(observation) === 0 && observation.priorDelta === 0
  }

  function handleScroll(): void {
    const el = visibleListEl()
    if (!el)
      return
    const active = inputActivity.isActive()
    let observation = seen.preview(el, active)
    // A recorded contraction can land at the old coordinate of a rebase.
    // Translating that contact would turn the clamp into reader movement.
    if (observation.contactTop !== undefined)
      staleNativeTranslator.invalidate()
    else if (staleNativeTranslator.translate())
      observation = seen.preview(el, active)
    deliverScroll(el, observation, pendingDirectDrag(observation, active))
  }

  /** Consume movement once, on the scroll event or the final release. */
  function deliverScroll(el: HTMLDivElement, observation: ScrollObservation, drag: number): void {
    const delta = drag || currentDelta(observation) || observation.priorDelta
    const clampOnly = pureClamp(observation, drag)
    if (readerPlace().kind === 'tail' && (blocksLiveFollow(observation, drag)
      || (delta !== 0 && hasNewerMessages() && outsideBottomTolerance(observation)))) {
      readerLeftBottom()
    }
    if (clampOnly) {
      if (!isAtBottom())
        restickIfAtBottom()
    }
    else if (delta !== 0 || seen.hasUnseenRawMove(el)) {
      rest.noteScroll()
    }

    let lead: ViewportLead | undefined
    if (delta !== 0) {
      moveCount++
      // The reader's own position replaces a restored one.
      heldAnchor = null
      // A move resumes the buffer-fill pre-fetch a forced stop OR the dev HMR settle
      // window paused (see cancelPendingScroll and createHmrSettleWindow).
      velocity.sampleDelta(delta)
      const dir = inferScrollDirection(0, delta)
      if (dir)
        lastScrollDir = dir
      retakeScrollControl()
      resumePrefetchAfterLanding()
      // Scale the render-ahead by the just-sampled speed (0 while idle or before two
      // samples -> no lead), capped so an extreme flick can't mount an unbounded slice.
      // Head in THIS event's resolved direction -- not the stale lastScrollDir.
      const speed = velocity.speed()
      const px = dir
        ? renderAheadLeadPx(el.clientHeight, speed)
        : 0
      if (px > 0 && dir)
        lead = { dir, px }
      if (speed >= FAST_SCROLL_PX_PER_MS)
        markFastScroll()
      // A drag with a pointer or a finger (a scrollbar thumb, a touch) is the reader
      // taking control: no history jump must land after it, and no place that waits. A
      // wheel, a key, and a touch move are inputs in their own handlers. Any other move
      // ends no wait.
      if (drag !== 0)
        takeReaderInput()
      else
        opts.onMomentumScroll?.()
    }
    // The position check can now record the anchor of the delivered position.
    checkPosition(seen.note(el))
    // Refreshing the slice mounts visible rows and runs hidden premeasurement
    // in the same flush. Log slow passes that can stall scrolling.
    const refreshStart = monotonicNow()
    refreshViewport(lead)
    warnSlowScrollPhase('refreshViewport', monotonicNow() - refreshStart, { rows: opts.messages().length })
    // Recompute edge proximity even when the row geometry stayed the same.
    bumpGeomTick()
    // A clamp can unblock a deferred shift without starting a new rest timer.
    if (needsRebaseDuringScroll() || (clampOnly && rest.isResting()))
      rebase()
    // Top up the visible buffer on the side that the reader approached.
    fillScrollBuffer()
  }

  function loadAtDraggedEdge(target: EventTarget | null, direction: -1 | 1): boolean {
    const element = visibleListEl()
    if (!element || innerScrollerTakes(target, element, direction))
      return false
    const older = direction === -1
    if (older
      ? !isAtTopEdge()
      : !isAtBottomEdge()) {
      return false
    }
    takeReaderInput()
    lastScrollDir = older ? 'older' : 'newer'
    return older
      ? tryLoadOlderOnExplicitTopIntent()
      : tryLoadNewerOnExplicitBottomIntent()
  }

  // After any geometry change -- older-message prepend, window trim, or a row-height
  // measurement -- the layout shift already kept the view in place (the virtualizer set
  // it before this effect runs). This effect follows the tail for a reader in follow
  // mode, runs the position check (rows can land below a reader who does not follow),
  // removes the shift when it may go, and refreshes the rendered rows.
  //
  // The effect depends on totalHeight and geometryVersion. totalHeight reads the offset map
  // of the virtualizer, a memo with a new value on each geometry change, so it alone reruns
  // the effect for a list change (prepend/trim) and for a measurement that keeps the
  // total. geometryVersion states the second case on its own: a measurement that keeps the
  // total must still run the effect if totalHeight compares its value one day.
  // `defer: true` so the first render does nothing before anything has been measured.
  //
  // This effect runs inside the measurer's ResizeObserver flush. The refresh goes to the
  // next frame (viewportRefreshFrame), which coalesces the refreshes of that frame, and the
  // position check and the rebase mount nothing.
  createEffect(on([
    () => virt.totalHeight(),
    () => virt.geometryVersion(),
  ], () => {
    releaseAnchorHold()
    restickIfAtBottom()
    checkPosition()
    if (rest.isResting() || needsRebaseDuringScroll())
      rebase()
    viewportRefreshFrame.push()
  }, { defer: true }))

  // Keep follow mode and the recorded scroll range in step when `hasNewerMessages`
  // toggles. ChatView unmounts the tail siblings (the thinking indicator, banners) in the
  // same update that sets `hasNewerMessages`, shrinking scrollHeight and clamping
  // scrollTop; recording that range prevents a subsequent regrowth (clearing the flag or
  // appending rows before a `scroll` event delivers) from reading as an upward move.
  // When the flag clears, ChatView mounts those siblings before this effect runs, so a
  // fresh position check alone would find the view above the bottom by their height; the
  // atBottom signal still holds the last check for a reader who waited at the loaded
  // bottom, and a reader already following the tail re-sticks immediately past them.
  createEffect(on(hasNewerMessages, (hasNewer) => {
    if (hasNewer) {
      noteScrollRange()
      return
    }
    // No position check ran while the pane was hidden, so the signal can be stale there;
    // the resize flush of the show runs the check.
    if (!visibleListEl())
      return
    if (enterTailAtBottom(untrack(atBottom)) || untrack(isFollowing))
      restickIfAtBottom()
    checkPosition()
  }, { defer: true }))

  // Recompute the rendered slice whenever the message list changes (added,
  // removed, prepended, or trimmed) so newly-visible rows mount even when no
  // scroll event or height change fired. This is driven by store updates, not
  // ResizeObserver delivery, so mounting rows synchronously here is safe.
  createEffect(on(() => opts.messages(), () => {
    refreshViewport()
  }, { defer: true }))

  // Expose scroll state for viewport save on tab switch and on unmount (the
  // onSaveViewportScroll cleanup). Anchored to the viewport-top row (by seq) so
  // restoration survives a change of the rows around it — a raw distance-from-bottom
  // would resolve to the wrong place. The at-bottom value is the reader's request for
  // the tail, not the position: a request that waits for its page is saved as at-bottom,
  // and a reader at the loaded bottom of a paged-away window is saved with an anchor.
  const captureScrollState = (hasMoreNewer: boolean, firstViewPending: boolean): ChatScrollState | undefined => {
    const el = measuredListEl()
    if (!el)
      return undefined
    // Save a new drag even if the pane disappears before its scroll or release
    // event. Passive travel leaves the requested destination intact.
    const place = readerPlace()
    const observation = inputActivity.isActive() && !firstViewPending && !paneHidden()
      ? seen.preview(el, true)
      : undefined
    const dragged = observation !== undefined && directDisplacement(observation) !== 0
      && (place.kind === 'waiting' || pendingLatestJump() !== null || outsideBottomTolerance(observation))
    if (!dragged && place.kind === 'waiting' && place.wait.place.kind !== 'tail') {
      return {
        ...(place.wait.anchor !== undefined
          ? { anchor: place.wait.anchor }
          : {}),
        atBottom: false,
        hasMoreNewer,
      }
    }
    const requested = !dragged && followRequested()
    const scrollTop = readLogicalScrollTop(el)
    const a = requested
      ? null
      : virt.anchorAt(scrollTop)
    // Scrolled away from the bottom but no resolvable anchor means the virtual
    // list is empty (e.g. an all-hidden window). There is no spacer of rows
    // here (totalHeight is 0, and so is the layout shift), so a clamped raw scrollTop
    // carries no drift risk -- save it as a fallback rather than losing the position to
    // bottom-follow on return. (A non-zero scrollTop comes from non-virtual content: a
    // tall streaming block or startup banner.)
    const rawScrollTop = !requested && a === null
      ? scrollTop
      : undefined
    return {
      ...(a !== null
        ? { anchor: a }
        : {}),
      ...(rawScrollTop !== undefined
        ? { rawScrollTop }
        : {}),
      atBottom: requested,
      hasMoreNewer,
    }
  }
  const getScrollState = (): ChatScrollState | undefined =>
    captureScrollState(hasNewerMessages(), awaitingFirstView())

  // Mount placement, part 1 of 3: restore a SAVED viewport on a visible (re)mount --
  // a tile split/merge or workspace switch saved the reading position at unmount (see
  // onSaveViewportScroll). Registered BEFORE the first-view rule and the auto-scroll
  // effect below (onMount is an effect, and effects flush in creation order), so within
  // the mount flush the restore asks first: it consumes the saved state and asks for its
  // place, which replaces the request for the tail, and parts 2 and 3 then respect that
  // place. With no saved state -- or a hidden mount, which the RO hidden->visible path
  // owns -- this is a no-op, and the reader place of the mount stands.
  //
  // The height of the mount comes first: the effect below shows no place while the pane
  // counts as hidden (see ViewportRestore.paneHidden).
  onMount(() => {
    viewportRestore.initClientHeight()
    viewportRestore.restoreOnMount()
  })

  // Show a place that waits (see ScrollContext.requestPlace) once the admission reports its
  // target as reached. Created right after the mount restore, so a place that the restore
  // requested shows in the first run of the effects.
  //
  // Solid runs this effect after the DOM bindings of the new rows, so the placement writes
  // `scrollTop` against the scroll range of the rows of the place. The commit that reaches
  // a target also runs the effect of the buffer filler, in no fixed order: the filler fills
  // nothing during a wait for that reason (see createScrollBufferFiller).
  createEffect(() => {
    const place = readerPlaceSignal()
    if (place.kind !== 'waiting')
      return
    const state = place.wait.request.state()
    // Untracked, so the placement and the buffer filler add no dependency to the effect.
    untrack(() => {
      if (state === 'reached') {
        // The flush of the show decides first while the pane counts as hidden: it holds the
        // state from before the show (a saved viewport, the request for the tail, the last
        // anchor), and it shows the place afterwards.
        if (!viewportRestore.paneHidden())
          showWaitingPlace()
      }
      else if (state === 'gone') {
        // The row of the place left the loaded rows.
        setReaderPlace(POSITION_PLACE)
        checkPosition()
      }
    })
  })

  // The first-view rule: while loaded rows exist, none is in the list, and no place waits,
  // ask for the reader place: the tail for a reader who requests it, else the row of the
  // last anchor, else the top. So the view is placed when the first rows join, also after
  // every loaded row was replaced. Every target of the admission comes from a request, so
  // without this rule no row would join.
  //
  // It asks for nothing while a history jump is pending (see ScrollContext.beginHistoryJump):
  // the page of that jump replaces the rows, and its landing asks for its place. Otherwise
  // a place of the window that the jump replaces would show as a first view of its own.
  // The landing clears the pending jump and asks for its place in one update (see
  // ScrollContext.settleHistoryJump). When the jump fails, or another fetch replaced its
  // page, this rule asks for the place of the reader then.
  //
  // Cost: when a live message arrives during the fetch of the latest page, the store fills
  // forward before the jump settles (forwardFillToLiveTail), and no hidden copy measures
  // the rows of the page until then.
  //
  // Its creation run is mount placement part 2 of 3: over a window with loaded rows, it
  // asks for the place of the mount, and the placement of that place moves a fresh
  // container off its unplaced scrollTop 0 when the first rows join.
  //
  // Created after the effect that shows a place, and before the auto-scroll effect: a mount
  // restore asks first, and the auto-scroll effect sees the wait and sticks nothing before
  // the first view.
  createEffect(() => {
    const awaiting = opts.admission.awaitingFirstView()
    awaitingFirstViewSnapshot = awaiting
    const place = readerPlaceSignal()
    const jumpPending = historyJump() !== null
    if (!awaiting || place.kind === 'waiting' || jumpPending)
      return
    untrack(() => {
      if (place.kind === 'tail') {
        void requestPlace({ kind: 'tail' })
        return
      }
      const anchored = lastAnchor === null
        ? undefined
        : placeForAnchor(opts.loadedRows, lastAnchor)
      void requestPlace(anchored ?? { kind: 'top' })
    })
  })

  const syncTailPosition = (): void => {
    if (!visibleListEl())
      return
    noteScrollRange()
    if (untrack(isFollowing) && !isAtBottom())
      stickToBottom()
  }

  // Auto-scroll the message list to the bottom when new content arrives
  // and the reader follows the tail. Its CREATION run doubles as
  // mount placement part 3 of 3: over a window with no loaded row (only content
  // outside the rows, such as a startup banner), no place waits, and it performs the
  // initial tail stick that moves a fresh container off its unplaced scrollTop 0.
  // messageVersion covers thread merges (tool_use_result merged into an
  // existing tool_use) which don't change messages.length.
  createEffect(() => {
    const msgs = opts.messages()
    // A prepend moves the first sequence earlier. An empty window has no sequence.
    const firstSeq = firstMessageSeq(msgs)
    const newestSeq = lastMessageSeq(msgs)
    const prependedOlderMessages = autoScrollFirstSeq !== undefined
      && firstSeq !== undefined
      && firstSeq < autoScrollFirstSeq
    const newestEdgeAdvanced = autoScrollLastSeq !== undefined
      && newestSeq !== undefined
      && newestSeq > autoScrollLastSeq
    const pureOlderPrepend = prependedOlderMessages && !newestEdgeAdvanced
    autoScrollFirstSeq = firstSeq
    autoScrollLastSeq = newestSeq
    // Cheap signature over the inputs that drive auto-scroll, so wake-ups
    // from same-reference store re-emits short-circuit before reading
    // scrollHeight (which forces layout). agentStatus is included so a
    // STARTING transition (which renders the inline AgentStartupBanner
    // below the message list) scrolls the banner into view.
    const sig = [
      msgs.length,
      opts.messageVersion?.() ?? 0,
      opts.agentWorking?.() ?? false,
      // -1 (outside the AgentStatus enum, which starts at 0) so "no accessor" can't
      // alias UNSPECIFIED(0) -- a transition between undefined and UNSPECIFIED would
      // otherwise leave the signature unchanged and could swallow a banner scroll.
      opts.agentStatus?.() ?? -1,
      hasNewerMessages(),
    ]
    if (pureOlderPrepend) {
      // Pure older prefetches are not live-tail growth. Record the new signature and
      // row count before returning so a later streaming/status wake-up does not treat
      // the prepended window as a fresh append and trim away the just-loaded older
      // buffer. If the newest edge advanced in the same update, tail handling still
      // runs below.
      lastAutoScrollSig = sig
      lastTrimMessageCount = msgs.length
      return
    }
    if (shallowEqualArrays(sig, lastAutoScrollSig))
      return
    lastAutoScrollSig = sig
    // Windowed away from the live tail: live messages are dropped from the
    // store, and the bottom of the in-memory list is not the real bottom.
    if (hasNewerMessages())
      return
    // Cap the in-memory window on every tail append, INDEPENDENT of scroll
    // position. While still at the live tail (hasNewerMessages false) but
    // scrolled up, live messages append to the tail and this is the ONLY window
    // cap -- the pagination trims fire only on overscroll, and the stick path below
    // is skipped. Without this an active tab watched from a scrolled-up position grows
    // the in-memory set without a limit during a long turn. Only run the raw-row cap when
    // the message count changed. Status or message-version updates can need sticky-bottom
    // handling below, but they do not increase the number of rows and must not reap the
    // older buffer.
    const messageCountChanged = lastTrimMessageCount !== msgs.length
    lastTrimMessageCount = msgs.length
    const el = messageListRef
    if (messageCountChanged && el) {
      // Buffer-top anchor resolution reads the offset map (reactive) -- untrack it so
      // this auto-scroll effect doesn't subscribe to every geometry nudge. The rest of
      // the keep-newest derivation is pure; see computeBufferAwareKeepNewest.
      const keepNewest = computeBufferAwareKeepNewest(
        msgs,
        untrack(viewportContentTop),
        el.clientHeight,
        bufferTargetPx(),
        bufTop => untrack(() => virt.anchorAtContent(bufTop)),
      )
      opts.onTrimOldMessages?.(keepNewest)
    }
    // Follow the tail: stick when content (a new row, the thinking indicator, a banner)
    // left the view above the bottom. Skip a pane with no layout box (clientHeight 0) and
    // skip inactive tabs (`visibility: hidden` keeps clientHeight > 0). Any inactive
    // update (whether following or scrolled up) records `pendingShowFlush` so reveal runs
    // one synchronous `noteScrollRange()` (and `stickToBottom()` when following) before paint.
    if (untrack(() => opts.tabActive?.()) === false) {
      if (messageListRef !== undefined)
        pendingShowFlush = true
    }
    else {
      syncTailPosition()
    }
  })

  // Flush deferred streaming updates once synchronously before paint when an
  // inactive chat returns to screen. Ordered strictly BEFORE `createScrollBufferFiller`
  // so a returning follower lands at the bottom before the buffer filler inspects
  // `scrollTop` (preventing a spurious older-history fetch).
  createRenderEffect(on(() => opts.tabActive?.() ?? true, (active) => {
    if (!active || !pendingShowFlush)
      return
    pendingShowFlush = false
    syncTailPosition()
  }, { defer: true }))

  // Suppress the SPECULATIVE older-history pre-fetch while the view follows the live tail
  // (see suppressOlderPrefetchAtLiveTail): the older buffer only earns its keep once the
  // reader scrolls UP into history. Pre-fetch a VISIBLE-content buffer beyond the viewport
  // so scrolling stays smooth in hidden-heavy stretches (see createScrollBufferFiller).
  // Self-contained reactive unit; wired here so its createEffect runs AFTER the geometry /
  // messages-refresh / auto-scroll effects above. The ordering is the mount placement
  // invariant: within one flush, the mount placement (the request of the first-view rule
  // over an already-populated window -- a tile-split remount or a reload that mounted
  // after the replay landed -- or the stick of the auto-scroll effect) runs BEFORE the
  // filler's first fill. Created before them, the filler's creation pass read the UNPLACED
  // container (scrollTop 0) as an older-buffer deficit and fired a fetch -- stranding the
  // view at the top and paging older history to exhaustion (the reload climb-to-top
  // runaway). While the place of the mount waits for its rows, the filler fetches nothing
  // (see `placeWaits`), and it fills after the placement.
  const loadBufferedPage = (load: (purpose?: HistoryPagePurpose) => boolean): void => {
    if (landingRefillPages() === 1) {
      opts.onSetLandingRefillPages?.(0)
      load('landing-refill')
    }
    else {
      load()
    }
  }
  const landingPrefetchPaused = (): boolean => {
    const pages = landingRefillPages()
    return pages === 0 || (pages === 1 && messageListRef !== undefined && !cannotScroll(messageListRef))
  }
  const bufferFiller = createScrollBufferFiller({
    getEl: () => messageListRef,
    // Each geometry read below is untracked. The geometry and the layout shift change on
    // each row measure and on each rebase, and the effect of the filler must not run fill()
    // for such a change: it runs inside the ResizeObserver flush, with no scroll and no new
    // message. The scroll handler fills for a move of the view.
    viewportContentTop: () => untrack(viewportContentTop),
    messages: opts.messages,
    bufferTargetPx,
    hasOlder: () => !!opts.hasOlderMessages?.(),
    hasNewer: hasNewerMessages,
    fetchingOlder: () => !!opts.fetchingOlder?.(),
    fetchingNewer: () => !!opts.fetchingNewer?.(),
    onLoadOlder: () => loadBufferedPage(loadOlderMessages),
    onLoadNewer: () => loadBufferedPage(loadNewerMessages),
    lastScrollDir: () => lastScrollDir,
    paused: () => scrollAnimationId !== null || bufferFillPaused || hmrSettle.isSettling() || landingPrefetchPaused(),
    suppressOlder: paginationPolicy.suppressOlderPrefetchAtLiveTail,
    atCeiling: () => !!opts.atWindowCeiling?.(),
    stagedOlder,
    stagedNewer,
    placeWaits: () => historyJump() !== null || readerPlace().kind === 'waiting',
    // Both sides' progress is measured against a stable reference row, not raw
    // scrollTop/distFromBottom, so a mid-fetch scroll in either direction can't mask a
    // productive load. The content top of the viewport-top row is the height ABOVE it, and
    // totalHeight - that is the height BELOW it. Content coordinates, so a layout shift
    // between the load and the measure does not read as progress or as none.
    captureAnchor: anchorAtViewportTop,
    contentAbove: anchor => untrack(() => virt.contentTopForAnchor(anchor)),
    contentBelow: anchor => untrack(() => {
      const top = virt.contentTopForAnchor(anchor)
      return top === null
        ? null
        : virt.totalHeight() - top
    }),
  })
  // The scroll handler tops up the buffer for the new scroll position through this ref;
  // beginHistoryJump (declared before this unit) drops the per-window filler state
  // through the rearm ref.
  fillScrollBuffer = bufferFiller.fill
  rearmScrollBufferFiller = bufferFiller.rearm
  resumeFillAfterWait = bufferFiller.resumeAfterWait

  // Re-check the position after the parent clears saved scroll state.
  // A visible mount or the ResizeObserver on show restores the saved position.
  // Restoring here could clear the save before the tab actually hides.
  // `defer: true`: this effect exists for the CLEAR transition only. Its creation run
  // (saved undefined on a fresh mount) would schedule a check that reads the container
  // BEFORE the mount placement has moved it off scrollTop 0.
  createEffect(on(
    () => opts.savedViewportScroll?.(),
    (saved) => {
      if (!saved && visibleListEl()) {
        // Cancel any prior pending re-check and store the handle so onCleanup can
        // cancel it -- otherwise a tile disposed between scheduling and firing
        // would still run the position check against a detached element.
        cancelAnimationFrame(savedScrollRecheckRaf)
        savedScrollRecheckRaf = requestAnimationFrame(() => checkPosition())
      }
    },
    { defer: true },
  ))

  onCleanup(() => {
    cancelScrollAnimation()
    viewportRefreshFrame.abort()
    cancelAnimationFrame(savedScrollRecheckRaf)
    endFastScroll.cancel()
    rest.dispose()
    // Save the final reading position for the next mount of this agent (a tile
    // split/merge or workspace switch remounts ChatView over the same store; see
    // restoreOnMount). Owner cleanups run before the DOM detaches, so the geometry
    // is still readable. An unmeasurable pane (no layout box, clientHeight 0) yields
    // undefined and is skipped -- its tab-switch save must not be clobbered.
    const finalScrollState = captureScrollState(hasNewerMessagesSnapshot, awaitingFirstViewSnapshot)
    if (finalScrollState)
      opts.onSaveViewportScroll?.(finalScrollState)
    // After the save: no page of a jump may arrive and replace the window of a hook that
    // is gone. Not abandonHistoryJump(), which can end the request for the tail that the
    // save just recorded, and which reads the position.
    detachHistoryJumpExternalAbort?.()
    detachHistoryJumpExternalAbort = undefined
    untrack(historyJump)?.abort()
    setHistoryJump(null)
    // A place that waits ends without its placement. Its promise settles here, and nothing
    // asks the admission: that reads accessors of the host, which Solid can already have
    // disposed (see hasNewerMessagesSnapshot).
    disposed = true
    const finalPlace = readerPlace()
    if (finalPlace.kind === 'waiting')
      finalPlace.wait.settle(false)
  })

  // Observe ONLY the scroll container (editor/window/keyboard resize, and
  // hidden→visible). We deliberately do NOT observe the content wrapper: under
  // virtualization its height is the spacer, which every row measure changes --
  // observing it would re-enter ResizeObserver delivery every time a row measures and
  // trip "ResizeObserver loop completed with undelivered notifications". Content-height
  // growth (streaming, expand/collapse, async syntax highlighting) is handled instead by
  // the virtualizer's own row observer via the geometry effect (restickIfAtBottom) and by
  // the auto-scroll effect (streaming/thinking).
  onMount(() => {
    // Render the initial slice for the freshly-measured viewport.
    refreshViewport()
    resizeObserver = new ResizeObserver(viewportRestore.handleResize)
    if (messageListRef)
      resizeObserver.observe(messageListRef)
    onCleanup(() => {
      viewportRestore.cancelPendingResize()
      resizeObserver?.disconnect()
      resizeObserver = undefined
    })
  })

  // The controller that chatScrollPreserve restores through after a heavy re-render. The
  // snapshot holds the position and the request for the tail; the restore writes only when
  // the view moved since the snapshot: the handler counted a move of the reader, or
  // scrollTop differs from the raw position that the handler or an own write saw last.
  // An own write, a geometry change (a rebase, a row that changed under the reader), and
  // a clamp of the browser whose `scroll` event arrived count as no move. A change whose
  // event did not arrive yet counts as a move, a clamp included.
  const scrollController: ChatScrollController<PreservedScroll> = {
    snapshot: () => {
      const el = visibleListEl()
      if (!el)
        return undefined
      const top = readLogicalScrollTop(el)
      const anchor = untrack(() => virt.anchorAt(top))
      return {
        position: anchor !== null
          ? { anchor }
          : { emptyWindowTop: top },
        moves: moveCount,
        requested: followRequested(),
        jump: tailFollower.pendingJump(),
      }
    },
    restore: (snapshot) => {
      const el = visibleListEl()
      if (!el)
        return
      // The placement of a place that waits puts the view on its place, and a repair is no
      // command of the reader, so it must not replace the wait.
      if (readerPlace().kind === 'waiting')
        return
      // The second test finds a move whose `scroll` event did not arrive yet.
      const moved = moveCount !== snapshot.moves || seen.hasUnseenRawMove(el)
      if (!moved)
        return
      if (snapshot.requested && !hasNewerMessages()) {
        stickToBottom()
        return
      }
      const position = snapshot.position
      // A restore is no command of the reader: a request whose jump is still pending
      // survives it. A request whose jump failed during the work stays ended, because no
      // fetch would fulfill it.
      const keepsTailRequest = snapshot.requested && snapshot.jump !== null
        && tailFollower.pendingJump() === snapshot.jump
      if (!('anchor' in position)) {
        placeAt(() => position.emptyWindowTop)
      }
      // An anchor whose row is not loaded places nothing.
      else if (opts.loadedRows.has(position.anchor.id)) {
        // The reader place holds one request: a wait for the row would end the request for
        // the tail, and that request would end the wait. So a repair that keeps the request
        // places with no wait: at the row when the row is in the list, else at the nearest
        // row of the list. The page of the pending jump replaces the view when it lands.
        if (keepsTailRequest)
          placeAtAnchor(position.anchor)
        // The row of the anchor can be staged after the re-render, so the repair asks for
        // its place and waits for the row.
        else
          void requestPlace({ kind: 'row', anchor: position.anchor })
      }
      if (keepsTailRequest)
        followTail()
    },
  }

  return {
    atBottom,
    followRequestedTracked,
    readHistoryIntent: () => {
      const el = visibleListEl()
      if (!el)
        return undefined
      const place = readerPlaceSignal()
      if (historyJump() !== null || (place.kind === 'waiting' && place.wait.place.kind !== 'tail'))
        return 'jumping'
      return followRequestedTracked() && !pendingMoveBlocksFollow(el)
        ? 'tail'
        : 'history'
    },
    isFollowing,
    isFollowingTracked,
    stalledOlder,
    stalledNewer,
    atStagedTopEdge,
    atStagedBottomEdge,
    viewAnchor: () => {
      if (isFollowing())
        return { kind: 'tail' }
      return lastAnchor === null
        ? undefined
        : { kind: 'row', id: lastAnchor.id }
    },
    attachListRef: (el) => {
      messageListRef = el
      // So a repair that lives OUTSIDE this hook can restore a position through it --
      // see `chatScrollPreserve`. A raw scrollTop is no position under a layout shift,
      // and a bare `scrollTop =` from outside reads as a move of the reader.
      registerChatScrollController(el, scrollController)
      if (el) {
        // The first event then measures its move and its direction from the real position
        // of the element, not from 0.
        seen.note(el)
      }
      // The stall memos read messageListRef (a plain ref they can't track) and were
      // eagerly computed at hook-construction time while it was still undefined. Bump
      // the geometry tick so they re-evaluate now that the element exists (and again if
      // it detaches), instead of staying latched at their initial value.
      bumpGeomTick()
    },
    scrollToBottom,
    jumpToTail,
    jumpToSeq: (seq, alignOffsetPx, landing, signal) => chatSeek.jumpToSeq(seq, alignOffsetPx, landing, signal),
    jumpToLoadedMessage: chatSeek.jumpToLoadedMessage,
    jumpToAnchor: (anchor, signal) => chatSeek.jumpToAnchor(anchor, signal),
    previewScrollTo: top => chatSeek.previewScrollTo(top),
    takeReaderInput,
    paneHidden: viewportRestore.paneHidden,
    noteScrollRange,
    restickIfAtBottom,
    getScrollState,
    forceScrollToBottom,
    pageScroll,
    handlers: {
      onScroll: () => batch(handleScroll),
      onWheel: event => batch(() => handleWheel(event)),
      onKeyDown: event => batch(() => {
        if (isListScrollKey(event))
          staleNativeTranslator.invalidate()
        handleKeyDown(event)
      }),
      onTouchStart: (event) => {
        // The user grabbed the surface -- stop any coasting programmatic scroll now.
        if (inputActivity.onTouchStart(event))
          cancelPendingScroll()
      },
      onTouchMove: event => batch(() => {
        // One finger that drags vertically past the touch slop moves the content: the
        // reader takes control. A horizontal swipe on a wide code block and a pinch move
        // nothing in the list, and the history jump stays. A drag that does move the list
        // is also an input in the scroll handler.
        const direction = inputActivity.onTouchMove(event)
        const el = visibleListEl()
        if (direction && el && !innerScrollerTakes(event.target, el, direction))
          takeReaderInput()
      }),
      onTouchEnd: inputActivity.onTouchEnd,
      onTouchCancel: inputActivity.onTouchEnd,
      onPointerDown: (event) => {
        if (inputActivity.onPointerDown(event))
          cancelPendingScroll()
      },
      onPointerMove: event => batch(() => inputActivity.onPointerMove(event)),
      onPointerUp: inputActivity.onPointerEnd,
      onPointerCancel: inputActivity.onPointerEnd,
    },
  }
}
