import type { Accessor } from 'solid-js'
import { createEffect, onCleanup } from 'solid-js'
import { normalizeWheelDelta } from '~/components/common/panZoomMath'
import { attachHorizontalSwipe, scrollerConsumesSwipe, SWIPE_MIN_PX } from '~/lib/horizontalSwipe'
import { createOwnedTimers } from '~/lib/ownedTimers'

const WHEEL_END_MS = 150

/** Let inner views, such as a zoomable image or a wide table, consume their own gestures first. */
export function useCarouselGestures(trackEl: Accessor<HTMLElement | undefined>, enabled: Accessor<boolean>, step: (distance: number) => void) {
  const timers = createOwnedTimers()
  // A trackpad can send many small deltas and a long momentum tail. Native
  // snapping can return a short swipe to its starting slide on a wide track.
  let travel = 0
  let paged = false
  let cancelWheelEnd: (() => void) | undefined
  const onWheel = (event: WheelEvent) => {
    if (event.defaultPrevented || event.ctrlKey || event.metaKey || Math.abs(event.deltaX) <= Math.abs(event.deltaY))
      return
    const track = trackEl()
    if (!track)
      return
    if (event.target instanceof Element && scrollerConsumesSwipe(event.target, track, event.deltaX > 0 ? 'left' : 'right'))
      return
    event.preventDefault()
    cancelWheelEnd?.()
    cancelWheelEnd = timers.after(WHEEL_END_MS, () => {
      travel = 0
      paged = false
    })
    if (paged)
      return
    travel += normalizeWheelDelta(event.deltaX, event.deltaMode, track.clientWidth)
    if (Math.abs(travel) >= SWIPE_MIN_PX) {
      paged = true
      step(Math.sign(travel))
    }
  }

  createEffect(() => {
    const el = trackEl()
    if (!el || !enabled())
      return
    onCleanup(attachHorizontalSwipe(el, {
      onSwipe: direction => step(direction === 'left' ? 1 : -1),
    }))
    el.addEventListener('wheel', onWheel, { passive: false })
    onCleanup(() => el.removeEventListener('wheel', onWheel))
  })
}
