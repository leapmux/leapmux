import { clamp } from '../../lib/clamp'

export type ZoomMode = 'fit' | 'actual' | number

export const ZOOM_STEP = 0.25
export const ZOOM_MIN = 0.25
export const ZOOM_MAX = 5

// Keep the scaled composited backing store within WebKit's safe GPU/Jetsam
// budget on high-DPI mobile and desktop screens (25 MP device pixels ≈ 100 MB
// RGBA, max 8192 device px per axis).
const MAX_SCALED_LAYER_DIMENSION_PX = 8192
const MAX_SCALED_LAYER_PIXELS = 25_000_000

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

function isPositiveFinite(value: number | null | undefined): value is number {
  return typeof value === 'number' && Number.isFinite(value) && value > 0
}

/** Return the active display's device pixel ratio, clamped to at least 1. */
export function readDevicePixelRatio(): number {
  if (typeof window === 'undefined')
    return 1
  const dpr = window.devicePixelRatio
  return isPositiveFinite(dpr) && dpr > 1
    ? dpr
    : 1
}

function resolvePaddingAxes(padding: ViewportPadding | number): { padX: number, padY: number } {
  if (typeof padding === 'number') {
    const pad = Number.isFinite(padding)
      ? padding * 2
      : 0
    return { padX: pad, padY: pad }
  }
  const padX = Number.isFinite(padding.left) && Number.isFinite(padding.right)
    ? padding.left + padding.right
    : 0
  const padY = Number.isFinite(padding.top) && Number.isFinite(padding.bottom)
    ? padding.top + padding.bottom
    : 0
  return { padX, padY }
}

function normalizeLayerCount(layerCount?: number): number {
  return isPositiveFinite(layerCount) && layerCount > 1
    ? layerCount
    : 1
}

/**
 * Return the active `[min, max]` zoom limits, widened to include `fitScale`
 * when valid and capped for large `contentSize`, high `devicePixelRatio`, and
 * stacked `layerCount` so the scaled composited backing store stays within GPU
 * memory limits.
 */
