import type { TextCaret } from '~/lib/textSelection'
import { PRESS_SLOP_PX } from '~/components/common/contextMenuGesture'
import { monotonicNow } from '~/lib/monotonicNow'
import {
  collectShadowRoots,
  composedContains,
  isShadowRoot,
  SKIPPED_SELECTION_SELECTOR,
} from '~/lib/shadowDomSelection'
import { INPUT_OR_EDITABLE_SELECTOR } from '~/lib/textInputBehavior'
import {
  paragraphRangeAt,
  pointIsInsideSelection,
  SELECTION_REACH_PX,
  selectionInside,
  wordRangeAt,
} from '~/lib/textSelection'
import { motion } from '~/styles/tokens'

/**
 * Double tap selects the word, triple tap selects the paragraph — the mouse's
 * two selection defaults, given to a finger.
 *
 * A pointing device has both already: every engine selects a word on the second
 * click and a paragraph on the third. A finger gets neither. What it gets
 * instead is a long press, which raises the platform's own selection handles —
 * and on the chat rows this app takes that press for the message menu, so touch
 * had no way to select part of a message at all. This gesture is the way back.
 *
 * ## Touch, decided per press
 *
 * `pointerType === 'touch'` is the whole gate for the taps. It is MEASURED from
 * the input that arrived rather than inferred from the device, so a hybrid
 * laptop keeps its native double-click on the mouse and gains this on the
 * screen, and neither one has to guess what `(pointer: coarse)` means for a
 * machine that has both.
 *
 * ## The mouse's third click
 *
 * The one mouse input this module takes. An engine's own triple-click selects
 * the paragraph AND what follows it up to the next block it can place a caret
 * in. Measured in Chromium and in WebKit, which the desktop shell runs: a
 * triple-click on the last paragraph of a chat message ended the range in the
 * row's footer, so Copy took the timestamp too, and in the desktop shell it was
 * seen to run into the next row.
 *
 * So a `mousedown` whose `detail` is 3 or more has its default refused, and the
 * paragraph a triple tap would select takes its place: one definition of a
 * paragraph for both pointers. The cost is the engine's triple-click-and-drag,
 * which extended the selection by whole paragraphs and now extends nothing. A
 * press where the platform reports no caret keeps its default, because refusing
 * it would leave the click selecting nothing at all.
 *
 * ## Giving the text back
 *
 * The chat rows set `user-select: none` on a coarse pointer, so the long press
 * belongs to the message menu instead of to the platform's selection callout
 * (see ~/components/common/contextMenuGesture.css.ts). Text under that rule
 * cannot be selected — not by a finger, and not by this module either: Blink
 * leaves it out of the selection it serializes, so a range set across it copies
 * as nothing.
 *
 * So the gesture LIFTS the suppression, on the elements that declare it, for
 * exactly as long as the selection it made stays alive. It is put back by the
 * next press that starts something new, and by the `selectionchange` that
 * reports the selection gone — whichever comes first. The row therefore has its
 * `user-select: none` back before any press can be held long enough to raise a
 * callout, which is what keeps the long press the menu's.
 *
 * ## A scroll is not something new
 *
 * A press away from the highlight may start a scroll, and a reader scrolls to
 * see the rest of what they selected. So that press only ARMS the drop. Travel
 * past the slop, or a `pointercancel` from a browser that took the touch for
 * its own scroll, disarms it. A release carries it out at once, because a tap
 * away from the highlight is how every platform dismisses a selection. A finger
 * that stays still carries it out after {@link STILL_PRESS_DROP_MS}, early
 * enough to keep the long press the menu's.
 *
 * ## A live selection owns the finger
 *
 * A press on or near the highlight is NOT something new. Adjusting a selection
 * means dragging the platform's own handles, and those sit at the edges of the
 * highlight and below its last line — so the press that reaches for one lands
 * outside every rect the selection reports, on the row. Dropping the lift there
 * would end the selection the finger came to change.
 *
 * ~/components/common/contextMenuGesture.ts stands aside for the same reason and
 * more widely: while a row holds a live selection its long press opens no menu
 * at all, because a menu over the text would leave the reader nothing to aim at.
 *
 * ## The mouse events a tap synthesizes
 *
 * A tap is followed by `mousedown`, `mouseup` and `click` for the benefit of
 * pages that only listen for a mouse, and the DEFAULT ACTION of that `mousedown`
 * collapses the selection to a caret. So the gesture answers it with a single
 * capture-phase `preventDefault()`, which leaves the `mouseup` and the `click`
 * behind it untouched.
 *
 * Measured in Chromium, driving a real double tap over a `user-select: none`
 * wrapper: without the guard the range reads back as the selected word right
 * after it is set and as the EMPTY STRING from `mouseup` onward — the collapse
 * lands between the two, which is where a mousedown's default action runs. With
 * the guard the word survives every one of the three events and the wait after
 * them. Nothing else in this module keeps it alive, so do not remove the guard
 * because the events look harmless.
 *
 * `preventDefault()` on the `touchend` instead would suppress all three at once,
 * and it is the wrong instrument: it also suppresses the `mouseup` that
 * ~/components/common/SelectionQuotePopover.tsx shows its Copy and Quote buttons
 * from, so the selection would arrive with no way to act on it.
 */

