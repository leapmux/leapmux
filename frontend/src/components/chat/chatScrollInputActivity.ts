import type { ScrollDrag } from './chatScrollOverscrollDrag'
import { onCleanup, onMount } from 'solid-js'
import { createOverscrollDrag } from './chatScrollOverscrollDrag'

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
// - Only touches that started inside the list keep it active. A missed end
//   corrects itself on the next touch event, and a gesture of several fingers stays active
//   while a finger remains.
// ---------------------------------------------------------------------------

export interface ScrollInputActivityDeps {
  onInputStarted: () => void
  getList: () => HTMLElement | undefined
  loadAtEdge: (target: EventTarget | null, direction: -1 | 1) => boolean
  /**
   * The last pointer or finger went up, or a window listener ended it, and no other input
   * stays down. Called from an event listener, never from a reactive computation.
   */
  onInputEnded: () => void
}

export interface ScrollInputActivity {
  /** A pointer or a finger is down on the list. */
  isActive: () => boolean
  /** Return true for a fresh press, false for the other stream of the same finger. */
  onPointerDown: (event: PointerEvent) => boolean
  onPointerEnd: (event: PointerEvent) => void
  /** Record finger coordinates even when touch events deliver the drag intent. */
  onPointerMove: (event: PointerEvent) => void
  /** Apply the same pairing rule when the pointer arrives first. */
  onTouchStart: (event: TouchEvent) => boolean
  /** The `touchend` and the `touchcancel` handler of the list. */
  onTouchEnd: (event: TouchEvent) => void
  /**
   * Return the list direction after a vertical drag past the slop. A horizontal
   * swipe or a pinch returns zero.
   */
  onTouchMove: (event: TouchEvent) => -1 | 0 | 1
  resetOrigin: () => void
}

function soleTouch(event: TouchEvent): Touch | undefined {
  return event.touches.length === 1
    ? event.touches[0]
    : undefined
}

/**
 * Track the pointers and the fingers that are down on the chat list (see the module
 * comment). Call it inside a reactive owner: it adds its window listeners at the mount and
 * removes them at the cleanup of the owner.
 */
export function createScrollInputActivity(deps: ScrollInputActivityDeps): ScrollInputActivity {
  const pointers = new Map<number, { type: string, drag: ScrollDrag | undefined }>()
  let touchActive = false
  let touchPointerId: number | undefined
  let finger: ScrollDrag | undefined

  const isActive = () => pointers.size > 0 || touchActive
  const endIfIdle = () => {
    if (!isActive())
      deps.onInputEnded()
  }

  // Replacement retires stale pointers without reporting a release between gestures.
  const removePointers = (ended: (pointerId: number, pointerType: string) => boolean) => {
    let any = false
    for (const [pointerId, { type }] of pointers) {
      if (ended(pointerId, type)) {
        pointers.delete(pointerId)
        if (touchPointerId === pointerId) {
          touchPointerId = undefined
          if (!touchActive)
            finger = undefined
        }
        any = true
      }
    }
    return any
  }

  const endPointers = (ended: (pointerId: number, pointerType: string) => boolean) => {
    if (removePointers(ended))
      endIfIdle()
  }

  const onPointerEnd = (event: PointerEvent) => {
    endPointers(pointerId => pointerId === event.pointerId)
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

  // TouchEvent.touches includes fingers outside this list. Their releases
  // target other elements, so the list will never see them lift.
  const hasListTouch = (event: TouchEvent) => {
    const list = deps.getList()
    return Array.from(event.touches).some(touch => !(touch.target instanceof Node) || list?.contains(touch.target))
  }

  return {
    isActive,
    onPointerEnd,
    onPointerDown(event) {
      const { pointerId, pointerType: type, isPrimary } = event
      if (isPrimary)
        removePointers((_, previousType) => previousType === type)
      const starts = !isActive()
      const paired = type === 'touch' && isPrimary && touchActive
      if (type === 'touch') {
        touchPointerId = isPrimary ? pointerId : undefined
        if (!paired) {
          finger = isPrimary
            ? createOverscrollDrag(event)
            : undefined
        }
      }
      const drag = type !== 'mouse' && type !== 'touch' && isPrimary && event.buttons
        ? createOverscrollDrag(event)
        : undefined
      pointers.set(pointerId, { type, drag })
      if (starts)
        deps.onInputStarted()
      return !paired
    },
    onPointerMove(event) {
      const pointer = pointers.get(event.pointerId)
      if (!pointer || pointer.type !== event.pointerType)
        return
      if (!event.buttons) {
        // A hovering pen has already lifted, even if its release was lost.
        if (pointer.type === 'pen')
          onPointerEnd(event)
        return
      }
      if (event.pointerId === touchPointerId) {
        if (touchActive)
          finger?.trackPointer(event)
        else
          finger?.move(event, event.target, deps.loadAtEdge)
      }
      else {
        pointer.drag?.move(event, event.target, deps.loadAtEdge)
      }
    },
    onTouchStart(event) {
      const touch = soleTouch(event)
      const paired = !touchActive && touchPointerId !== undefined && !!touch
      const starts = !isActive() || (touchActive && !!touch)
      touchActive = hasListTouch(event)
      if (!touch)
        touchPointerId = undefined
      if (!paired) {
        finger = touch
          ? createOverscrollDrag(touch)
          : undefined
      }
      if (starts && touchActive)
        deps.onInputStarted()
      return !paired
    },
    onTouchEnd(event) {
      touchActive = hasListTouch(event)
      touchPointerId = undefined
      const touch = touchActive && soleTouch(event)
      // A remaining finger may move the list but cannot page after a pinch.
      finger = touch
        ? createOverscrollDrag(touch, false)
        : undefined
      endIfIdle()
    },
    resetOrigin() {
      finger?.resetOrigin()
      for (const pointer of pointers.values())
        pointer.drag?.resetOrigin()
    },
    onTouchMove(event) {
      const touch = soleTouch(event)
      if (!touch) {
        finger = undefined
        return 0
      }
      return touchActive && finger
        ? finger.move(touch, event.target, deps.loadAtEdge)
        : 0
    },
  }
}
