import { onCleanup, onMount } from 'solid-js'
import { PRESS_SLOP_PX } from '~/components/common/contextMenuGesture'

// ---------------------------------------------------------------------------
// Pointer and touch activity on the chat list
//
// The scroll hook (useChatScroll.ts) must know whether a pointer or a finger is down on the
// list: the scroller does not rest during a press (see createScrollRest), and a move of the
// view during a press is a drag of the reader. This unit tracks that input.
//
// It reads the browser's own lists rather than a counter that each down and up balance. A
// release that never arrives (a capture that moved to another element, a gesture of the
// browser that takes the up, an unmount during a gesture) would leave such a counter above
// 0 for the session, and the scroller would never rest again.
//
// - The pointer map keeps one entry per pointerId, even after a duplicate down.
//   Each pointer type has its own primary. A new primary replaces stale pointers
//   of that type. The window listeners below end each pointer.
// - The touch state is `event.touches.length` of the last touch event, so a missed end
//   corrects itself on the next touch event, and a gesture of several fingers stays active
//   while a finger remains.
// ---------------------------------------------------------------------------

export interface ScrollInputActivityDeps {
  onInputStarted: () => void
  onPointerEnded: (pointerId: number) => void
  /**
   * The last pointer or finger went up, or a window listener ended it, and no other input
   * stays down. Called from an event listener, never from a reactive computation.
   */
  onInputEnded: () => void
}

export interface ScrollInputActivity {
  /** A pointer or a finger is down on the list. */
  isActive: () => boolean
  /** The `pointerdown` handler of the list. The window listeners end the pointer. */
  onPointerDown: (event: PointerEvent) => void
  /** Record finger coordinates even when touch events deliver the drag intent. */
  onPointerMove: (event: PointerEvent) => void
  /** The `touchstart` handler of the list. */
  onTouchStart: (event: TouchEvent) => void
  /** The `touchend` and the `touchcancel` handler of the list. */
  onTouchEnd: (event: TouchEvent) => void
  /**
   * Return the list direction after a vertical drag past the slop. A horizontal
   * swipe or a pinch returns zero.
   */
  onTouchMove: (event: TouchEvent) => -1 | 0 | 1
  resetOrigin: () => void
}

interface Point {
  x: number
  y: number
}

/** The point of the one finger of `event`, or null when no finger or two or more fingers touch. */
function oneFingerPoint(event: TouchEvent): Point | null {
  const touch = event.touches.length === 1
    ? event.touches[0]
    : undefined
  return touch
    ? { x: touch.clientX, y: touch.clientY }
    : null
}

/**
 * Track the pointers and the fingers that are down on the chat list (see the module
 * comment). Call it inside a reactive owner: it adds its window listeners at the mount and
 * removes them at the cleanup of the owner.
 */