/** How much of the text one tap in a sequence claims. */
export type TapSelectGranularity = 'word' | 'paragraph'

/**
 * What makes a press a tap: short and still.
 *
 * Neither bound is this module's own, and neither one should be. `PRESS_SLOP_PX`
 * is the drift the long press on a chat row tolerates, so a press that cancels
 * the hold cannot still count as a tap here — one definition of "still" for
 * every gesture in the app, which ~/lib/dismissSoftKeyboardOnTap.ts already
 * reads for the same reason. `motion.longPress` is the other edge of the same
 * boundary: a press held long enough for the message menu to claim it belongs to
 * that menu, and counting it as a tap as well would let two long presses in a
 * row select a word behind the menu they opened.
 *
 * A press that fails either bound ends the sequence rather than counting as one
 * of its taps.
 */
const TAP_MAX_MS = motion.longPress

/**
 * The longest gap, in milliseconds, between two taps of one sequence.
 *
 * Above the ~300ms an engine allows its own double-tap gesture, because this one
 * asks for three taps and the third is the slowest: the reader has to see the
 * word highlight before deciding to widen it. Below the point where two
 * unrelated taps on the same word would join, which is what a longer window
 * costs.
 */
export const MULTI_TAP_MS = 400

/**
 * How far apart, in CSS pixels, two taps of one sequence may land.
 *
 * A finger coming back to the same place lands within about half its own contact
 * patch. Wider than that and two deliberate taps on two different words would
 * chain, and the second word's tap would widen the first word's selection to a
 * paragraph.
 */
export const MULTI_TAP_RADIUS_PX = 24

/**
 * How long a finger that lands away from the highlight must stay still before
 * it takes the selection away. See "A scroll is not something new" above.
 *
 * Half of `motion.longPress`, because the drop must put the row's
 * `user-select: none` back before the press is held long enough for the message
 * menu, or for the platform's callout, which fires at about the same time. A
 * scroll crosses `PRESS_SLOP_PX` in a few frames, well inside this window.
 */
const STILL_PRESS_DROP_MS = motion.longPress / 2

/**
 * How long the guard against the synthesized `mousedown` stays armed.
 *
 * The same window and the same reasoning as `CLICK_AFTER_RELEASE_GRACE_MS` in
 * ~/components/common/contextMenuGesture.ts: the mouse events a tap synthesizes
 * land within a frame or two of the release on a viewport that declares its
 * width. The guard disarms on the first `mousedown` whatever happens, so this
 * only limits how long it waits for one that never comes.
 */
const COMPAT_MOUSE_GRACE_MS = 400

/** Marks a subtree that this gesture must not select out of. */
const NO_TAP_SELECT_ATTR = 'data-no-tap-select'

/**
 * Presses this module must leave alone.
 *
 * `INPUT_OR_EDITABLE_SELECTOR` carries the text-entry group that every pointer
 * guard in the app shares, and `[popover]` stands in the list itself — the same
 * shape as ~/components/common/contextMenuGesture.ts, ~/lib/horizontalSwipe.ts
 * and ~/lib/dragActivators.ts. Do NOT merge the four lists: each one declines
 * what its own gesture must not take.
 *
 * What this one adds is the controls: a `button`, a `[role="button"]`, a link
 * and a `summary` all act on a tap, so a second tap on one is a second
 * activation and not a request to read its label as prose.
 * `[data-no-tap-select]` covers the app's own chrome that sits INSIDE the text
 * region — the quote popover, which is a child of the element this gesture
 * attaches to.
 */
