import { clamp } from '~/lib/clamp'

const MIN_WINDOW_OPACITY = 0.2
const OPACITY_STEP = 0.05

/** Keeps a floating surface visible enough to find it again. */
export function clampWindowOpacity(opacity: number): number {
  return clamp(opacity, MIN_WINDOW_OPACITY, 1)
}

/** The change of the opacity for one wheel event on a title bar: down makes the surface more transparent. */
export function opacityWheelStep(event: WheelEvent): number {
  if (event.deltaY === 0)
    return 0
  return event.deltaY > 0 ? -OPACITY_STEP : OPACITY_STEP
}
