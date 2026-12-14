import { onCleanup } from 'solid-js'
import { CLICK_AFTER_RELEASE_GRACE_MS } from '~/components/common/contextMenuGesture'
import { monotonicNow } from '~/lib/monotonicNow'
import { motion } from '~/styles/tokens'

/**
 * Suppresses trailing synthetic `click` events after a touch long-press or
 * touch-triggered `contextmenu` on clickable rows that have no row context menu
 * of their own (rows with a `<DropdownMenu>` should wire `contextMenuFor`
 * instead).
 */
export function createTouchLongPressClickGuard() {
  let touchPress: { id: number, startedAt: number } | undefined
  let suppressClickUntil = -Infinity
  let lastTouchUpAt = -Infinity

  const detachDocListeners = () => {
    document.removeEventListener('pointerup', onDocPointerUp)
    document.removeEventListener('pointercancel', onDocPointerCancel)
  }

  const finishTouch = (pointerId: number, cancelled: boolean) => {
    if (!touchPress || pointerId !== touchPress.id)
      return
    detachDocListeners()
    const now = monotonicNow()
    const elapsed = now - touchPress.startedAt
    touchPress = undefined
    if (!cancelled) {
      lastTouchUpAt = now
      if (elapsed >= motion.longPress)
        suppressClickUntil = now + CLICK_AFTER_RELEASE_GRACE_MS
    }
  }

  function onDocPointerUp(e: PointerEvent) {
    finishTouch(e.pointerId, false)
  }

  function onDocPointerCancel(e: PointerEvent) {
    finishTouch(e.pointerId, true)
  }

  onCleanup(detachDocListeners)

  return {
    onPointerDown(e: PointerEvent & { currentTarget: HTMLElement }) {
      if (e.pointerType === 'touch') {
        if (!e.isPrimary || e.button !== 0)
          return
        if (e.target instanceof Element && e.target.closest('button, a, [role="button"]') !== e.currentTarget)
          return
        suppressClickUntil = -Infinity
        touchPress = {
          id: e.pointerId,
          startedAt: monotonicNow(),
        }
        document.addEventListener('pointerup', onDocPointerUp)
        document.addEventListener('pointercancel', onDocPointerCancel)
        return
      }
      detachDocListeners()
      touchPress = undefined
      suppressClickUntil = -Infinity
    },
    onPointerUp(e: PointerEvent) {
      finishTouch(e.pointerId, false)
    },
    onPointerCancel(e: PointerEvent) {
      finishTouch(e.pointerId, true)
    },
    onContextMenu() {
      const now = monotonicNow()
      if (touchPress !== undefined || now - lastTouchUpAt <= CLICK_AFTER_RELEASE_GRACE_MS)
        suppressClickUntil = now + CLICK_AFTER_RELEASE_GRACE_MS
    },
    shouldIgnoreClick(): boolean {
      if (monotonicNow() <= suppressClickUntil) {
        suppressClickUntil = -Infinity
        return true
      }
      return false
    },
  }
}
