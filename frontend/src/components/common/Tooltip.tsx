import type { JSX } from 'solid-js'
import type { ViewportRect } from '~/lib/visualViewport'
import { createEffect, createMemo, createSignal, createUniqueId, getOwner, onCleanup, onMount, runWithOwner, Show, untrack } from 'solid-js'
import { Portal } from 'solid-js/web'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { clamp } from '~/lib/clamp'
import { readViewportRect, subscribeVisualViewport } from '~/lib/visualViewport'
import { srOnly } from '~/styles/shared.css'
import { holdIsOverMenu, touchReleaseOpensMenu } from './contextMenuGesture'
import * as styles from './Tooltip.css'

/** Exported so a test advances its fake timers by the real delay. */
export const SHOW_DELAY_MS = 700
/** Exported so a test advances its fake timers by the real delay. */
export const HIDE_DELAY_MS = 100
/** Extra margin around trigger rect for the pointermove hit-test. */
const HOVER_MARGIN_PX = 4
/** Distance between the trigger and a tooltip above or below it. */
const VERTICAL_GAP_PX = 6
/**
 * Distance between the trigger and a tooltip beside it. The trigger is an item
 * of a menu, so the distance also covers the inset and the border of the menu.
 */
const HORIZONTAL_GAP_PX = VERTICAL_GAP_PX + DESIGN_TOKENS.overlay.insetPx + 1
/** Smallest distance between a tooltip and the edge of the visible viewport. */
const VIEWPORT_MARGIN_PX = 4
/** Sub-pixel slack when comparing rects/scroll sizes for clip detection. */
const CLIP_TOLERANCE_PX = 1
const WHITESPACE_RE = /\s+/

/** Dismiss callback of the currently visible tooltip (at most one). */
let activeHide: (() => void) | undefined

/** True while programmatic focus restoration suppresses focus-triggered tooltips. */
let suppressFocusTooltip = false

/** Hide the visible tooltip, if any. A menu that is about to open calls this. */
export function dismissActiveTooltip(): void {
  activeHide?.()
}

/**
 * Move focus to `el` without scheduling a `<Tooltip>` from the resulting
 * synchronous `focusin` event.
 *
 * Used when returning focus to a popover trigger on close: keyboard focus
 * stays on the trigger instead of falling to `document.body`, without popping
 * up the trigger's tooltip after the user finishes with the popover.
 */
export function focusWithoutTooltip(el: HTMLElement, options?: FocusOptions): void {
  const prev = suppressFocusTooltip
  suppressFocusTooltip = true
  try {
    el.focus(options)
  }
  finally {
    suppressFocusTooltip = prev
  }
}

/** Where a tooltip opens when it has room there. */
export type TooltipPlacement = 'above' | 'right'

interface TooltipPos {
  top: number
  left: number
  /** Which point of the tooltip lies at `top` and `left`. */
  transform: 'translate(-50%, -100%)' | 'translate(0, -50%)'
}

/** The position of a tooltip that never opened. Nothing renders it. */
const UNPLACED: TooltipPos = { top: 0, left: 0, transform: 'translate(-50%, -100%)' }

/** Position a tooltip above `rect`, horizontally centered. */
function positionAboveRect(rect: DOMRect): TooltipPos {
  return {
    top: rect.top - VERTICAL_GAP_PX,
    left: rect.left + rect.width / 2,
    transform: 'translate(-50%, -100%)',
  }
}

/** Position a tooltip to the right of `rect`, vertically centered. */
function positionRightOfRect(rect: DOMRect): TooltipPos {
  return {
    top: rect.top + rect.height / 2,
    left: rect.right + HORIZONTAL_GAP_PX,
    transform: 'translate(0, -50%)',
  }
}

/** The position before the size of the tooltip is known. */
function unclampedTooltipPos(rect: DOMRect, placement: TooltipPlacement): TooltipPos {
  return placement === 'right'
    ? positionRightOfRect(rect)
    : positionAboveRect(rect)
}

function isSameTooltipPos(a: TooltipPos, b: TooltipPos): boolean {
  return a.top === b.top && a.left === b.left && a.transform === b.transform
}

/** True when `(x, y)` lies outside `rect` expanded by `HOVER_MARGIN_PX`. */
function isOutsideHoverRect(x: number, y: number, rect: DOMRect): boolean {
  return (
    x < rect.left - HOVER_MARGIN_PX
    || x > rect.right + HOVER_MARGIN_PX
    || y < rect.top - HOVER_MARGIN_PX
    || y > rect.bottom + HOVER_MARGIN_PX
  )
}

/** True when `el` or a descendant currently holds keyboard focus. */
function isElementFocused(el: Element | undefined): boolean {
  const active = document.activeElement
  return Boolean(el && active && (active === el || el.contains(active)))
}

// Mouse entry reaches ancestors first. Focus bubbles in the opposite order.
// Keep each request until it ends so both event orders pick the deepest
// eligible trigger, including links with a delegated tooltip.
const tooltipRequests = new Map<Element, () => boolean>()
const hoverTriggers = new WeakMap<Element, () => void>()

/** Shared show/hide timer controller for Tooltip and createAnchoredTooltip. */
function createTooltipTimers() {
  let trigger: Element | undefined
  let showTimer: ReturnType<typeof setTimeout> | undefined
  let hideTimer: ReturnType<typeof setTimeout> | undefined

  const clear = () => {
    if (trigger) {
      tooltipRequests.delete(trigger)
      trigger = undefined
    }
    clearTimeout(showTimer)
    clearTimeout(hideTimer)
    showTimer = undefined
    hideTimer = undefined
  }

  return {
    clear,
    hasShowTimer: () => showTimer !== undefined,
    scheduleShow: (target: Element, eligible: () => boolean, fn: () => void) => {
      clear()
      trigger = target
      tooltipRequests.set(target, eligible)
      showTimer = setTimeout(() => {
        showTimer = undefined
        if (!eligible())
          return
        for (const [other, canShow] of tooltipRequests) {
          if (other !== target && target.contains(other) && canShow())
            return
        }
        fn()
      }, SHOW_DELAY_MS)
    },
    scheduleHide: (fn: () => void) => {
      clear()
      hideTimer = setTimeout(() => {
        hideTimer = undefined
        fn()
      }, HIDE_DELAY_MS)
    },
  }
}

