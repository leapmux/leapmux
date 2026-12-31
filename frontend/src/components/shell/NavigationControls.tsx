import type { Component } from 'solid-js'
import type { ResolvedNavigationHistoryList } from './useNavigationHistory'
import ArrowLeft from 'lucide-solid/icons/arrow-left'
import ArrowRight from 'lucide-solid/icons/arrow-right'
import { createEffect, createSignal, on, onCleanup } from 'solid-js'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { optionalProp } from '~/lib/optionalProp'
import { shortcutHint } from '~/lib/shortcuts/display'
import * as styles from './NavigationControls.css'
import { NavigationHistoryPopover } from './NavigationHistoryPopover'

export const PRIMARY_HOLD_MS = 375
export const PRESS_SLOP_PX = 8

export interface NavigationControlsProps {
  canGoBack: () => boolean
  canGoForward: () => boolean
  backLabel: () => string | undefined
  forwardLabel: () => string | undefined
  onBack: () => void
  onForward: () => void
  entries: () => ResolvedNavigationHistoryList
  onJumpToVisit: (visitId: string) => void
  popoverOpenRequest?: (() => number) | undefined
}

type Direction = 'back' | 'forward'

/**
 * Permanent two-button Back/Forward cluster rendered in `CustomTitlebar`.
 *
 * Clicking steps history. Right-clicking or holding the primary mouse button
 * for 375 ms opens the frosted `NavigationHistoryPopover` (including on an
 * `aria-disabled` boundary arrow when history exists in the opposite direction).
 */
