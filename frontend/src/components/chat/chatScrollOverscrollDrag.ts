import { PRESS_SLOP_PX } from '~/components/common/contextMenuGesture'

/** Drag distance in pixels before an overscroll requests another page. */
const OVERSCROLL_DRAG_THRESHOLD_PX = 12

interface DragPoint {
  clientX: number
  clientY: number
}

function pointOf({ clientX, clientY }: DragPoint): DragPoint {
  return { clientX, clientY }
}

/**
 * One gesture supplies both reader intent and edge pagination. A pointer can
 * report the latest position before its paired touch event arrives. Commands
 * use that position, but only consecutive moves of the stream that owns the
 * gesture determine direction.
 */
export function createOverscrollDrag(start: DragPoint, allowEdge = true) {
  let origin = pointOf(start)
  let latest = origin
  let previousY = origin.clientY
  return {
    resetOrigin() {
      origin = latest
      previousY = latest.clientY
    },
    trackPointer(point: DragPoint) {
      latest = pointOf(point)
    },
    move(
      point: DragPoint,
      target: EventTarget | null,
      loadAtEdge: (target: EventTarget | null, direction: -1 | 1) => boolean,
    ): -1 | 0 | 1 {
      latest = pointOf(point)
      const step = latest.clientY - previousY
      previousY = latest.clientY
      const distance = Math.abs(latest.clientY - origin.clientY)
      if (step === 0 || distance <= Math.abs(latest.clientX - origin.clientX))
        return 0
      const direction = step > 0
        ? -1
        : 1
      if (allowEdge && distance >= OVERSCROLL_DRAG_THRESHOLD_PX && loadAtEdge(target, direction))
        allowEdge = false
      return distance > PRESS_SLOP_PX
        ? direction
        : 0
    },
  }
}

export type ScrollDrag = ReturnType<typeof createOverscrollDrag>