/** Top-layer popover surface shared by Tooltip and createAnchoredTooltip. */
function TooltipPopover(props: {
  id: string
  pos: TooltipPos
  onMountEl: (el: HTMLDivElement | undefined) => void
  children: JSX.Element
}): JSX.Element {
  return (
    <Portal>
      <div
        id={props.id}
        ref={(el) => {
          props.onMountEl(el)
          onCleanup(() => props.onMountEl(undefined))
          // Enter the top layer so the tooltip renders above native
          // popover="auto" elements (e.g. DropdownMenu).
          requestAnimationFrame(() => {
            if (el.isConnected)
              el.showPopover()
          })
        }}
        popover="manual"
        role="tooltip"
        class={styles.tooltip}
        style={{
          top: `${props.pos.top}px`,
          left: `${props.pos.left}px`,
          transform: props.pos.transform,
        }}
      >
        {props.children}
      </div>
    </Portal>
  )
}

/**
 * Place the center of a tooltip of size `size` as near to `center` as the range
 * `start` to `end` of the viewport allows. A tooltip that is larger than the
 * range takes the middle of it.
 */
function clampTooltipCenter(center: number, size: number, start: number, end: number): number {
  const min = start + VIEWPORT_MARGIN_PX + size / 2
  const max = end - VIEWPORT_MARGIN_PX - size / 2
  return min <= max
    ? clamp(center, min, max)
    : start + (end - start) / 2
}

/**
 * Compute the position of a tooltip beside `triggerRect`: on the right, or on the
 * left when the right side has no room. Gives undefined when neither side has room.
 */
function computeSidePos(tr: DOMRect, triggerRect: DOMRect, viewport: ViewportRect): TooltipPos | undefined {
  const pos = positionRightOfRect(triggerRect)
  const top = clampTooltipCenter(pos.top, tr.height, viewport.top, viewport.bottom)
  if (pos.left + tr.width <= viewport.right - VIEWPORT_MARGIN_PX)
    return { ...pos, top }
  const left = triggerRect.left - HORIZONTAL_GAP_PX - tr.width
  if (left >= viewport.left + VIEWPORT_MARGIN_PX)
    return { ...pos, top, left }
  return undefined
}

/**
 * Compute a tooltip's viewport-clamped position relative to `triggerRect`. A
 * tooltip that has no room beside the trigger, as on a phone, opens above it.
 */
function computeClampedTooltipPos(el: HTMLDivElement, triggerRect: DOMRect, placement: TooltipPlacement): TooltipPos {
  const viewport = readViewportRect()
  const tr = el.getBoundingClientRect()
  const sidePos = placement === 'right'
    ? computeSidePos(tr, triggerRect, viewport)
    : undefined
  if (sidePos)
    return sidePos
  const pos = positionAboveRect(triggerRect)
  const left = clampTooltipCenter(pos.left, tr.width, viewport.left, viewport.right)
  let top = pos.top
  // Because `TooltipPopover` translates by `-100%` vertically, its rendered top
  // edge when placed above the trigger is `top - tr.height`. Fall back to
  // `tr.top` when `tr.height` is 0 (unstubbed jsdom layout).
  const aboveTop = tr.height > 0
    ? top - tr.height
    : tr.top
  if (aboveTop < viewport.top + VIEWPORT_MARGIN_PX)
    top = triggerRect.bottom + VERTICAL_GAP_PX + tr.height
  return { ...pos, top, left }
}

/** Move a rendered tooltip into the visible viewport: see {@link computeClampedTooltipPos}. */
function schedulePositionClamp(
  getTooltipEl: () => HTMLDivElement | undefined,
  triggerRect: DOMRect,
  placement: TooltipPlacement,
  setPos: (next: TooltipPos) => void,
): void {
  requestAnimationFrame(() => {
    const el = getTooltipEl()
    if (!el || !el.isConnected)
      return
    setPos(computeClampedTooltipPos(el, triggerRect, placement))
  })
}

export interface TooltipProps {
  /** Plain-text tooltip. When both `text` and `content` are empty, the tooltip is disabled. */
  text?: string | undefined
  /**
   * Rich JSX content rendered inside the tooltip. Takes precedence over
   * `text` for display; pass `text` alongside if you need an aria-label
   * source (or if the plain-text form is preferable in some cases).
   */
  content?: JSX.Element
  /** Build expensive rich content only while the tooltip is open. */
  contentFactory?: (() => JSX.Element) | undefined
  /**
   * The id of an element that ALREADY states this reason on screen. When set,
   * the tooltip points `aria-describedby` at that element and renders no
   * offscreen copy of `text`.
   *
   * For the surface that shows the reason twice on purpose: a dialog that
   * greys out a destructive action states why in its body, so a reader who
   * never hovers still learns it, AND wraps the control so a reader who does
   * hover learns it there. Without this the same sentence reaches the
   * accessibility tree twice -- a screen reader announces the reason, then
   * announces it again as the control's description -- and any locator that
   * matches on the TEXT resolves to two elements and fails on strict mode.
   */
  describedBy?: string
  /**
   * When set, applies an aria-label to the target element.
   * Use `true` to reuse `text`, or pass a string for an explicit label.
   */
  ariaLabel?: string | true
  /**
   * Controls when the tooltip appears.
   * - `'always'` (default): show on hover/focus regardless of target visibility.
   * - `'clipped'`: only show when the target's content is truncated (e.g.
   *   `text-overflow: ellipsis`) or its bounding rect extends beyond an
   *   overflow-hidden/scrollable ancestor or the viewport. Useful for
   *   ellipsized labels where the tooltip is redundant when the full text
   *   already fits.
   *
   * Note: clip-detection is visual. Screen-reader users won't get the tooltip
   * text when `'clipped'` suppresses it, so reserve this mode for cases
   * where the tooltip text duplicates the on-screen label.
   */
  showWhen?: 'always' | 'clipped'
  /**
   * Where the tooltip opens.
   * - `'above'` (default): above the target, or below it when there is no room.
   * - `'right'`: to the right of the target, or to the left when there is no
   *   room, or as `'above'` when neither side has room. For an item of a menu,
   *   where a tooltip above the item hides the other items.
   */
  placement?: TooltipPlacement
  children: JSX.Element
}

