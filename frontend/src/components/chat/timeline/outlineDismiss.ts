import type { OutlineCloseOptions } from './createChatTimeline'
import { createEffect, onCleanup } from 'solid-js'
import { isImeKeyEvent } from '~/lib/imeKeyEvent'
import { createOwnedTimers } from '~/lib/ownedTimers'
import { isEventInside, isPointerReleaseInside } from './createChatTimeline'

export interface OutlineDismissDeps {
  sectionEl: () => HTMLElement | undefined
  scrimEl: () => HTMLElement | undefined
  /** Whether light-dismiss listeners are active. Defaults to `() => true`. */
  active?: () => boolean
  onClose: (options?: OutlineCloseOptions) => void
}

export interface OutlineDismissController {
  onKeyDown: (event: KeyboardEvent) => void
  onFocusOut: (event: FocusEvent) => void
  onScrimClick: () => void
}

/**
 * Own light-dismissal for the chat outline surface: outside pointerdown and focusin
 * in document capture phase, sheet scrim press tracking (absorbing primary click-through
 * while still dismissing non-primary presses, drag-off, cancel, contextmenu, and blur),
 * Escape, and Tab leaving the document.
 */
export function createOutlineDismiss(deps: OutlineDismissDeps): OutlineDismissController {
  const timers = createOwnedTimers()
  const isActive = () => deps.active?.() ?? true
  let detachScrimPress: (() => void) | undefined
  let cancelPendingTab: (() => void) | undefined

  const dismissOutside = () => {
    deps.onClose({ restoreFocus: false })
  }

  const clearPendingTab = () => {
    cancelPendingTab?.()
    cancelPendingTab = undefined
  }

  const trackScrimPress = (pointerId: number) => {
    detachScrimPress?.()
    const controller = new AbortController()

    const cleanup = () => {
      controller.abort()
      if (detachScrimPress === cleanup)
        detachScrimPress = undefined
    }

    const dismiss = () => {
      cleanup()
      dismissOutside()
    }

    window.addEventListener('pointerup', (event: PointerEvent) => {
      if (event.pointerId !== pointerId)
        return
      if (!isPointerReleaseInside(deps.scrimEl(), event))
        dismiss()
    }, { capture: true, signal: controller.signal })

    window.addEventListener('pointercancel', (event: PointerEvent) => {
      if (event.pointerId !== pointerId)
        return
      dismiss()
    }, { capture: true, signal: controller.signal })

    window.addEventListener('contextmenu', dismiss, { capture: true, signal: controller.signal })
    window.addEventListener('blur', dismiss, { signal: controller.signal })

    detachScrimPress = cleanup
  }

  const onDocumentPointerDown = (event: PointerEvent) => {
    clearPendingTab()
    if (isEventInside(deps.sectionEl(), event))
      return
    if (isEventInside(deps.scrimEl(), event)) {
      // Keep the sheet scrim mounted through a primary press so its click
      // handler absorbs click-through to the transcript beneath.
      if (!event.isPrimary || event.button !== 0) {
        dismissOutside()
        return
      }
      trackScrimPress(event.pointerId)
      return
    }
    dismissOutside()
  }

  const onDocumentFocusIn = (event: FocusEvent) => {
    clearPendingTab()
    if (isEventInside(deps.sectionEl(), event))
      return
    dismissOutside()
  }

  createEffect(() => {
    if (!isActive())
      return
    // Capture phase ensures an outside handler that calls stopPropagation cannot hide a dismiss gesture.
    document.addEventListener('pointerdown', onDocumentPointerDown, true)
    document.addEventListener('focusin', onDocumentFocusIn, true)
    onCleanup(() => {
      document.removeEventListener('pointerdown', onDocumentPointerDown, true)
      document.removeEventListener('focusin', onDocumentFocusIn, true)
      detachScrimPress?.()
      clearPendingTab()
    })
  })

  const onKeyDown = (event: KeyboardEvent) => {
    if (!isActive() || isImeKeyEvent(event))
      return
    if (event.key === 'Escape') {
      event.stopPropagation()
      event.preventDefault()
      deps.onClose()
      return
    }
    if (event.key === 'Tab' && !event.ctrlKey && !event.altKey && !event.metaKey && !event.defaultPrevented) {
      clearPendingTab()
      cancelPendingTab = timers.after(0, () => {
        cancelPendingTab = undefined
      })
    }
  }

  const onFocusOut = (event: FocusEvent) => {
    if (!isActive() || cancelPendingTab === undefined)
      return
    clearPendingTab()
    if (event.relatedTarget instanceof Node)
      return
    // Focus left the document on Tab (for example, past the last item in a read-only tab).
    dismissOutside()
  }

  const onScrimClick = () => {
    if (!isActive())
      return
    detachScrimPress?.()
    deps.onClose()
  }

  return {
    onKeyDown,
    onFocusOut,
    onScrimClick,
  }
}