const EMBEDDED_UI_SELECTOR = `${INPUT_OR_EDITABLE_SELECTOR}, [popover], [${NO_TAP_SELECT_ATTR}], button, [role="button"], a[href], summary, [data-expand-button], [data-separator-content], ${SKIPPED_SELECTION_SELECTOR}`

function composedParentElement(el: Element): Element | null {
  if (el.parentElement)
    return el.parentElement
  const parent = el.parentNode
  if (isShadowRoot(parent))
    return parent.host
  return null
}

/**
 * The deepest element an event reached, inside open shadow roots too.
 *
 * `composedPath()[0]` and not `target`, because an event out of a shadow root is
 * retargeted to its host, and the code blocks render inside one.
 */
function composedTargetElement(e: Event): Element | null {
  const raw = e.composedPath?.()[0] ?? e.target
  return raw instanceof Element
    ? raw
    : raw instanceof Node
      ? raw.parentElement
      : null
}

function pressBelongsToEmbeddedUi(target: Element, root: Element): boolean {
  for (let el: Element | null = target; el && el !== root; el = composedParentElement(el)) {
    if (el.matches(EMBEDDED_UI_SELECTOR))
      return true
  }
  return false
}

type CaretPositionFromPointWithShadow = (
  x: number,
  y: number,
  options?: { shadowRoots?: ShadowRoot[] },
) => CaretPosition | null

function rectPointDistance(rect: DOMRect, clientX: number, clientY: number): { dy: number, dx: number } {
  const dy = clientY < rect.top
    ? rect.top - clientY
    : clientY > rect.bottom
      ? clientY - rect.bottom
      : 0
  const dx = clientX < rect.left
    ? rect.left - clientX
    : clientX > rect.right
      ? clientX - rect.right
      : 0
  return { dy, dx }
}

function isCloserRect(
  candidate: { dy: number, dx: number },
  best: { dy: number, dx: number } | null,
): boolean {
  if (best === null)
    return true
  if (candidate.dy !== best.dy)
    return candidate.dy < best.dy
  return candidate.dx < best.dx
}

/**
 * Resolve a caret inside an open Shadow DOM target via `Range.getClientRects()`
 * when `document.caretPositionFromPoint` is unavailable (WebKit / iOS Safari
 * < 26.2) or does not pierce the shadow root.
 */
function caretInShadowAt(clientX: number, clientY: number, target: Element): TextCaret | null {
  const scope = target.closest('[data-line]') ?? target
  if (scope.matches(SKIPPED_SELECTION_SELECTOR))
    return null

  const range = document.createRange()
  if (typeof range.getClientRects !== 'function')
    return null
  const walker = document.createTreeWalker(scope, NodeFilter.SHOW_TEXT)
  let bestText: Text | null = null
  let bestNodeDist: { dy: number, dx: number } | null = null

  for (let node = walker.nextNode(); node !== null; node = walker.nextNode()) {
    const text = node as Text
    if (text.data.length === 0)
      continue
    let skipped = false
    for (let el: Element | null = text.parentElement; el && el !== scope; el = el.parentElement) {
      if (el.matches(SKIPPED_SELECTION_SELECTOR)) {
        skipped = true
        break
      }
    }
    if (skipped)
      continue

    range.setStart(text, 0)
    range.setEnd(text, text.data.length)
    for (const rect of Array.from(range.getClientRects())) {
      if (rect.width <= 0 && rect.height <= 0)
        continue
      const dist = rectPointDistance(rect, clientX, clientY)
      if (isCloserRect(dist, bestNodeDist)) {
        bestNodeDist = dist
        bestText = text
      }
    }
  }

  if (bestText === null)
    return null

  const data = bestText.data
  let bestOffset: number | null = null
  let bestCharDist: { dy: number, dx: number } | null = null
  for (let i = 0; i < data.length;) {
    const cp = data.codePointAt(i)!
    const nextI = i + (cp > 0xFFFF
      ? 2
      : 1)
    range.setStart(bestText, i)
    range.setEnd(bestText, nextI)
    for (const rect of Array.from(range.getClientRects())) {
      if (rect.width <= 0 && rect.height <= 0)
        continue
      const dist = rectPointDistance(rect, clientX, clientY)
      if (isCloserRect(dist, bestCharDist)) {
        bestCharDist = dist
        bestOffset = clientX < (rect.left + rect.right) / 2
          ? i
          : nextI
      }
    }
    i = nextI
  }

  return bestOffset === null
    ? null
    : { node: bestText, offset: bestOffset }
}