type TooltipTarget = Element & {
  addEventListener: Element['addEventListener']
  removeEventListener: Element['removeEventListener']
  getBoundingClientRect: Element['getBoundingClientRect']
  getAttribute: Element['getAttribute']
  setAttribute: Element['setAttribute']
  removeAttribute: Element['removeAttribute']
}

/**
 * Every element type that can carry `disabled`. A `<span>` cannot, so its own
 * disabled state is always the state of the control that ENCLOSES it.
 */
const DISABLEABLE = 'button, input, select, textarea, fieldset, optgroup, option'

/**
 * The control whose disabled state governs `el`: `el` itself when it can be
 * disabled, otherwise the nearest one that encloses it, or null when none does.
 *
 * It matches on element TYPE rather than on `:disabled` deliberately. jsdom
 * resolves the `:disabled` pseudo-class through the element's own window and
 * throws for a node that is not in a document yet -- which is every node before
 * SolidJS inserts the tree it just built.
 */
function disablingHost(el: Element): Element | null {
  return el.closest(DISABLEABLE)
}

/**
 * True when the browser will not dispatch a pointer event to this element
 * ITSELF, which is the question the wrapper's box answers.
 *
 * `:disabled` rather than the `disabled` property, so a control disabled by an
 * enclosing `<fieldset>` counts as well. `aria-disabled` is the other half: it
 * looks disabled and takes pointer events, so a tooltip on it needs no wrapper
 * -- but this component still owes the description below, because a screen
 * reader reads it as unavailable and the reader deserves the reason either way.
 *
 * Deliberately NOT an ancestor test, although a disabled control is inert for
 * its whole subtree. The wrapper this drives sits INSIDE that subtree too, so a
 * box there catches nothing -- it would only add a layout box to every label
 * inside every disabled control, for a hover that still cannot happen. The
 * description below is the route that does work, and it does use the ancestor.
 */
function targetRefusesPointerEvents(el: Element): boolean {
  return el.matches(':disabled')
}

/**
 * True when the element presents itself as unavailable, by any mechanism.
 *
 * The ENCLOSING control counts. A disabled form control is inert for its whole
 * subtree, so a `<span>` inside a disabled `<button>` is as unhoverable as the
 * button -- and `ClippedText` puts its target exactly there, on the label
 * INSIDE a control. Without the ancestor, a clipped value inside a disabled
 * control had no route back at all: no hover, and no description either.
 */
function targetIsDisabled(el: Element): boolean {
  if (el.getAttribute('aria-disabled') === 'true')
    return true
  const host = disablingHost(el)
  return host !== null && host.matches(':disabled')
}

/** True when a computed overflow value clips or scrolls rather than remaining visible/unset. */
function isClippingOverflow(value: string): boolean {
  return value !== '' && value !== 'visible'
}

/** True if the element's computed overflow on either axis clips its content. */
function clipsOverflow(el: Element): boolean {
  const cs = getComputedStyle(el)
  return isClippingOverflow(cs.overflowX) || isClippingOverflow(cs.overflowY)
}

/**
 * Detects whether the target is visually clipped — either by its own
 * overflow (truncated text) or by an ancestor / viewport.
 *
 * Auto-detect strategy:
 * 1. If the target itself has non-visible overflow on an axis where its
 *    scroll size exceeds its client size, it truncates its own content.
 * 2. Otherwise, walk parent elements; for each one whose computed overflow
 *    isn't `visible`, check whether the target's rect extends past it
 *    HORIZONTALLY. The vertical axis is deliberately not tested: a row
 *    scrolled part-way out of a list fits its own box, and treating that as
 *    clipped shows a tooltip that only repeats the visible label.
 * 3. Finally, treat the viewport edges as a clipping boundary.
 *
 * Limitation: this walks `parentElement`, not containing-block ancestors,
 * so it can over-report for `position: fixed` targets nested inside an
 * overflow-hidden container that doesn't actually clip them.
 */
export function clipsOwnContent(el: Element): boolean {
  // `<input>` and `<textarea>` always clip overflowing value/text regardless
  // of their computed overflow (which browsers typically report as `visible`).
  const intrinsicallyClips = el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement
  const cs = intrinsicallyClips
    ? null
    : getComputedStyle(el)
  const clipsX = intrinsicallyClips || isClippingOverflow(cs!.overflowX)
  const clipsY = intrinsicallyClips || isClippingOverflow(cs!.overflowY)
  if (clipsX && el.scrollWidth - el.clientWidth > CLIP_TOLERANCE_PX)
    return true
  if (clipsY && el.scrollHeight - el.clientHeight > CLIP_TOLERANCE_PX)
    return true
  return false
}

