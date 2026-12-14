import type { Accessor } from 'solid-js'
import { createRenderEffect, createSignal, onCleanup, onMount, untrack } from 'solid-js'
import { createOwnedTimers } from '~/lib/ownedTimers'
import { prefersReducedMotion } from '~/lib/prefersReducedMotion'
import { SLIDE_PANEL_DURATION_MS, SLIDE_PANEL_EXIT_BUFFER_MS } from '~/styles/slidePanel'

export interface CreateSlidePanelOptions {
  /** Whether the surface is logically open. */
  open: () => boolean
  /**
   * Whether closing keeps `present()` true while the exit slide runs.
   * Defaults to `true`. Pass `() => false` when the host owns mounting
   * (such as `QuakeTerminalPanel`) or when the surface is not sliding
   * (such as desktop `ChatOutline` panel or an inactive tab).
   */
  animateExit?: () => boolean
  /**
   * Slide duration in milliseconds for the fallback exit timer when
   * `transitionend` never fires. Defaults to `SLIDE_PANEL_DURATION_MS`.
   */
  durationMs?: () => number
}

export interface SlidePanelController {
  /**
   * Whether the sliding content should stay mounted.
   * Becomes `true` synchronously when `open()` becomes `true`, and flips to
   * `false` once the close `transform` transition ends (or immediately when
   * exit animation is disabled, duration is zero, or reduced motion is preferred).
   */
  present: Accessor<boolean>
  /**
   * Whether the panel should carry its visually open CSS state (`transform: none`).
   * Starts `false` on each newly attached element until `panelRef` forces layout
   * in `onMount`, so the first open of an element slides in instead of popping.
   */
  isOpen: Accessor<boolean>
  /**
   * Ref callback for the sliding panel element.
   * Forces layout of the initial closed state in `onMount`, arms the slide, and
   * keeps the `inert` and `aria-hidden` attributes synchronized with logical `open()`.
   */
  panelRef: (el: HTMLElement) => void
  /**
   * `transitionend` handler for the sliding panel element.
   * Ends exit retention immediately when the panel's `transform` transition finishes.
   */
  onTransitionEnd: (event: TransitionEvent) => void
}

/**
 * Shared slide-down/up lifecycle for overlay panels and mobile sheets:
 * first-slide layout arming, `inert` attribute synchronization, and exit
 * retention until `transform` `transitionend` (with a reduced-motion bypass
 * and fallback timer).
 */
export function createSlidePanel(options: CreateSlidePanelOptions): SlidePanelController {
  const animateExit = () => options.animateExit?.() ?? true
  const durationMs = () => options.durationMs?.() ?? SLIDE_PANEL_DURATION_MS

  const [present, setPresent] = createSignal(untrack(options.open))
  const [armed, setArmed] = createSignal(false)
  let panelEl: HTMLElement | undefined
  const timers = createOwnedTimers()

  createRenderEffect(() => {
    timers.clear()
    if (options.open()) {
      setPresent(true)
      return
    }
    if (!untrack(present))
      return
    const ms = animateExit() && !prefersReducedMotion()
      ? durationMs()
      : 0
    if (ms <= 0) {
      setPresent(false)
      return
    }
    timers.after(ms + SLIDE_PANEL_EXIT_BUFFER_MS, () => {
      if (!untrack(options.open))
        setPresent(false)
    })
  })

  const isOpen = () => armed() && options.open()

  const panelRef = (el: HTMLElement) => {
    panelEl = el
    // Write `inert` and `aria-hidden` as attributes (engines without
    // `HTMLElement.prototype.inert` drop the property silently). Drive both
    // from logical `open()` rather than `isOpen()` so focus calls inside a
    // consumer's `onMount` never target an `inert` element during the
    // same-task layout probe, and assistive tech hides closing/closed panels.
    createRenderEffect(() => {
      if (options.open()) {
        el.removeAttribute('inert')
        el.removeAttribute('aria-hidden')
      }
      else {
        el.setAttribute('inert', '')
        el.setAttribute('aria-hidden', 'true')
      }
    })
    onMount(() => {
      void el.offsetHeight
      setArmed(true)
    })
    onCleanup(() => {
      if (panelEl === el)
        panelEl = undefined
      setArmed(false)
    })
  }

  const onTransitionEnd = (event: TransitionEvent) => {
    if (event.target !== event.currentTarget || event.propertyName !== 'transform')
      return
    if (panelEl && event.target !== panelEl)
      return
    if (untrack(options.open))
      return
    timers.clear()
    setPresent(false)
  }

  return {
    present,
    isOpen,
    panelRef,
    onTransitionEnd,
  }
}