/**
 * The caret under a point.
 *
 * `caretPositionFromPoint` is the standard spelling (passing open `shadowRoots`
 * so Pierre code and diff blocks resolve directly). When a Shadow DOM press
 * runs on an engine without `caretPositionFromPoint` (WebKit < 26.2),
 * {@link caretInShadowAt} locates the character via `Range.getClientRects()`
 * inside the pressed shadow target instead of letting `caretRangeFromPoint`
 * clamp to the shadow host. Light-DOM presses still fall back to
 * `caretRangeFromPoint`. Both platform APIs and layout rects are absent under
 * jsdom, so the gesture finds no caret there unless a test supplies them.
 */
function caretAt(
  clientX: number,
  clientY: number,
  root: Element,
  target: Element | null,
): TextCaret | null {
  const targetRoot = target?.getRootNode()
  const targetShadow = isShadowRoot(targetRoot)
    ? targetRoot
    : null
  if (typeof document.caretPositionFromPoint === 'function') {
    const caretPositionFromPoint = document.caretPositionFromPoint as CaretPositionFromPointWithShadow
    const shadowRoots = collectShadowRoots(root)
    const position = shadowRoots.length > 0
      ? caretPositionFromPoint.call(document, clientX, clientY, { shadowRoots })
      : caretPositionFromPoint.call(document, clientX, clientY)
    if (position?.offsetNode) {
      const caret = textCaret(position.offsetNode, position.offset)
      if (caret && (targetShadow === null || caret.node.getRootNode() === targetShadow))
        return caret
    }
  }
  if (target !== null && target.isConnected && targetShadow !== null)
    return caretInShadowAt(clientX, clientY, target)
  // oxlint-disable-next-line typescript/no-deprecated -- WebKit before 26.2 has no `caretPositionFromPoint`
  if (typeof document.caretRangeFromPoint === 'function') {
    // oxlint-disable-next-line typescript/no-deprecated -- see the check above
    const range = document.caretRangeFromPoint(clientX, clientY)
    if (range)
      return textCaret(range.startContainer, range.startOffset)
  }
  return null
}

/**
 * Normalize a caret onto a text node.
 *
 * An engine reports the position inside an element when the point falls between
 * that element's children — in the padding of a paragraph, or past the end of
 * its last line. `offset` is then a CHILD index, so the text to work from is the
 * child it names.
 */
function textCaret(node: Node, offset: number): TextCaret | null {
  if (node.nodeType === Node.TEXT_NODE)
    return { node: node as Text, offset }
  if (!(node instanceof Element))
    return null
  const children = node.childNodes
  const child = children[Math.min(offset, children.length - 1)]
  const text = firstTextNode(child ?? node)
  return text
    ? { node: text, offset: 0 }
    : null
}

function firstTextNode(node: Node): Text | null {
  if (node.nodeType === Node.TEXT_NODE)
    return node as Text
  const walker = document.createTreeWalker(node, NodeFilter.SHOW_TEXT)
  return walker.nextNode() as Text | null
}

export interface TapSelectOptions {
  /** Act on a selection this gesture just made. */
  onSelect?: (granularity: TapSelectGranularity) => void
}

/**
 * Give `root` the two multi-tap selections. Returns the detach function.
 *
 * A real listener on an element rather than a bag of JSX props, for the reason
 * ~/components/common/contextMenuGesture.ts states: the gesture needs the
 * document and the capture phase for events that Solid's delegation never sees.
 */
