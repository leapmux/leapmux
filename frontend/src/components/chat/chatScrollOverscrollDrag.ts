/** Drag distance in pixels before an overscroll requests another page. */
const OVERSCROLL_DRAG_THRESHOLD_PX = 12

interface DragPoint {
  clientX: number
  clientY: number
}

interface Drag {
  origin: DragPoint
  latest: DragPoint
}

function pointOf({ clientX, clientY }: DragPoint): DragPoint {
  return { clientX, clientY }
}

function startDrag(point: DragPoint): Drag {
  const origin = pointOf(point)
  return { origin, latest: origin }
}

/** Recognize vertical drags at either loaded edge, even when the pane cannot scroll. */
export function createOverscrollDrag(deps: {
  onDragAtTop: (target: EventTarget | null) => boolean
  onDragAtBottom: (target: EventTarget | null) => boolean
}) {
  let touch: Drag | undefined
  let pointer: { id: number, type: string, drag: Drag | undefined } | undefined
  let touchesActive = false

  const tryFire = (drag: Drag, current: DragPoint, target: EventTarget | null): boolean => {
    drag.latest = pointOf(current)
    const deltaY = current.clientY - drag.origin.clientY
    if (Math.abs(deltaY) < OVERSCROLL_DRAG_THRESHOLD_PX || Math.abs(deltaY) <= Math.abs(current.clientX - drag.origin.clientX))
      return false
    return deltaY > 0
      ? deps.onDragAtTop(target)
      : deps.onDragAtBottom(target)
  }

  return {
    resetOrigin() {
      if (touch)
        touch.origin = touch.latest
      if (pointer?.drag)
        pointer.drag.origin = pointer.drag.latest
    },
    onTouchStart(event: TouchEvent) {
      // One finger can send both streams. Transfer ownership once, keeping a
      // consumed pointer or a pinch ineligible until a fresh gesture.
      const finger = event.touches.length === 1
        ? event.touches[0]
        : undefined
      const paired = pointer?.type === 'touch'
        ? pointer
        : undefined
      touch = finger && (!paired || paired.drag)
        ? startDrag(finger)
        : undefined
      touchesActive = event.touches.length > 0
      if (paired)
        paired.drag = undefined
    },
    onTouchMove(event: TouchEvent) {
      const finger = event.touches.length === 1
        ? event.touches[0]
        : undefined
      if (!finger || (touch && tryFire(touch, finger, event.target)))
        touch = undefined
    },
    onTouchEnd(event: TouchEvent) {
      touchesActive = event.touches.length > 0
      touch = undefined
    },
    onPointerDown(event: PointerEvent) {
      const { pointerId: id, pointerType: type } = event
      if (type === 'touch' && !event.isPrimary) {
        touch = undefined
        if (pointer?.type === 'touch')
          pointer.drag = undefined
        return
      }
      if (type === 'mouse' || !event.isPrimary || !event.buttons || (type === 'touch' && touchesActive))
        return
      pointer = {
        id,
        type,
        drag: startDrag(event),
      }
    },
    onPointerMove(event: PointerEvent) {
      if (!pointer?.drag || pointer.id !== event.pointerId || pointer.type !== event.pointerType || !event.buttons)
        return
      if (tryFire(pointer.drag, event, event.target))
        pointer.drag = undefined
    },
    onPointerEnd(pointerId: number) {
      if (pointer?.id === pointerId)
        pointer = undefined
    },
  }
}