export const NavigationControls: Component<NavigationControlsProps> = (props) => {
  const [popoverOpen, setPopoverOpen] = createSignal(false)
  const [popoverAnchor, setPopoverAnchor] = createSignal<HTMLElement | undefined>(undefined)
  const [popoverHoldOpen, setPopoverHoldOpen] = createSignal(false)

  let backButtonEl: HTMLButtonElement | undefined
  let forwardButtonEl: HTMLButtonElement | undefined
  let suppressClickFor: Direction | null = null
  let clearSuppressTimer: ReturnType<typeof setTimeout> | undefined
  let activeHoldCleanup: (() => void) | undefined

  const clearActiveHold = () => {
    activeHoldCleanup?.()
    activeHoldCleanup = undefined
  }

  onCleanup(() => {
    clearActiveHold()
    if (clearSuppressTimer !== undefined) {
      clearTimeout(clearSuppressTimer)
      clearSuppressTimer = undefined
    }
  })

  createEffect(on(() => props.popoverOpenRequest?.(), (count) => {
    if (!count)
      return
    setPopoverHoldOpen(false)
    setPopoverAnchor(backButtonEl ?? forwardButtonEl)
    setPopoverOpen(true)
  }, { defer: true }))

  const hasAnyHistory = () => props.canGoBack() || props.canGoForward()

  const backAriaDisabled = () => hasAnyHistory() && !props.canGoBack()
  const forwardAriaDisabled = () => hasAnyHistory() && !props.canGoForward()

  const backTooltip = () => {
    if (!props.canGoBack())
      return shortcutHint('Go Back', 'app.goBack')
    const label = props.backLabel()
    return shortcutHint(label ? `Go Back to ${label}` : 'Go Back', 'app.goBack')
  }

  const forwardTooltip = () => {
    if (!props.canGoForward())
      return shortcutHint('Go Forward', 'app.goForward')
    const label = props.forwardLabel()
    return shortcutHint(label ? `Go Forward to ${label}` : 'Go Forward', 'app.goForward')
  }

  const openPopover = (anchor: HTMLElement | undefined, holdOpen: boolean) => {
    if (!anchor)
      return
    setPopoverHoldOpen(holdOpen)
    setPopoverAnchor(anchor)
    setPopoverOpen(true)
  }

  const handleOpenChange = (open: boolean) => {
    setPopoverOpen(open)
    if (!open)
      setPopoverHoldOpen(false)
  }

  const handleContextMenu = (e: MouseEvent, el: HTMLButtonElement | undefined) => {
    if (!hasAnyHistory())
      return
    e.preventDefault()
    clearActiveHold()
    openPopover(el ?? (e.currentTarget instanceof HTMLElement ? e.currentTarget : undefined), false)
  }

  const handlePointerDown = (e: PointerEvent, dir: Direction, el: HTMLButtonElement | undefined) => {
    if (e.button !== 0 || !hasAnyHistory())
      return
    clearActiveHold()
    const anchor = el ?? (e.currentTarget instanceof HTMLElement ? e.currentTarget : undefined)
    const startX = e.clientX
    const startY = e.clientY
    let opened = false

    let holdTimer: ReturnType<typeof setTimeout> | undefined = setTimeout(() => {
      holdTimer = undefined
      opened = true
      suppressClickFor = dir
      openPopover(anchor, true)
    }, PRIMARY_HOLD_MS)

    const cleanup = () => {
      if (holdTimer !== undefined) {
        clearTimeout(holdTimer)
        holdTimer = undefined
      }
      window.removeEventListener('pointermove', onPointerMove, true)
      window.removeEventListener('pointerup', onPointerEnd, true)
      window.removeEventListener('pointercancel', onPointerEnd, true)
      if (activeHoldCleanup === cleanup)
        activeHoldCleanup = undefined
    }

    function onPointerMove(mv: PointerEvent) {
      if (opened)
        return
      if (Math.hypot(mv.clientX - startX, mv.clientY - startY) > PRESS_SLOP_PX)
        cleanup()
    }

    function onPointerEnd() {
      cleanup()
      if (opened) {
        // Clear the trailing click suppression on the next tick in case the
        // pointer lifted outside the button and no click event fired on it.
        if (clearSuppressTimer !== undefined)
          clearTimeout(clearSuppressTimer)
        clearSuppressTimer = setTimeout(() => {
          clearSuppressTimer = undefined
          if (suppressClickFor === dir)
            suppressClickFor = null
        }, 0)
      }
    }

    window.addEventListener('pointermove', onPointerMove, true)
    window.addEventListener('pointerup', onPointerEnd, true)
    window.addEventListener('pointercancel', onPointerEnd, true)
    activeHoldCleanup = cleanup
  }

  const handleClick = (dir: Direction) => {
    if (suppressClickFor === dir) {
      suppressClickFor = null
      return
    }
    if (dir === 'back') {
      if (props.canGoBack())
        props.onBack()
    }
    else if (props.canGoForward()) {
      props.onForward()
    }
  }

  return (
    <div class={styles.navGroup}>
      <IconButton
        ref={el => (backButtonEl = el)}
        icon={ArrowLeft}
        iconSize="lg"
        size="md"
        state={hasAnyHistory() ? IconButtonState.Enabled : IconButtonState.Disabled}
        {...optionalProp('class', backAriaDisabled() ? styles.ariaDisabledArrow : undefined)}
        aria-disabled={backAriaDisabled() ? 'true' : undefined}
        title={backTooltip()}
        aria-label="Go Back"
        data-testid="nav-back-button"
        onClick={() => handleClick('back')}
        onContextMenu={e => handleContextMenu(e, backButtonEl)}
        onPointerDown={e => handlePointerDown(e, 'back', backButtonEl)}
      />
      <IconButton
        ref={el => (forwardButtonEl = el)}
        icon={ArrowRight}
        iconSize="lg"
        size="md"
        state={hasAnyHistory() ? IconButtonState.Enabled : IconButtonState.Disabled}
        {...optionalProp('class', forwardAriaDisabled() ? styles.ariaDisabledArrow : undefined)}
        aria-disabled={forwardAriaDisabled() ? 'true' : undefined}
        title={forwardTooltip()}
        aria-label="Go Forward"
        data-testid="nav-forward-button"
        onClick={() => handleClick('forward')}
        onContextMenu={e => handleContextMenu(e, forwardButtonEl)}
        onPointerDown={e => handlePointerDown(e, 'forward', forwardButtonEl)}
      />
      <NavigationHistoryPopover
        open={popoverOpen()}
        onOpenChange={handleOpenChange}
        anchor={popoverAnchor()}
        entries={props.entries}
        onJumpToVisit={props.onJumpToVisit}
        holdOpen={popoverHoldOpen()}
      />
    </div>
  )
}