export function createScrollInputActivity(deps: ScrollInputActivityDeps): ScrollInputActivity {
  const pointers = new Map<number, string>()
  let touchActive = false
  let touchPointerId: number | undefined
  let lastFingerPoint: Point | null = null
  let oneFingerStart: Point | null = null

  const isActive = () => pointers.size > 0 || touchActive
  const endIfIdle = () => {
    if (!isActive())
      deps.onInputEnded()
  }

  const startFinger = (point: Point | null) => {
    lastFingerPoint = point
    oneFingerStart = point
  }

  // Replacement retires stale pointers without reporting a release between gestures.
  const removePointers = (ended: (pointerId: number, pointerType: string) => boolean) => {
    let any = false
    for (const [pointerId, pointerType] of pointers) {
      if (ended(pointerId, pointerType)) {
        pointers.delete(pointerId)
        if (touchPointerId === pointerId) {
          touchPointerId = undefined
          if (!touchActive)
            startFinger(null)
        }
        deps.onPointerEnded(pointerId)
        any = true
      }
    }
    return any
  }

  const endPointers = (ended: (pointerId: number, pointerType: string) => boolean) => {
    if (removePointers(ended))
      endIfIdle()
  }

  // The window listeners own the end of each pointer that went down in the list. A press
  // that starts in the list and ends outside it never reaches the list's own handlers,
  // which receive only the events whose target is inside it. The window sees every
  // release, in the capture phase, before the list's own `pointerup` handler. Three more
  // events end a pointer whose release never arrives:
  // - `contextmenu`: the native menu of a right press can take the pointerup of a mouse.
  //   A touch or a pen stays down: a long press opens the menu under the finger.
  // - `lostpointercapture` with no button down. A capture also ends while the button
  //   stays down, as when the row that captured a pen or a finger unmounts, and that
  //   pointer is still down.
  // - `blur` of the window: the release goes to another window.
  onMount(() => {
    if (typeof window === 'undefined')
      return
    const onPointerEnd = (event: PointerEvent) => {
      endPointers(pointerId => pointerId === event.pointerId)
    }
    const onLostPointerCapture = (event: PointerEvent) => {
      if (event.buttons === 0)
        onPointerEnd(event)
    }
    const onContextMenu = () => {
      endPointers((_, pointerType) => pointerType === 'mouse')
    }
    const onBlur = () => {
      endPointers(() => true)
    }
    window.addEventListener('pointerup', onPointerEnd, true)
    window.addEventListener('pointercancel', onPointerEnd, true)
    window.addEventListener('lostpointercapture', onLostPointerCapture, true)
    window.addEventListener('contextmenu', onContextMenu, true)
    window.addEventListener('blur', onBlur)
    onCleanup(() => {
      window.removeEventListener('pointerup', onPointerEnd, true)
      window.removeEventListener('pointercancel', onPointerEnd, true)
      window.removeEventListener('lostpointercapture', onLostPointerCapture, true)
      window.removeEventListener('contextmenu', onContextMenu, true)
      window.removeEventListener('blur', onBlur)
    })
  })

  const noteTouches = (event: TouchEvent) => {
    touchActive = event.touches.length > 0
    // A replacement finger can have a new pointer already down when the
    // previous touchend never arrived. Keep that pointer for later moves.
    if (event.touches.length !== 1)
      touchPointerId = undefined
    startFinger(oneFingerPoint(event))
  }

  return {
    isActive,
    onPointerDown: (event) => {
      if (event.isPrimary)
        removePointers((_, type) => type === event.pointerType)
      if (event.pointerType === 'touch') {
        touchPointerId = event.isPrimary ? event.pointerId : undefined
        if (!touchActive || !event.isPrimary) {
          startFinger(event.isPrimary
            ? { x: event.clientX, y: event.clientY }
            : null)
        }
      }
      const starts = !isActive()
      pointers.set(event.pointerId, event.pointerType)
      if (starts)
        deps.onInputStarted()
    },
    onPointerMove(event) {
      if (event.pointerId === touchPointerId && event.buttons)
        lastFingerPoint = { x: event.clientX, y: event.clientY }
    },
    onTouchStart(event) {
      const starts = !isActive() || (touchActive && event.touches.length === 1)
      if (!touchActive && touchPointerId !== undefined && event.touches.length === 1) {
        // A delayed touchstart can carry the initial coordinates after pointer
        // moves. Keep the same origin and latest point when the native stream takes over.
        touchActive = true
      }
      else {
        noteTouches(event)
      }
      if (starts && touchActive)
        deps.onInputStarted()
    },
    onTouchEnd: (event) => {
      // event.touches holds the touches that are STILL down after this one lifted: none
      // for the last finger, and more while another finger remains.
      noteTouches(event)
      endIfIdle()
    },
    resetOrigin() {
      oneFingerStart = lastFingerPoint
    },
    onTouchMove(event) {
      if (!touchActive)
        return 0
      const start = oneFingerStart
      const now = oneFingerPoint(event)
      lastFingerPoint = now
      if (!start || !now)
        return 0
      const dy = now.y - start.y
      if (Math.abs(dy) <= PRESS_SLOP_PX || Math.abs(dy) <= Math.abs(now.x - start.x))
        return 0
      return dy > 0
        ? -1
        : 1
    },
  }
}
