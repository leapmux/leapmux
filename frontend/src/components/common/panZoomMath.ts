export type ZoomMode = 'fit' | 'actual' | number

export const ZOOM_STEP = 0.25
export const ZOOM_MIN = 0.25
export const ZOOM_MAX = 5

export interface Size2D {
  w: number
  h: number
}

export interface ViewportPadding {
  top: number
  right: number
  bottom: number
  left: number
}

/** Clamp a zoom scale into `[minScale, maxScale]`, falling back to `minScale` on non-finite input. */
export function clampZoomScale(scale: number, minScale = ZOOM_MIN, maxScale = ZOOM_MAX): number {
  const low = Math.min(minScale, maxScale)
  const high = Math.max(minScale, maxScale)
  if (!Number.isFinite(scale))
    return low
  return Math.min(high, Math.max(low, scale))
}

/** Format the active zoom mode for the toolbar percentage readout. */
export function zoomLabel(mode: ZoomMode, fitScale?: number | null): string {
  if (mode === 'fit') {
    if (fitScale != null)
      return `${Number.parseFloat((fitScale * 100).toFixed(1))}%`
    return 'Fit'
  }
  if (mode === 'actual')
    return '100%'
  return `${Math.round(mode * 100)}%`
}

/** Step zoom up by `ZOOM_STEP`, rounding away binary float drift. */
export function zoomIn(current: ZoomMode, fitScale?: number | null): ZoomMode {
  const scale = current === 'fit'
    ? (fitScale ?? 1)
    : current === 'actual'
      ? 1
      : current
  const maxScale = current === 'fit' && fitScale != null
    ? Math.max(ZOOM_MAX, fitScale)
    : ZOOM_MAX
  const next = Math.round((scale + ZOOM_STEP) * 100) / 100
  return Math.min(next, maxScale)
}

/** Step zoom down by `ZOOM_STEP`, rounding away binary float drift. */
export function zoomOut(current: ZoomMode, fitScale?: number | null): ZoomMode {
  const scale = current === 'fit'
    ? (fitScale ?? 1)
    : current === 'actual'
      ? 1
      : current
  const minScale = current === 'fit' && fitScale != null
    ? Math.min(ZOOM_MIN, fitScale)
    : ZOOM_MIN
  const next = Math.round((scale - ZOOM_STEP) * 100) / 100
  return Math.max(next, minScale)
}

/** Compute the uniform scale that fits `contentSize` inside `viewportSize` minus `padding`. */
export function computeFitScale(
  contentSize: Size2D | null | undefined,
  viewportSize: Size2D | null | undefined,
  padding: ViewportPadding | number = 0,
): number | null {
  if (!contentSize || !viewportSize)
    return null
  if (contentSize.w <= 0 || contentSize.h <= 0 || viewportSize.w <= 0 || viewportSize.h <= 0)
    return null
  const padX = typeof padding === 'number'
    ? padding * 2
    : padding.left + padding.right
  const padY = typeof padding === 'number'
    ? padding * 2
    : padding.top + padding.bottom
  const availW = viewportSize.w - padX
  const availH = viewportSize.h - padY
  if (availW <= 0 || availH <= 0)
    return null
  return Math.min(availW / contentSize.w, availH / contentSize.h)
}