export function effectiveZoomRange(
  fitScale?: number | null,
  contentSize?: Size2D | null,
  devicePixelRatio = 1,
  layerCount = 1,
): ZoomRange {
  const min = isPositiveFinite(fitScale)
    ? Math.min(ZOOM_MIN, fitScale)
    : ZOOM_MIN
  let max = isPositiveFinite(fitScale)
    ? Math.max(ZOOM_MAX, fitScale)
    : ZOOM_MAX
  if (contentSize && isPositiveFinite(contentSize.w) && isPositiveFinite(contentSize.h)) {
    const dpr = isPositiveFinite(devicePixelRatio) && devicePixelRatio > 1
      ? devicePixelRatio
      : 1
    const layers = normalizeLayerCount(layerCount)
    const maxByDim = MAX_SCALED_LAYER_DIMENSION_PX / Math.max(contentSize.w, contentSize.h) / dpr
    const maxByArea = Math.sqrt(MAX_SCALED_LAYER_PIXELS / layers / contentSize.w / contentSize.h) / dpr
    const safeMax = Math.min(maxByDim, maxByArea)
    if (Number.isFinite(safeMax) && safeMax >= 0) {
      const floor = isPositiveFinite(fitScale)
        ? Math.max(min, fitScale)
        : min
      max = Math.max(floor, Math.min(max, safeMax))
    }
  }
  return { min, max }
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
export function zoomLabel(mode: ZoomMode, fitScale?: number | null, zoomRange?: ZoomRange | null): string {
  if (mode === 'fit') {
    if (isPositiveFinite(fitScale))
      return `${Number.parseFloat((fitScale * 100).toFixed(1))}%`
    return 'Fit'
  }
  const raw = mode === 'actual'
    ? 1
    : mode
  if (!Number.isFinite(raw))
    return 'Fit'
  const display = zoomRange
    ? clampZoomScale(raw, zoomRange.min, zoomRange.max)
    : raw
  return `${Math.round(display * 100)}%`
}

function stepZoom(
  current: ZoomMode,
  delta: number,
  fitScale?: number | null,
  contentSize?: Size2D | null,
  devicePixelRatio = 1,
  layerCount = 1,
): ZoomMode {
  const { min, max } = effectiveZoomRange(fitScale, contentSize, devicePixelRatio, layerCount)
  const rawScale = current === 'fit'
    ? (isPositiveFinite(fitScale)
        ? fitScale
        : 1)
    : current === 'actual'
      ? clampZoomScale(1, min, max)
      : current
  const scale = Number.isFinite(rawScale)
    ? Math.min(rawScale, max)
    : clampZoomScale(1, min, max)
  const next = Math.round((scale + delta) * 100) / 100
  return clampZoomScale(next, min, max)
}

/** Step zoom up by `ZOOM_STEP`, rounding away binary float drift. */
export function zoomIn(
  current: ZoomMode,
  fitScale?: number | null,
  contentSize?: Size2D | null,
  devicePixelRatio = 1,
  layerCount = 1,
): ZoomMode {
  return stepZoom(current, ZOOM_STEP, fitScale, contentSize, devicePixelRatio, layerCount)
}

/** Step zoom down by `ZOOM_STEP`, rounding away binary float drift. */
export function zoomOut(
  current: ZoomMode,
  fitScale?: number | null,
  contentSize?: Size2D | null,
  devicePixelRatio = 1,
  layerCount = 1,
): ZoomMode {
  return stepZoom(current, -ZOOM_STEP, fitScale, contentSize, devicePixelRatio, layerCount)
}

/** Normalize a `WheelEvent` delta into CSS pixels across pixel, line, and page modes. */
export function normalizeWheelDelta(delta: number, deltaMode: number, pageSize?: number): number {
  if (!Number.isFinite(delta))
    return 0
  if (deltaMode === 1)
    return delta * WHEEL_LINE_HEIGHT_PX
  if (deltaMode === 2) {
    return delta * (isPositiveFinite(pageSize)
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
  if (!viewportSize || !isPositiveFinite(viewportSize.w) || !isPositiveFinite(viewportSize.h) || !isPositiveFinite(scale))
    return pan
  const { padX, padY } = resolvePaddingAxes(padding)
  const stageW = Math.max(0, viewportSize.w - padX)
  const stageH = Math.max(0, viewportSize.h - padY)
  if (stageW <= 0 || stageH <= 0)
    return pan
  const contentW = contentSize && isPositiveFinite(contentSize.w)
    ? contentSize.w
    : stageW
  const contentH = contentSize && isPositiveFinite(contentSize.h)
    ? contentSize.h
    : stageH
  const scaledW = contentW * scale
  const scaledH = contentH * scale
  const keepX = Math.min(MIN_VISIBLE_CONTENT_PX, scaledW / 2, stageW / 2)
  const keepY = Math.min(MIN_VISIBLE_CONTENT_PX, scaledH / 2, stageH / 2)
  const maxPanX = Math.max(0, (stageW + scaledW) / 2 - keepX) / scale
  const maxPanY = Math.max(0, (stageH + scaledH) / 2 - keepY) / scale
  return {
    x: Number.isNaN(pan.x)
      ? 0
      : clamp(pan.x, -maxPanX, maxPanX),
    y: Number.isNaN(pan.y)
      ? 0
      : clamp(pan.y, -maxPanY, maxPanY),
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
  if (
    !isPositiveFinite(contentSize.w)
    || !isPositiveFinite(contentSize.h)
    || !isPositiveFinite(viewportSize.w)
    || !isPositiveFinite(viewportSize.h)
  ) {
    return null
  }
  const { padX, padY } = resolvePaddingAxes(padding)
  const availW = viewportSize.w - padX
  const availH = viewportSize.h - padY
  if (!isPositiveFinite(availW) || !isPositiveFinite(availH))
    return null
  const fit = Math.min(availW / contentSize.w, availH / contentSize.h)
  return isPositiveFinite(fit)
    ? fit
    : null
}