function isTargetClipped(target: Element): boolean {
  if (clipsOwnContent(target))
    return true
  const stack: Element[] = Array.from(target.children)
  while (stack.length > 0) {
    const el = stack.pop()!
    if (clipsOwnContent(el))
      return true
    for (const child of el.children)
      stack.push(child)
  }

  const rect = target.getBoundingClientRect()
  // Stop at <body>; the viewport check below covers <html> and the visual viewport.
  for (let ancestor = target.parentElement; ancestor && ancestor !== document.body; ancestor = ancestor.parentElement) {
    if (!clipsOverflow(ancestor))
      continue
    // Use the client box (border-inside, scrollbar-excluded) instead of the
    // bounding rect, so a target hidden behind the ancestor's scrollbar
    // still counts as clipped.
    //
    // The HORIZONTAL axis only. A container that deliberately runs past its
    // scroller (`DirectoryTree`'s `treeContainer` is `width: max-content`) hides
    // text that no ellipsis marks, and this walk is the only detector for it. The
    // vertical
    // axis carries no such case: a row scrolled half out of a list FITS its own
    // box, and reporting it as clipped shows a tooltip that repeats a label the
    // reader can already read.
    const ar = ancestor.getBoundingClientRect()
    const visibleLeft = ar.left + ancestor.clientLeft
    const visibleRight = visibleLeft + ancestor.clientWidth
    if (
      rect.left < visibleLeft - CLIP_TOLERANCE_PX
      || rect.right > visibleRight + CLIP_TOLERANCE_PX
    ) {
      return true
    }
  }

  // documentElement.clientWidth/Height excludes the page scrollbar, unlike
  // window.innerWidth/Height — the latter would over-include the scrollbar
  // and miss targets clipped by it at the viewport edge. Fall back to
  // innerWidth/Height when documentElement reports 0 (e.g. jsdom).
  const viewportWidth = document.documentElement.clientWidth || window.innerWidth
  const viewportHeight = document.documentElement.clientHeight || window.innerHeight
  return (
    rect.left < -CLIP_TOLERANCE_PX
    || rect.top < -CLIP_TOLERANCE_PX
    || rect.right > viewportWidth + CLIP_TOLERANCE_PX
    || rect.bottom > viewportHeight + CLIP_TOLERANCE_PX
  )
}

/**
 * Portal-based tooltip that escapes overflow:hidden containers.
 *
 * It renders tooltip content into document.body via a SolidJS Portal and
 * positions it with getBoundingClientRect(), so no ancestor with
 * `overflow: hidden` (sidebars, tiles, tab bars, etc.) clips it.
 *
 * Oat UI's built-in tooltip (`[data-tooltip]`) renders a popover, so it escapes
 * clipping too, but its script also copies a `title` into `aria-label`, which
 * is the harm that the next section describes. The app sets neither attribute.
 *
 * ## A DISABLED child
 *
 * It works on one, and that is the whole reason `title` is banned on a DOM
 * element (see the lint rule `leapmux/no-dom-title`). A `title` long
 * enough to state a reason BECOMES the control's accessible name, so a screen
 * reader announces the remedy where the label belongs and every by-name lookup
 * stops matching. Two mechanics carry the disabled case:
 *
 *   - The wrapper takes a real box, and the hover listeners sit on the wrapper
 *     AND on the target at the same time. A disabled control dispatches no
 *     pointer event of its own, and the wrapper is `display: contents`
 *     otherwise, which puts it outside the box tree and therefore outside the
 *     hit test. The box is reactive, because `disabled` moves while the tooltip
 *     is mounted -- a button is disabled while a request is in flight.
 *   - An offscreen description sits beside the wrapper and stays in
 *     `aria-describedby` for as long as the control is disabled. Nothing else
 *     can reach a screen-reader user there: a disabled control takes no focus,
 *     so `focusin` never fires and the tooltip can only ever open under a
 *     pointer. A caller that ALREADY states the reason on screen passes
 *     `describedBy` instead, and then this renders no copy of its own -- see
 *     that prop for why a second copy is worse than none.
 *
 * TWO predicates, not one, and the difference is which mechanism the control
 * uses. `:disabled` refuses pointer events, so it needs the box. `aria-disabled`
 * only LOOKS unavailable and still dispatches its own events, so it needs the
 * description and nothing else. An empty tooltip needs neither: with no text
 * and no content there is nothing a hover could open, so the wrapper stays
 * boxless and this component installs no observer.
 *
 * The description is PLAIN TEXT, so it comes from `text`. A `content`-only
 * tooltip on a disabled control has no description to give; pass `text`
 * alongside it.
 */
