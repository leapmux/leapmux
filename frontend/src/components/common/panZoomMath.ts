import { clamp } from '../../lib/clamp'

export type ZoomMode = 'fit' | 'actual' | number

export const ZOOM_STEP = 0.25
export const ZOOM_MIN = 0.25
export const ZOOM_MAX = 5

const WHEEL_LINE_HEIGHT_PX = 16
const WHEEL_DEFAULT_PAGE_PX = 400
const WHEEL_ZOOM_MAX_DELTA_PX = 240
const WHEEL_ZOOM_SENSITIVITY = 0.0025
const MIN_VISIBLE_CONTENT_PX = 48

export interface Size2D {
  w: number
  h: number
}

export interface Point2D {
  x: number
  y: number
}

export interface ViewportPadding {
  top: number
  right: number
  bottom: number
  left: number
}

export interface ZoomRange {
  min: number
  max: number
}

/** Return the active `[min, max]` zoom limits, widened to include `fitScale` when valid. */
export function effectiveZoomRange(fitScale?: number | null): ZoomRange {
  if (fitScale == null || !Number.isFinite(fitScale) || fitScale <= 0)
    return { min: ZOOM_MIN, max: ZOOM_MAX }
  return {
    min: Math.min(ZOOM_MIN, fitScale),
    max: Math.max(ZOOM_MAX, fitScale),
  }
}

/** Clamp a zoom scale into `[minScale, maxScale]`, falling back to `minScale` on non-finite input. */
export function clampZoomScale(scale: number, minScale = ZOOM_MIN, maxScale = ZOOM_MAX): number {
  const low = Math.min(minScale, maxScale)
  const high = Math.max(minScale, maxScale)
  if (!Number.isFinite(scale))
    return low
  return clamp(scale, low, high)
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

function stepZoom(current: ZoomMode, delta: number, fitScale?: number | null): ZoomMode {
  const scale = current === 'fit'
    ? (fitScale ?? 1)
    : current === 'actual'
      ? 1
      : current
  const { min, max } = effectiveZoomRange(fitScale)
  const next = Math.round((scale + delta) * 100) / 100
  return clamp(next, min, max)
}

/** Step zoom up by `ZOOM_STEP`, rounding away binary float drift. */
export function zoomIn(current: ZoomMode, fitScale?: number | null): ZoomMode {
  return stepZoom(current, ZOOM_STEP, fitScale)
}

/** Step zoom down by `ZOOM_STEP`, rounding away binary float drift. */
export function zoomOut(current: ZoomMode, fitScale?: number | null): ZoomMode {
  return stepZoom(current, -ZOOM_STEP, fitScale)
}

/** Normalize a `WheelEvent` delta into CSS pixels across pixel, line, and page modes. */
export function normalizeWheelDelta(delta: number, deltaMode: number, pageSize?: number): number {
  if (!Number.isFinite(delta))
    return 0
  if (deltaMode === 1)
    return delta * WHEEL_LINE_HEIGHT_PX
  if (deltaMode === 2) {
    return delta * (pageSize && pageSize > 0
      ? pageSize
      : WHEEL_DEFAULT_PAGE_PX)
  }
  return delta
}

/**
 * Compute the next scale for a `Ctrl`/`Meta` + wheel gesture using capped
 * exponential scaling so discrete mouse-wheel notches zoom symmetrically and
 * never collapse straight to `minScale`.
 */
export function wheelZoomScale(
  currentScale: number,
  deltaY: number,
  deltaMode: number,
  minScale = ZOOM_MIN,
  maxScale = ZOOM_MAX,
  pageSize?: number,
): number {
  const normalized = normalizeWheelDelta(deltaY, deltaMode, pageSize)
  const capped = clamp(normalized, -WHEEL_ZOOM_MAX_DELTA_PX, WHEEL_ZOOM_MAX_DELTA_PX)
  return clampZoomScale(currentScale * Math.exp(-capped * WHEEL_ZOOM_SENSITIVITY), minScale, maxScale)
}

/**
 * Clamp Panzoom pre-scale `(x, y)` translation so at least `MIN_VISIBLE_CONTENT_PX`
 * (or half the content / stage dimension when smaller) stays reachable inside the
 * stage area. Leaves coordinates unchanged when the viewport has not measured yet.
 */
export function clampPanCoords(
  pan: Point2D,
  scale: number,
  contentSize: Size2D | null | undefined,
  viewportSize: Size2D | null | undefined,
  padding: ViewportPadding | number = 0,
): Point2D {
  if (!viewportSize || viewportSize.w <= 0 || viewportSize.h <= 0 || !Number.isFinite(scale) || scale <= 0)
    return pan
  const padX = typeof padding === 'number'
    ? padding * 2
    : padding.left + padding.right
  const padY = typeof padding === 'number'
    ? padding * 2
    : padding.top + padding.bottom
  const stageW = Math.max(0, viewportSize.w - padX)
  const stageH = Math.max(0, viewportSize.h - padY)
  if (stageW <= 0 || stageH <= 0)
    return pan
  const contentW = contentSize && contentSize.w > 0
    ? contentSize.w
    : stageW
  const contentH = contentSize && contentSize.h > 0
    ? contentSize.h
    : stageH
  const scaledW = contentW * scale
  const scaledH = contentH * scale
  const keepX = Math.min(MIN_VISIBLE_CONTENT_PX, scaledW / 2, stageW / 2)
  const keepY = Math.min(MIN_VISIBLE_CONTENT_PX, scaledH / 2, stageH / 2)
  const maxPanX = Math.max(0, (stageW + scaledW) / 2 - keepX) / scale
  const maxPanY = Math.max(0, (stageH + scaledH) / 2 - keepY) / scale
  return {
    x: clamp(pan.x, -maxPanX, maxPanX),
    y: clamp(pan.y, -maxPanY, maxPanY),
  }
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
