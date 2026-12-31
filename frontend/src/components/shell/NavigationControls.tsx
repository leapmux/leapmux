import type { Component } from 'solid-js'
import type { ResolvedNavigationHistoryList } from './useNavigationHistory'
import ArrowLeft from 'lucide-solid/icons/arrow-left'
import ArrowRight from 'lucide-solid/icons/arrow-right'
import { createEffect, createSignal, on, onCleanup } from 'solid-js'
import { PRESS_SLOP_PX } from '~/components/common/contextMenuGesture'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { optionalProp } from '~/lib/optionalProp'
import { shortcutHint } from '~/lib/shortcuts/display'
import * as styles from './NavigationControls.css'
import { NavigationHistoryPopover } from './NavigationHistoryPopover'

export const PRIMARY_HOLD_MS = 375
export { PRESS_SLOP_PX }

export interface NavigationControlsProps {
  canGoBack: () => boolean
  canGoForward: () => boolean
  backLabel?: (() => string | undefined) | undefined
  forwardLabel?: (() => string | undefined) | undefined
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

  const canStep = (dir: Direction) => (dir === 'back' ? props.canGoBack() : props.canGoForward())
  const isAriaDisabled = (dir: Direction) => hasAnyHistory() && !canStep(dir)

  const tooltipFor = (dir: Direction) => {
    const base = dir === 'back' ? 'Go Back' : 'Go Forward'
    const commandId = dir === 'back' ? 'app.goBack' : 'app.goForward'
    if (!canStep(dir))
      return shortcutHint(base, commandId)
    const label = dir === 'back' ? props.backLabel?.() : props.forwardLabel?.()
    return shortcutHint(label ? `${base} to ${label}` : base, commandId)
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
    if (canStep(dir)) {
      if (dir === 'back')
        props.onBack()
      else
        props.onForward()
    }
  }

  const renderDirectionButton = (dir: Direction) => {
    const isBack = dir === 'back'
    const getEl = () => (isBack ? backButtonEl : forwardButtonEl)
    return (
      <IconButton
        ref={el => (isBack ? (backButtonEl = el) : (forwardButtonEl = el))}
        icon={isBack ? ArrowLeft : ArrowRight}
        iconSize="lg"
        size="md"
        state={hasAnyHistory() ? IconButtonState.Enabled : IconButtonState.Disabled}
        {...optionalProp('class', isAriaDisabled(dir) ? styles.ariaDisabledArrow : undefined)}
        aria-disabled={isAriaDisabled(dir) ? 'true' : undefined}
        title={tooltipFor(dir)}
        aria-label={isBack ? 'Go Back' : 'Go Forward'}
        data-testid={isBack ? 'nav-back-button' : 'nav-forward-button'}
        onClick={() => handleClick(dir)}
        onContextMenu={e => handleContextMenu(e, getEl())}
        onPointerDown={e => handlePointerDown(e, dir, getEl())}
      />
    )
  }

  return (
    <div class={styles.navGroup}>
      {renderDirectionButton('back')}
      {renderDirectionButton('forward')}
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