export function Tooltip(props: TooltipProps) {
  // Capture the reactive owner at setup. Tooltip's show/hide handlers run
  // from DOM event listeners (mouseenter, focusin, click), which are
  // outside any Solid reactive scope. When `show()` reads `props.content`,
  // the lazy JSX getter calls createComponent and the new computation has
  // no parent — it leaks. Re-entering this owner inside the event handlers
  // ensures any computations created during show/hide get parented to
  // the Tooltip and disposed when it unmounts.
  const tooltipOwner = getOwner()

  let triggerWrapperEl: HTMLSpanElement | undefined
  const [tooltipEl, setTooltipEl] = createSignal<HTMLDivElement | undefined>()
  const tooltipId = createUniqueId()
  const ownDescriptionId = `tooltip-desc-${tooltipId}`
  /** The element `aria-describedby` points at: the caller's, or our own. */
  const descriptionId = () => props.describedBy ?? ownDescriptionId
  /** Whether this component renders the offscreen copy itself. */
  const ownsDescription = () => !props.describedBy
  /** The accessible name this tooltip writes onto the target, if any. */
  const effectiveAriaLabel = () => (props.ariaLabel === true
    ? props.text
    : props.ariaLabel)
  /**
   * Whether the offscreen description says anything the NAME does not.
   *
   * An icon-only control passes its own name as `text` and asks for
   * `ariaLabel`, so the description below would repeat it: a screen reader then
   * announces "Move Up, button, unavailable, Move Up", and every lookup that
   * matches on that text resolves two elements. A description exists to state a
   * REASON the name does not carry, so it is only worth publishing when the two
   * strings differ.
   */
  const descriptionAddsMeaning = () => !!props.text && effectiveAriaLabel() !== props.text
  const [visible, setVisible] = createSignal(false)
  /**
   * The target presents itself as unavailable, by EITHER mechanism.
   *
   * It drives the offscreen description alone. A screen reader announces an
   * `aria-disabled` control as unavailable exactly as it announces a
   * `:disabled` one, so this component owes the reader the reason either way.
   */
  const [describedAsDisabled, setDescribedAsDisabled] = createSignal(false)
  /**
   * The target refuses pointer events, so the wrapper must take a box.
   *
   * The NARROWER predicate. An `aria-disabled` control still dispatches its own
   * pointer events, so it needs neither a box around it nor the listeners moved
   * -- and giving it one put an inert inline-flex box into whatever row it sits
   * in.
   */
  const [targetRefusesPointer, setTargetRefusesPointer] = createSignal(false)
  const [pos, setPos] = createSignal<TooltipPos>(UNPLACED)
  const placement = () => props.placement ?? 'above'
  const [targetEl, setTargetEl] = createSignal<TooltipTarget | undefined>()
  const timers = createTooltipTimers()
  let warnedInvalidChild = false

  /**
   * The visible body, built once per change rather than once per read.
   *
   * `content` is JSX passed as a prop, which Solid compiles to a lazy getter:
   * every read re-runs it and rebuilds the whole subtree. This component reads
   * it five times across one hover -- the observer effect below, `show`, the
   * `aria-describedby` effect, the `Show` condition and the portal -- so four
   * subtrees were built and thrown away. Worse, the ones built inside `show`
   * are parented to this component's owner, so they lived until the tooltip
   * unmounted and grew with every `mouseenter`. The memo makes each visible
   * read free and holds one instance. A content factory stays dormant until
   * `visible` becomes true, so an unopened tooltip creates no rich subtree.
   */
  const contentEl = createMemo(() => visible()
    ? (props.contentFactory?.() ?? props.content)
    : undefined)

  /** Whether this tooltip has anything to show. */
  const hasTooltipContent = () => Boolean(props.text || props.content !== undefined || props.contentFactory !== undefined)

  /**
   * Whether the wrapper takes a real box instead of `display: contents`.
   *
   * BOTH facts. A control that refuses pointer events needs the box so the
   * hover can be caught somewhere, and a tooltip with nothing to show has
   * nothing to catch a hover FOR -- so an empty tooltip on a disabled control
   * put an inert box into a dialog footer's flex row at rest and again for the
   * whole submit, for a tooltip that can never open.
   */
  const wrapperTakesBox = () => targetRefusesPointer() && hasTooltipContent()

  const resolveTargetEl = (): TooltipTarget | undefined => {
    const node = triggerWrapperEl?.firstElementChild
    if (!(node instanceof Element) || triggerWrapperEl?.childElementCount !== 1) {
      if (import.meta.env.DEV && !warnedInvalidChild) {
        warnedInvalidChild = true
        console.warn('Tooltip requires exactly one direct DOM element child.')
      }
      return undefined
    }
    return node as TooltipTarget
  }

  /** Dismiss this tooltip immediately. */
  const dismiss = () => {
    timers.clear()
    if (activeHide === dismiss) {
      activeHide = undefined
      // oxlint-disable-next-line no-use-before-define -- mutual recursion between dismiss and onPointerMove
      document.removeEventListener('pointermove', onPointerMove)
      setVisible(false)
    }
  }

  /**
   * Follow the target's disabled state for as long as this tooltip lives.
   *
   * An observer rather than a one-time read at mount: `disabled` is reactive at
   * nearly every call site -- a button is disabled while its request is in
   * flight, and Preferences disables Add Passkey the moment the hub's answer
   * lands. A read at mount would leave the wrapper boxless for a control that
   * became disabled a tick later, and the tooltip would then never open.
   *
   * The filter is what makes it cheap: an attribute observer with an explicit
   * `attributeFilter` costs nothing while those attributes do not change.
   */
  createEffect(() => {
    // The effect re-runs on targetEl, and its cleanup detaches the old target.
    const target = targetEl()
    // NOTHING TO SHOW, so nothing to observe. This is per INSTANCE, and the
    // instance count is not limited by the call sites: `ClippedText`,
    // `RelativeTime` and `IconButton` each render a Tooltip unconditionally, so
    // a busy chat screen holds hundreds and a virtualized list allocates and
    // disconnects one for each recycled row on the scroll path.
    if (!target || !hasTooltipContent()) {
      dismiss()
      setDescribedAsDisabled(false)
      setTargetRefusesPointer(false)
      return
    }
    const sync = () => {
      setDescribedAsDisabled(targetIsDisabled(target))
      setTargetRefusesPointer(targetRefusesPointerEvents(target))
    }
    sync()
    const observer = new MutationObserver(sync)
    observer.observe(target, {
      attributes: true,
      attributeFilter: ['disabled', 'aria-disabled'],
    })
    // The ENCLOSING control too, when the target is not one itself: a label
    // inside a button is disabled by that button, so watching only the label
    // would leave the description missing for as long as the control stays
    // disabled -- exactly the window the description exists to cover.
    const host = disablingHost(target)
    if (host && host !== target) {
      observer.observe(host, {
        attributes: true,
        attributeFilter: ['disabled', 'aria-disabled'],
      })
    }
    onCleanup(() => observer.disconnect())
  })

  const getTriggerRect = () => targetEl()?.getBoundingClientRect()

  /**
   * Global pointermove handler active while the tooltip is visible.
   * Hides the tooltip when the pointer leaves the trigger bounds,
   * working around unreliable mouseleave on display:contents elements.
   */
  const onPointerMove = (e: PointerEvent) => {
    const target = targetEl()
    if (isElementFocused(target))
      return
    const rect = getTriggerRect()
    if (!rect) {
      dismiss()
      return
    }
    const { clientX: x, clientY: y } = e
    if (isOutsideHoverRect(x, y, rect)) {
      dismiss()
    }
  }

  /** Show the tooltip now, if it has content and passes the clip test. */
  const present = () => {
    // Recheck at fire time: a hold can start after `show` armed the delay.
    if (holdIsOverMenu() || touchReleaseOpensMenu())
      return
    const target = targetEl()
    const rect = target?.getBoundingClientRect()
    if (!target || !rect)
      return

    // Dismiss any other visible tooltip first.
    if (activeHide !== dismiss)
      activeHide?.()
    activeHide = dismiss

    setPos(unclampedTooltipPos(rect, placement()))
    setVisible(true)

    // Start watching pointer position as a fallback for mouseleave.
    document.addEventListener('pointermove', onPointerMove)

    // Clamp to viewport after the tooltip renders.
    schedulePositionClamp(tooltipEl, rect, placement(), setPos)
  }

  // Reposition the top-layer tooltip when the visual viewport resizes, scrolls,
  // or updates `--vvh`/`--vv-shift` (after `useVisualViewportInset` runs in phase 1).
  createEffect(() => {
    if (!visible())
      return
    const unsubscribe = subscribeVisualViewport(() => {
      const target = targetEl()
      if (!target || !target.isConnected) {
        dismiss()
        return
      }
      const rect = target.getBoundingClientRect()
      const el = tooltipEl()
      if (el && el.isConnected)
        setPos(computeClampedTooltipPos(el, rect, placement()))
      else
        setPos(unclampedTooltipPos(rect, placement()))
    })
    onCleanup(unsubscribe)
  })

  // Re-clamp when async tooltip content (such as worker-rendered Markdown) changes
  // the popover height after initial mount, so a flipped tooltip never overlaps its trigger.
  createEffect(() => {
    const el = tooltipEl()
    if (!visible() || !el || typeof ResizeObserver === 'undefined')
      return
    const observer = new ResizeObserver(() => {
      const target = targetEl()
      if (!target || !target.isConnected || !el.isConnected)
        return
      const next = computeClampedTooltipPos(el, target.getBoundingClientRect(), placement())
      setPos(prev => (isSameTooltipPos(prev, next)
        ? prev
        : next))
    })
    observer.observe(el)
    onCleanup(() => observer.disconnect())
  })

  const show = () => {
    const target = targetEl()
    if (!target || !hasTooltipContent())
      return
    const eligible = () => props.showWhen !== 'clipped' || isTargetClipped(target)
    timers.scheduleShow(target, eligible, present)
  }

  const hide = () => {
    timers.scheduleHide(dismiss)
  }

  onMount(() => {
    setTargetEl(resolveTargetEl())
  })

  createEffect(() => {
    const target = targetEl()
    if (!target)
      return
    // BOTH elements, always, and never one chosen from the disabled state.
    //
    // The target carries the ordinary case. The wrapper carries the control the
    // browser refuses to dispatch to, which dispatches no pointer event of its
    // own -- the effect below gives the wrapper a box for exactly that. Every
    // handler is idempotent, so the pair that a bubbling `focusin` or `click`
    // delivers twice costs one cleared timer.
    //
    // Choosing ONE host made the disabled state a dependency of this effect,
    // and a flip while the pointer already rested on the control re-hosted the
    // listeners with no new `mouseenter` behind them: that hover's tooltip
    // never opened. Listening on both removes the re-hosting rather than
    // ordering it.
    //
    // The RECT still comes from the target either way, so the tooltip points at
    // the control rather than at the box around it.
    const listenEls: Element[] = triggerWrapperEl
      ? [triggerWrapperEl, target]
      : [target]

    // Re-establish the Tooltip's reactive owner inside the event listener
    // callbacks. Without this, reading `props.content` (a lazy JSX getter)
    // from inside `show()` calls createComponent without a parent owner —
    // the resulting Solid computation never gets disposed and accumulates
    // across every tooltip-show. See the corresponding comment near the
    // owner capture at the top of this component.
    const wrapInOwner = (fn: () => void): (() => void) =>
      tooltipOwner
        ? () => { runWithOwner(tooltipOwner, fn) }
        : fn
    // A long-press menu is up, or its release just fired a compatibility
    // mouseenter. Presenting now would stack the tooltip above the menu.
    //
    // A NAMED function, like the two handlers below it. `show` reads
    // `props.text` and `props.content`, and an inline function expression
    // carrying those reads into a call that `solid/reactivity` cannot follow --
    // `wrapInOwner` is a plain local helper, not a tracked scope. The lint rule
    // reports it as reactivity that will be ignored. The reads are correct
    // here, because the wrapped result IS an event handler, so the fix is to
    // let the rule see a reference rather than to silence it.
    const showUnlessMenuOwnsPress = () => {
      if (holdIsOverMenu() || touchReleaseOpensMenu())
        return
      show()
    }
    const showOnFocus = () => {
      if (suppressFocusTooltip)
        return
      showUnlessMenuOwnsPress()
    }
    const handleShow = wrapInOwner(showUnlessMenuOwnsPress)
    const handleFocusIn = wrapInOwner(showOnFocus)
    const handleHide = wrapInOwner(hide)
    const handleLeave = (event: Event) => {
      handleHide()
      // Returning to the enclosing row does not fire another mouseenter on it.
      if (!(event instanceof MouseEvent))
        return
      const next = event.relatedTarget
      if (!(next instanceof Node))
        return
      for (let el = target.parentElement; el; el = el.parentElement) {
        if (el.contains(next))
          hoverTriggers.get(el)?.()
      }
    }
    const resumeHover = () => {
      if (!visible() && !timers.hasShowTimer())
        handleShow()
    }
    hoverTriggers.set(target, resumeHover)
    // Clicking (or activating via Space/Enter) means that the user takes an
    // action — dismiss immediately so the tooltip doesn't linger over a
    // menu or state change. `click` fires for both mouse and keyboard.
    const handleDismiss = wrapInOwner(dismiss)

    for (const el of listenEls) {
      el.addEventListener('mouseenter', handleShow)
      el.addEventListener('mouseleave', handleLeave)
      el.addEventListener('focusin', handleFocusIn)
      el.addEventListener('focusout', handleHide)
      el.addEventListener('click', handleDismiss)
    }

    onCleanup(() => {
      hoverTriggers.delete(target)
      for (const el of listenEls) {
        el.removeEventListener('mouseenter', handleShow)
        el.removeEventListener('mouseleave', handleLeave)
        el.removeEventListener('focusin', handleFocusIn)
        el.removeEventListener('focusout', handleHide)
        el.removeEventListener('click', handleDismiss)
      }
    })
  })

  createEffect(() => {
    const target = targetEl()
    if (!target)
      return

    let ownIds: string[] = []
    const syncDescribedBy = (nextOwn: string[]) => {
      const prevSet = new Set(ownIds)
      const current = (target.getAttribute('aria-describedby') ?? '')
        .split(WHITESPACE_RE)
        .filter(id => Boolean(id) && !prevSet.has(id))
      for (const id of nextOwn) {
        if (!current.includes(id))
          current.push(id)
      }
      ownIds = nextOwn
      if (current.length > 0)
        target.setAttribute('aria-describedby', current.join(' '))
      else
        target.removeAttribute('aria-describedby')
    }

    createEffect(() => {
      const nextOwn: string[] = []
      // The offscreen description, for as long as the control is disabled. It
      // is the only route to a screen-reader user there, so it does NOT wait
      // for the tooltip to open -- nothing can open it without a pointer.
      if (describedAsDisabled() && descriptionAddsMeaning())
        nextOwn.push(descriptionId())
      if (visible() && hasTooltipContent())
        nextOwn.push(`tooltip-${tooltipId}`)
      syncDescribedBy(nextOwn)
    })

    onCleanup(() => {
      syncDescribedBy([])
    })
  })

  // The target owns its name. Without a name of the tooltip, this must not touch the attribute: the target can change
  // its own name later, also in the flush of the first render.
  createEffect(() => {
    const [target, name] = [targetEl(), effectiveAriaLabel()]
    if (!target || !name)
      return
    const ownName = target.getAttribute('aria-label')
    target.setAttribute('aria-label', name)
    onCleanup(() => {
      if (ownName != null)
        target.setAttribute('aria-label', ownName)
      else
        target.removeAttribute('aria-label')
    })
  })

  onCleanup(dismiss)

  return (
    <>
      <span
        ref={(el) => {
          triggerWrapperEl = el
        }}
        // `display: contents` everywhere it can be, so the wrapper adds no box
        // to any layout that did not ask for one. A child that REFUSES POINTER
        // EVENTS forces the exception, and only while this tooltip has
        // something to show: a boxless element is not in the hit test, so it
        // would never see the pointer that the child itself refuses.
        // `inline-flex` hugs the child and stays one item of whatever row it
        // sits in.
        style={{
          display: wrapperTakesBox()
            ? 'inline-flex'
            : 'contents',
        }}
        // The wrapper is the HIT-TEST TARGET whenever it takes a box, because
        // the child that forced the box dispatches no pointer event of its own.
        // A pointer guard that decides "this press belongs to an embedded
        // control" by walking up from `event.target` therefore lands on this
        // span and finds no control above it. The attribute is what those
        // guards match; see EMBEDDED_UI_SELECTOR in `~/lib/dragActivators.ts`.
        data-tooltip-box={wrapperTakesBox()
          ? ''
          : undefined}
      >
        {props.children}
      </span>
      <Show when={describedAsDisabled() && descriptionAddsMeaning() && ownsDescription()}>
        <span id={ownDescriptionId} class={srOnly}>{props.text}</span>
      </Show>
      <Show when={visible() && hasTooltipContent()}>
        <TooltipPopover
          id={`tooltip-${tooltipId}`}
          pos={pos()}
          onMountEl={setTooltipEl}
        >
          {contentEl() ?? props.text}
        </TooltipPopover>
      </Show>
    </>
  )
}