export function attachTapSelect(root: HTMLElement, opts: TapSelectOptions): () => void {
  /** The touch being tracked. `null` means no press is in flight. */
  let pointerId: number | null = null
  /** Deepest composed target element of the active press (used for Shadow DOM caret fallback). */
  let pressTarget: Element | null = null
  let startX = 0
  let startY = 0
  /** The press travelled past the slop, so it is no longer a tap. */
  let moved = false
  /** When the press landed, so its duration can be measured at the release. */
  let pressedAt = 0
  /** Taps counted so far in this sequence. Zero means no sequence is open. */
  let tapCount = 0
  let lastTapAt = 0
  let lastTapX = 0
  let lastTapY = 0

  /** Elements whose `user-select: none` this gesture is holding open, and what they had. */
  const lifted: { el: HTMLElement, userSelect: string, webkitUserSelect: string }[] = []
  /** Disarms the guard against the synthesized `mousedown`. A no-op when none is armed. */
  let disarmCompatMouse: () => void = () => {}
  /** The drop a press away from the highlight armed. `undefined` when none is armed. */
  let dropTimer: ReturnType<typeof setTimeout> | undefined
  /** The `pointerType` of the last press in the region, to tell a mouse press from the one a touch synthesizes. */
  let lastPressPointerType = ''

  /**
   * Let `from` and its ancestors up to `root` be selected again.
   *
   * Measured in Chromium, against a wrapper that declares `user-select: none`
   * around a paragraph: a range set over that text serializes as the empty
   * string, and the same range set after the wrapper is lifted serializes as the
   * text. So the lift is not a precaution — without it the gesture highlights
   * nothing and copies nothing. No style flush stands between the two: the write
   * and the selection in the same task were enough.
   *
   * The walk lifts EVERY element on the chain that computes `none`, not the
   * nearest one alone. Chromium re-enables a descendant from an ancestor's lift
   * on its own (the paragraph inside that wrapper computed `text` again with
   * nothing set on it), so the nearest one would do there. The walk costs a
   * handful of inline styles and does not have to be right about whether every
   * other engine honours the override.
   *
   * The prefixed property is read as well as written: Safari answered the
   * unprefixed one only from 16.4, and reading `''` there would find nothing to
   * lift on the very engine whose callout this suppression exists for.
   */
  /* oxlint-disable typescript/no-deprecated -- WebKit on iOS reads the prefixed `user-select` only */
  function lift(from: Element) {
    for (let el: Element | null = from; el; el = composedParentElement(el)) {
      const style = el instanceof HTMLElement
        ? getComputedStyle(el)
        : null
      if (style && (style.userSelect || style.webkitUserSelect) === 'none' && !lifted.some(entry => entry.el === el)) {
        const html = el as HTMLElement
        lifted.push({ el: html, userSelect: html.style.userSelect, webkitUserSelect: html.style.webkitUserSelect })
        html.style.userSelect = 'text'
        html.style.webkitUserSelect = 'text'
      }
      if (el === root)
        return
    }
  }

  /**
   * Take away the selection this gesture made, and then the lift that carried it.
   *
   * BOTH, and in that order. The browser normally collapses a selection when the
   * next press places a caret, and it places no caret in text it may not select
   * — so putting `user-select: none` back first strands the range. Measured in
   * Chromium: after the suppression returned, a tap elsewhere left `rangeCount`
   * at 1 and `isCollapsed` false, with only `Selection.toString()` reading
   * empty. Every guard that stands aside for a live selection (the message menu,
   * the drawer swipe) then had one forever and never stood down again.
   *
   * Only a selection this gesture is holding a lift for. Without a lift the text
   * was selectable on its own — a file view, or a mouse — and the browser's own
   * handling of the press is the right thing to leave alone.
   */
  function dropSelection() {
    if (lifted.length > 0 && selectionInside(root))
      window.getSelection()?.removeAllRanges()
    restoreLift(0)
  }

  /** Take the selection away once the press that armed the drop turns out to be no scroll. */
  function armDrop() {
    disarmDrop()
    dropTimer = setTimeout(carryOutDrop, STILL_PRESS_DROP_MS)
  }

  function disarmDrop() {
    clearTimeout(dropTimer)
    dropTimer = undefined
  }

  /** Carry out an armed drop now. A no-op when none is armed. */
  function carryOutDrop() {
    if (dropTimer === undefined)
      return
    disarmDrop()
    dropSelection()
  }

  /** Put back everything lifted from `first` onward. `restoreLift(0)` puts back all of it. */
  function restoreLift(first: number) {
    for (const entry of lifted.splice(first)) {
      entry.el.style.userSelect = entry.userSelect
      entry.el.style.webkitUserSelect = entry.webkitUserSelect
    }
  }
  /* oxlint-enable typescript/no-deprecated */

  /**
   * Refuse the default action of the `mousedown` a tap synthesizes.
   *
   * Capture on the document, because the row under the finger is where that
   * event lands and the gesture must beat every listener on the way to it.
   */
  function guardCompatMouse() {
    // Whatever a previous selection armed is disarmed first, so at most one
    // guard and one timer exist at a time.
    disarmCompatMouse()

    // Function declarations, so the timer receives `release` itself rather than
    // a closure that reads the mutable `disarmCompatMouse` when it fires -- by
    // then that binding could belong to a later gesture.
    let timer: ReturnType<typeof setTimeout> | undefined
    function release() {
      clearTimeout(timer)
      document.removeEventListener('mousedown', onMouseDown, true)
      disarmCompatMouse = () => {}
    }
    function onMouseDown(e: MouseEvent) {
      e.preventDefault()
      release()
    }

    timer = setTimeout(release, COMPAT_MOUSE_GRACE_MS)
    document.addEventListener('mousedown', onMouseDown, true)
    disarmCompatMouse = release
  }

  /**
   * Select the word or the paragraph at a point. Reports whether it found one.
   *
   * The caller decides what guards the selection afterwards: a tap is followed
   * by the `mousedown` it synthesizes, and a mouse press refuses its own.
   *
   * The lift runs from the CARET's parent and not from the element the press
   * landed on, which is a smaller chain and the only one that matters: the
   * selection is built out of the caret's text node, so a suppression on some
   * other branch below their common ancestor has nothing to suppress.
   *
   * It also runs AFTER the caret is resolved, because a caret hit-test reads
   * through the suppression: measured in Chromium, both spellings of it return
   * the right text node and offset inside a `user-select: none` wrapper. Lifting
   * first to protect that lookup would have been guarding a lookup that needs no
   * guard.
   */
  function selectAt(
    clientX: number,
    clientY: number,
    granularity: TapSelectGranularity,
    target: Element | null,
  ): boolean {
    // Nothing may stay lifted for an attempt that selects nothing, and only what
    // THIS attempt adds may be put back: an earlier tap of the same sequence
    // owns the rest of the list.
    const before = lifted.length

    const caret = caretAt(clientX, clientY, root, target)
    if (!caret || !composedContains(root, caret.node))
      return false
    if (caret.node.parentElement)
      lift(caret.node.parentElement)

    const range = granularity === 'word'
      ? wordRangeAt(caret, root)
      : paragraphRangeAt(caret, root)
    const selection = range
      ? window.getSelection()
      : null
    if (!range || !selection) {
      restoreLift(before)
      return false
    }

    const inShadow = isShadowRoot(range.startContainer.getRootNode())
    if (inShadow && typeof selection.setBaseAndExtent === 'function') {
      selection.setBaseAndExtent(range.startContainer, range.startOffset, range.endContainer, range.endOffset)
    }
    else {
      selection.removeAllRanges()
      selection.addRange(range)
    }
    return true
  }

  /**
   * Follow the press on the DOCUMENT until it ends.
   *
   * The rest of a press does NOT reliably reach this region. Another gesture on
   * an ANCESTOR can call `setPointerCapture`, and from that moment every further
   * event for that pointer is dispatched at the capturing element and travels
   * only its own ancestor chain -- so a listener on a descendant of it, which is
   * what this region is, never runs again. Measured in Chromium against the
   * mobile shell: the drawer swipe captures to the centre pane
   * (~/lib/horizontalSwipe.ts), and the `pointerup` that ends a tap arrives at
   * that pane with this region nowhere in its path.
   *
   * `pointerdown` stays on the region, because capture applies only from the
   * NEXT event and the press has to land inside the prose to count at all. The
   * document listeners are armed per press rather than kept standing, so an idle
   * transcript pays nothing for them.
   */
  function trackPress() {
    document.addEventListener('pointermove', onPointerMove, true)
    document.addEventListener('pointerup', onPointerUp, true)
    document.addEventListener('pointercancel', onPointerCancel, true)
  }

  function endPress() {
    pointerId = null
    pressTarget = null
    document.removeEventListener('pointermove', onPointerMove, true)
    document.removeEventListener('pointerup', onPointerUp, true)
    document.removeEventListener('pointercancel', onPointerCancel, true)
  }

  const onPointerDown = (e: PointerEvent) => {
    lastPressPointerType = e.pointerType
    if (e.pointerType !== 'touch' || !e.isPrimary || e.button !== 0)
      return
    const target = composedTargetElement(e)
    if (!target || !composedContains(root, target) || pressBelongsToEmbeddedUi(target, root)) {
      // The press belongs to something else on the surface. It is not a tap of
      // this sequence, and it ends the sequence rather than interrupting it.
      endPress()
      tapCount = 0
      return
    }

    const now = monotonicNow()
    const continues = tapCount > 0
      && now - lastTapAt <= MULTI_TAP_MS
      && Math.hypot(e.clientX - lastTapX, e.clientY - lastTapY) <= MULTI_TAP_RADIUS_PX
    if (!continues) {
      tapCount = 0
      // A finger landing on or near the highlight is reaching for it — the
      // platform's selection handles, or the popover beside them. Anywhere else
      // may start something new, or may be a scroll. See "A scroll is not
      // something new" in the module doc.
      if (!pointIsInsideSelection(e.clientX, e.clientY, SELECTION_REACH_PX))
        armDrop()
    }

    pointerId = e.pointerId
    pressTarget = target
    startX = e.clientX
    startY = e.clientY
    pressedAt = now
    moved = false
    trackPress()
  }

  function onPointerMove(e: PointerEvent) {
    if (pointerId === null || e.pointerId !== pointerId || moved)
      return
    if (Math.hypot(e.clientX - startX, e.clientY - startY) > PRESS_SLOP_PX) {
      moved = true
      disarmDrop()
    }
  }

  function onPointerUp(e: PointerEvent) {
    if (pointerId === null || e.pointerId !== pointerId)
      return
    const target = pressTarget
    endPress()
    // A release that never travelled is a tap or a hold away from the
    // highlight. Either one ends the selection, now if the timer has not yet.
    if (!moved)
      carryOutDrop()
    const releasedAt = monotonicNow()
    if (moved || releasedAt - pressedAt >= TAP_MAX_MS) {
      // A scroll, a drag, a fling, or a hold the message menu already claimed.
      // The sequence is over, and the next press starts a new one.
      tapCount = 0
      return
    }

    // The press point, not wherever the finger drifted to inside the slop, so a
    // sequence measures its own spread against one stable place.
    lastTapAt = releasedAt
    lastTapX = startX
    lastTapY = startY
    tapCount = Math.min(tapCount + 1, 3)
    if (tapCount < 2)
      return

    const granularity: TapSelectGranularity = tapCount === 2
      ? 'word'
      : 'paragraph'
    if (selectAt(startX, startY, granularity, target)) {
      guardCompatMouse()
      opts.onSelect?.(granularity)
    }
  }

  function onPointerCancel(e: PointerEvent) {
    if (pointerId === null || e.pointerId !== pointerId)
      return
    // The browser took the touch for a scroll. No release follows, and the
    // selection stays for the reader who scrolled to see the rest of it.
    endPress()
    disarmDrop()
    tapCount = 0
  }

  /**
   * Refuse the default of a mouse triple-click, and select the paragraph that a
   * triple tap would. See "The mouse's third click" in the module doc.
   *
   * No guard follows the selection, unlike a tap's: this press refuses its own
   * default, and the guard would eat the NEXT mouse press, which is a real one.
   *
   * Only a press whose `pointerdown` came from a mouse. Chromium synthesizes a
   * `mousedown` for a touch and numbers it with the taps before it, so a long
   * press after a double tap arrives as a third click.
   */
  const onMouseDown = (e: MouseEvent) => {
    if (e.button !== 0 || e.detail < 3 || e.defaultPrevented || lastPressPointerType !== 'mouse')
      return
    const target = composedTargetElement(e)
    if (!target || !composedContains(root, target) || pressBelongsToEmbeddedUi(target, root))
      return
    if (!selectAt(e.clientX, e.clientY, 'paragraph', target))
      return
    e.preventDefault()
    opts.onSelect?.('paragraph')
  }

  /**
   * The lift lives exactly as long as the selection it was made for.
   *
   * Without this the row would keep its text selectable after the popover's Copy
   * cleared the highlight, or after a tap somewhere else in the app took it —
   * and a long press there would then raise the platform's callout over the
   * message menu, which is the trade the suppression exists to make.
   */
  const onSelectionChange = () => {
    if (lifted.length > 0 && !selectionInside(root))
      restoreLift(0)
  }

  root.addEventListener('pointerdown', onPointerDown)
  root.addEventListener('mousedown', onMouseDown)
  document.addEventListener('selectionchange', onSelectionChange)

  return () => {
    root.removeEventListener('pointerdown', onPointerDown)
    root.removeEventListener('mousedown', onMouseDown)
    document.removeEventListener('selectionchange', onSelectionChange)
    endPress()
    disarmDrop()
    disarmCompatMouse()
    restoreLift(0)
    pointerId = null
    tapCount = 0
  }
}
