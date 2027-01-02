import type { Accessor } from 'solid-js'
import type { OpeningPinch } from '~/components/common/panZoomController'
import { createSignal, onCleanup } from 'solid-js'
import { PRESS_SLOP_PX } from '~/components/common/contextMenuGesture'

type OpenImage = (pinch: Accessor<OpeningPinch>) => void

function measure(first: Touch, second: Touch) {
  return {
    x: (first.clientX + second.clientX) / 2,
    y: (first.clientY + second.clientY) / 2,
    distance: Math.hypot(first.clientX - second.clientX, first.clientY - second.clientY),
  }
}

/**
 * A touch stays on the element where it started, even after showModal puts
 * the viewer above it. Forward the pinch there until either finger lifts.
 * The viewer handles subsequent gestures itself.
 */
export function attachImagePinch(root: HTMLElement, resolve: (image: HTMLImageElement) => OpenImage | undefined) {
  let session: AbortController | undefined
  const end = () => {
    session?.abort()
    session = undefined
  }

  const start = (event: TouchEvent) => {
    end()
    const image = event.target
    if (!(image instanceof HTMLImageElement) || event.touches.length !== 2 || event.targetTouches.length !== 2)
      return
    const open = resolve(image)
    if (!open)
      return
    const rect = image.getBoundingClientRect()
    if (!rect.width || !rect.height)
      return

    // Claim only two touches on the same expandable image. A single finger
    // still scrolls the chat or swipes the carousel.
    event.preventDefault()
    const initial = measure(event.touches[0]!, event.touches[1]!)
    const anchor = { x: (initial.x - rect.left) / rect.width, y: (initial.y - rect.top) / rect.height }
    let update: ((pinch: OpeningPinch) => void) | undefined
    const move = (next: TouchEvent) => {
      if (next.touches.length !== 2)
        return end()
      next.preventDefault()
      const current = measure(next.touches[0]!, next.touches[1]!)
      if (!update && Math.abs(current.distance - initial.distance) < PRESS_SLOP_PX)
        return
      const pinch = {
        anchor,
        center: { x: current.x, y: current.y },
        factor: current.distance / Math.max(initial.distance, PRESS_SLOP_PX),
      }
      if (update) {
        update(pinch)
        return
      }
      const [position, setPosition] = createSignal(pinch)
      update = setPosition
      open(position)
    }

    session = new AbortController()
    const { signal } = session
    const preventZoom = (gesture: Event) => gesture.preventDefault()
    image.addEventListener('gesturestart', preventZoom, { signal, passive: false })
    image.addEventListener('gesturechange', preventZoom, { signal, passive: false })
    image.addEventListener('touchmove', move, { signal, passive: false })
    image.addEventListener('touchend', end, { signal })
    image.addEventListener('touchcancel', end, { signal })
  }

  root.addEventListener('touchstart', start, { passive: false })
  onCleanup(() => {
    end()
    root.removeEventListener('touchstart', start)
  })
}