export type AnchoredTooltipDismissReason = 'click' | 'dismiss'

export interface AnchoredTooltipOptions {
  /** Called whenever the tooltip dismisses itself internally (click/auxclick, hover exit, hide timer, or another tooltip taking over). */
  onDismiss?: ((reason: AnchoredTooltipDismissReason) => void) | undefined
}

export interface AnchoredTooltipHandle {
  /** Anchor the tooltip to `target` with static text or a reactive text accessor. */
  show: (target: Element, text: string | (() => string | undefined)) => void
  /** Hide after HIDE_DELAY_MS; calling `show` on the same target before it elapses cancels the hide. */
  hide: () => void
  /** Hide immediately, clearing timers, listeners, active anchor, and `aria-describedby`. */
  dismiss: () => void
  /** Currently active or hiding anchor element, or undefined when dismissed. */
  activeTarget: () => Element | undefined
  /** Top-layer popover portal rendered while visible. */
  Popover: () => JSX.Element
}

interface AnchoredState {
  target: Element
  getText: () => string | undefined
}

/**
 * Imperative delegated tooltip anchored to a tracked DOM element (for example
 * spans inside raw HTML rendered via `cachedInnerHtml`). Shares the timing,
 * single-active-tooltip coordination, top-layer popover, viewport clamping, and
 * `aria-describedby` contract of {@link Tooltip}.
 */
