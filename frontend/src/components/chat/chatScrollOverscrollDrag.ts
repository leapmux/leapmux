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
  // A pen and a finger can each hold a primary pointer at the same time.
  const pointers = new Map<string, { id: number, drag: Drag | undefined }>()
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
      for (const { drag } of pointers.values()) {
        if (drag)
          drag.origin = drag.latest
      }
    },
    onTouchStart(event: TouchEvent) {
      // One finger can send both streams. Transfer ownership once, keeping a
      // consumed pointer or a pinch ineligible until a fresh gesture.
      const finger = event.touches.length === 1
        ? event.touches[0]
        : undefined
      const paired = pointers.get('touch')
      if (!finger)
        touch = undefined
      else if (paired && !touchesActive)
        touch = paired.drag
      else
        // A new sole finger replaces a gesture whose touchend never arrived.
        touch = startDrag(finger)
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
        const primary = pointers.get('touch')
        if (primary)
          primary.drag = undefined
        return
      }
      if (type === 'mouse' || !event.isPrimary || !event.buttons)
        return
      pointers.set(type, {
        id,
        drag: type === 'touch' && touchesActive
          ? undefined
          : startDrag(event),
      })
    },
    onPointerMove(event: PointerEvent) {
      const pointer = pointers.get(event.pointerType)
      if (!pointer || pointer.id !== event.pointerId || !event.buttons)
        return
      // A command can arrive between paired moves. Only touch fires the
      // request, but either stream can supply the latest point for the command.
      if (event.pointerType === 'touch' && touchesActive && touch)
        touch.latest = pointOf(event)
      else if (pointer.drag && tryFire(pointer.drag, event, event.target))
        pointer.drag = undefined
    },
    onPointerEnd(pointerId: number) {
      for (const [type, pointer] of pointers) {
        if (pointer.id === pointerId)
          pointers.delete(type)
      }
    },
  }
}