export function createAnchoredTooltip(options?: AnchoredTooltipOptions): AnchoredTooltipHandle {
  const tooltipId = createUniqueId()
  const domId = `tooltip-${tooltipId}`
  const [visible, setVisible] = createSignal(false)
  const [pos, setPos] = createSignal<TooltipPos>(UNPLACED)
  const [anchor, setAnchor] = createSignal<AnchoredState | undefined>(undefined)
  const [displayText, setDisplayText] = createSignal('')
  const timers = createTooltipTimers()

  let tooltipEl: HTMLDivElement | undefined
  let hiding = false
  let pointerMoveListening = false
  let describedTarget: Element | undefined
  let originalDescribedBy: string | null = null

  const detachDescribedBy = () => {
    if (!describedTarget)
      return
    if (originalDescribedBy != null)
      describedTarget.setAttribute('aria-describedby', originalDescribedBy)
    else
      describedTarget.removeAttribute('aria-describedby')
    describedTarget = undefined
    originalDescribedBy = null
  }

  const attachDescribedBy = (target: Element) => {
    if (describedTarget === target)
      return
    detachDescribedBy()
    describedTarget = target
    originalDescribedBy = target.getAttribute('aria-describedby')
    const tokens = (originalDescribedBy ?? '')
      .split(WHITESPACE_RE)
      .filter(Boolean)
      .filter(id => id !== domId)
    tokens.push(domId)
    target.setAttribute('aria-describedby', tokens.join(' '))
  }

  const hideNow = () => {
    timers.clear()
    hiding = false
    detachDescribedBy()
    if (pointerMoveListening) {
      pointerMoveListening = false
      // oxlint-disable-next-line no-use-before-define -- mutual recursion between hideNow and onPointerMove
      document.removeEventListener('pointermove', onPointerMove)
    }
    // oxlint-disable-next-line no-use-before-define -- activeHide points at dismissFromSingleton
    if (activeHide === dismissFromSingleton)
      activeHide = undefined
    setVisible(false)
  }

  const dismiss = () => {
    hideNow()
    setAnchor(undefined)
    setDisplayText('')
  }

  const dismissInternal = (reason: AnchoredTooltipDismissReason) => {
    const hadAnchor = untrack(anchor) !== undefined
    dismiss()
    if (hadAnchor)
      options?.onDismiss?.(reason)
  }

  const dismissFromSingleton = () => dismissInternal('dismiss')

  const onPointerMove = (e: PointerEvent) => {
    const current = untrack(anchor)
    if (!current?.target.isConnected) {
      dismissInternal('dismiss')
      return
    }
    if (isElementFocused(current.target))
      return
    if (isOutsideHoverRect(e.clientX, e.clientY, current.target.getBoundingClientRect()))
      dismissInternal('dismiss')
  }

  const present = () => {
    if (holdIsOverMenu() || touchReleaseOpensMenu())
      return
    const current = untrack(anchor)
    const text = current
      ? untrack(current.getText)
      : ''
    if (!current || !current.target.isConnected || !text)
      return

    const rect = current.target.getBoundingClientRect()
    activeHide?.()
    activeHide = dismissFromSingleton
    attachDescribedBy(current.target)
    setDisplayText(text)
    setPos(positionAboveRect(rect))
    setVisible(true)
    if (!pointerMoveListening) {
      pointerMoveListening = true
      document.addEventListener('pointermove', onPointerMove)
    }
    schedulePositionClamp(() => tooltipEl, rect, 'above', setPos)
  }

  // Reposition the top-layer tooltip when the visual viewport shifts while open.
  createEffect(() => {
    if (!visible())
      return
    const unsubscribe = subscribeVisualViewport(() => {
      const current = untrack(anchor)
      if (!current || !current.target.isConnected) {
        dismissInternal('dismiss')
        return
      }
      const rect = current.target.getBoundingClientRect()
      if (tooltipEl && tooltipEl.isConnected)
        setPos(computeClampedTooltipPos(tooltipEl, rect, 'above'))
      else
        setPos(positionAboveRect(rect))
    })
    onCleanup(unsubscribe)
  })

  const show = (target: Element, text: string | (() => string | undefined)) => {
    if (!target.isConnected) {
      dismiss()
      return
    }
    const getText = typeof text === 'function'
      ? text
      : () => text
    const current = untrack(anchor)
    if (current && current.target === target) {
      if (hiding) {
        timers.clear()
        hiding = false
        setAnchor({ target, getText })
        return
      }
      if (current.getText !== getText)
        setAnchor({ target, getText })
      return
    }
    hideNow()
    setDisplayText('')
    setAnchor({ target, getText })
  }

  const hide = () => {
    const current = untrack(anchor)
    if (!untrack(visible) || !current || !current.target.isConnected) {
      dismiss()
      return
    }
    if (hiding)
      return
    hiding = true
    timers.scheduleHide(() => dismissInternal('dismiss'))
  }

  // Match Tooltip's click dismissal (plus auxclick for middle-click link activation)
  // so clicking, middle-clicking, or drag-selecting on the active anchor hides the
  // tooltip immediately instead of lingering over a selection or dialog.
  createEffect(() => {
    const target = anchor()?.target
    if (!target)
      return
    const handleActivate = () => dismissInternal('click')
    target.addEventListener('click', handleActivate)
    target.addEventListener('auxclick', handleActivate)
    onCleanup(() => {
      target.removeEventListener('click', handleActivate)
      target.removeEventListener('auxclick', handleActivate)
    })
  })

  createEffect(() => {
    const current = anchor()
    if (!current || hiding)
      return
    const { target, getText } = current
    const text = getText() || ''
    if (!target.isConnected) {
      dismissInternal('dismiss')
      return
    }
    if (!text) {
      if (untrack(visible))
        hideNow()
      else
        timers.clear()
      return
    }
    setDisplayText(text)
    if (untrack(visible)) {
      schedulePositionClamp(() => tooltipEl, target.getBoundingClientRect(), 'above', setPos)
    }
    else if (!timers.hasShowTimer()) {
      const eligible = () => Boolean(displayText())
      timers.scheduleShow(target, eligible, present)
    }
  })

  onCleanup(dismiss)

  const Popover = (): JSX.Element => (
    <Show when={visible() && Boolean(displayText())}>
      <TooltipPopover
        id={domId}
        pos={pos()}
        onMountEl={(el) => { tooltipEl = el }}
      >
        {displayText()}
      </TooltipPopover>
    </Show>
  )

  return {
    show,
    hide,
    dismiss,
    activeTarget: () => untrack(anchor)?.target,
    Popover,
  }
}
