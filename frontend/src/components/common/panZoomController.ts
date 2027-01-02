import type { PanzoomEventDetail, PanzoomObject } from '@panzoom/panzoom'
import type { Point2D, Size2D, ViewportPadding, ZoomMode, ZoomRange } from './panZoomMath'
import Panzoom from '@panzoom/panzoom'
import { prefersReducedMotion } from '../../lib/prefersReducedMotion'
import { createRafResizeObserver } from '../../lib/resizeObserver'
import { isTypingElement } from '../../lib/textInputBehavior'
import {
  clampPanCoords,
  clampZoomScale,
  computeFitScale,
  effectiveZoomRange,
  normalizeWheelDelta,
  readDevicePixelRatio,
  wheelZoomScale,
  ZOOM_STEP,
  zoomIn,
  zoomOut,
} from './panZoomMath'

/** Class name excluded from Panzoom pointer panning (toolbar controls and interactive overlays). */
export const PANZOOM_EXCLUDE_CLASS = 'panzoom-exclude'

const DRAG_THRESHOLD_PX = 4
const CLICK_SUPPRESS_TIMEOUT_MS = 400
const KEYBOARD_PAN_STEP_PX = 48
const SCALE_EPSILON = 1e-6

// Tracks the live controller token per surface element so a stale Panzoom rAF
// or constructor timer firing after `destroy()` never clobbers a newly mounted
// controller sharing the same DOM element (such as the site's shared <dialog>).
const activeSurfaceTokens = new WeakMap<HTMLElement | SVGElement, symbol>()

function sameSize(a: Size2D | null, b: Size2D | null): boolean {
  if (a === b)
    return true
  if (a === null || b === null)
    return false
  return a.w === b.w && a.h === b.h
}

function sameZoomMode(a: ZoomMode | undefined, b: ZoomMode): boolean {
  if (a === b)
    return true
  return typeof a === 'number' && typeof b === 'number' && Math.abs(a - b) <= SCALE_EPSILON
}

function sameFitScale(a: number | null, b: number | null): boolean {
  if (a === b)
    return true
  return a !== null && b !== null && Math.abs(a - b) <= SCALE_EPSILON
}

function parseCssPx(value: string): number {
  const parsed = Number.parseFloat(value)
  return Number.isFinite(parsed)
    ? parsed
    : 0
}

function readStagePadding(el: HTMLElement, fallback: ViewportPadding): ViewportPadding {
  const cs = getComputedStyle(el)
  const top = Number.parseFloat(cs.paddingTop)
  const right = Number.parseFloat(cs.paddingRight)
  const bottom = Number.parseFloat(cs.paddingBottom)
  const left = Number.parseFloat(cs.paddingLeft)
  if (
    Number.isFinite(top)
    && Number.isFinite(right)
    && Number.isFinite(bottom)
    && Number.isFinite(left)
    && (top > 0 || right > 0 || bottom > 0 || left > 0)
  ) {
    return { top, right, bottom, left }
  }
  return fallback
}

/**
 * Measure `el`'s content-box dimensions to match `ResizeObserverEntry.contentRect`,
 * subtracting borders and padding from `getBoundingClientRect()`.
 */
function readViewportContentSize(el: HTMLElement): Size2D | null {
  const rect = el.getBoundingClientRect()
  if (rect.width <= 0 || rect.height <= 0)
    return null
  const cs = getComputedStyle(el)
  const w = rect.width
    - parseCssPx(cs.borderLeftWidth)
    - parseCssPx(cs.borderRightWidth)
    - parseCssPx(cs.paddingLeft)
    - parseCssPx(cs.paddingRight)
  const h = rect.height
    - parseCssPx(cs.borderTopWidth)
    - parseCssPx(cs.borderBottomWidth)
    - parseCssPx(cs.paddingTop)
    - parseCssPx(cs.paddingBottom)
  return w > 0 && h > 0
    ? { w, h }
    : null
}

/**
 * Check whether `stageEl` has strictly positive inner effective area matching
 * `@panzoom/panzoom`'s `zoomToPoint` denominator (`width - padding - border`).
 */
function hasPositiveStageEffectiveArea(stageEl: HTMLElement): boolean {
  const rect = stageEl.getBoundingClientRect()
  if (rect.width <= 0 || rect.height <= 0)
    return false
  const cs = getComputedStyle(stageEl)
  const effW = rect.width
    - parseCssPx(cs.paddingLeft)
    - parseCssPx(cs.paddingRight)
    - parseCssPx(cs.borderLeftWidth)
    - parseCssPx(cs.borderRightWidth)
  const effH = rect.height
    - parseCssPx(cs.paddingTop)
    - parseCssPx(cs.paddingBottom)
    - parseCssPx(cs.borderTopWidth)
    - parseCssPx(cs.borderBottomWidth)
  return effW > 0 && effH > 0
}

function isSvgTextTarget(target: EventTarget | null): boolean {
  return target instanceof Element && Boolean(target.closest('svg text, svg tspan'))
}

interface PointerDragSessionOptions {
  viewportEl: HTMLElement
  pz: PanzoomObject
  isExcludedTarget: (target: EventTarget | null) => boolean
  allowTextSelection: () => boolean
  shouldDeferSingleTouch: () => boolean
  clampPan: (instance: PanzoomObject) => void
  onInteract?: (() => void) | undefined
}

interface ActivePointer {
  startX: number
  startY: number
  lastEvent: PointerEvent
  forwarded: boolean
}

/**
 * Attach pointer drag, multi-touch pinch, and post-drag click-suppression
 * listeners to `viewportEl` and return a cleanup function that detaches all
 * active listeners and cancels any pending suppression timer.
 */
function attachPointerDragSession(opts: PointerDragSessionOptions): () => void {
  const { viewportEl, pz, isExcludedTarget, allowTextSelection, shouldDeferSingleTouch, clampPan, onInteract } = opts
  const activePointers = new Map<number, ActivePointer>()
  let docListenersAttached = false
  let movedBeyondThreshold = false
  let suppressNextClick = false
  let suppressTimerId: ReturnType<typeof setTimeout> | undefined

  const clearSuppressTimer = () => {
    if (suppressTimerId !== undefined) {
      clearTimeout(suppressTimerId)
      suppressTimerId = undefined
    }
  }

  const detachDocumentPointerListeners = () => {
    if (!docListenersAttached)
      return
    docListenersAttached = false
    document.removeEventListener('pointermove', onDocumentPointerMove)
    document.removeEventListener('pointerup', onDocumentPointerEnd)
    document.removeEventListener('pointerleave', onDocumentPointerLeave)
    document.removeEventListener('pointercancel', onDocumentPointerEnd)
  }

  const attachDocumentPointerListeners = () => {
    if (docListenersAttached)
      return
    docListenersAttached = true
    document.addEventListener('pointermove', onDocumentPointerMove, { passive: true })
    document.addEventListener('pointerup', onDocumentPointerEnd, { passive: true })
    document.addEventListener('pointerleave', onDocumentPointerLeave, { passive: true })
    document.addEventListener('pointercancel', onDocumentPointerEnd, { passive: true })
  }

  const finishSessionIfIdle = () => {
    if (activePointers.size > 0)
      return
    detachDocumentPointerListeners()
    const wasDragging = movedBeyondThreshold
    movedBeyondThreshold = false
    if (wasDragging) {
      suppressNextClick = true
      clearSuppressTimer()
      suppressTimerId = setTimeout(() => {
        suppressTimerId = undefined
        suppressNextClick = false
      }, CLICK_SUPPRESS_TIMEOUT_MS)
    }
  }

  const releaseAllPointers = () => {
    for (const [pointerId, pointer] of activePointers.entries()) {
      if (pointer.forwarded)
        pz.handleUp({ pointerId } as PointerEvent)
    }
    activePointers.clear()
    finishSessionIfIdle()
  }

  function onDocumentPointerMove(event: PointerEvent) {
    const pointer = activePointers.get(event.pointerId)
    if (!pointer)
      return
    pointer.lastEvent = event
    if (event.pointerType === 'mouse' && event.buttons === 0) {
      releaseAllPointers()
      return
    }
    if (!pointer.forwarded)
      return
    if (!movedBeyondThreshold) {
      if (Math.hypot(event.clientX - pointer.startX, event.clientY - pointer.startY) > DRAG_THRESHOLD_PX) {
        movedBeyondThreshold = true
        onInteract?.()
      }
    }
    pz.handleMove(event)
    clampPan(pz)
  }

  function onDocumentPointerEnd(event: PointerEvent) {
    const pointer = activePointers.get(event.pointerId)
    if (!pointer)
      return
    if (pointer.forwarded)
      pz.handleUp(event)
    activePointers.delete(event.pointerId)
    finishSessionIfIdle()
  }

  function onDocumentPointerLeave(_event: PointerEvent) {
    if (activePointers.size === 0)
      return
    releaseAllPointers()
  }

  const onPointerDownCapture = (event: PointerEvent) => {
    suppressNextClick = false
    clearSuppressTimer()

    if (event.pointerType === 'mouse' && event.button !== 0)
      return
    if (isExcludedTarget(event.target))
      return
    if (allowTextSelection() && event.pointerType === 'mouse' && isSvgTextTarget(event.target))
      return

    if (activePointers.size === 0) {
      movedBeyondThreshold = false
      attachDocumentPointerListeners()
    }
    const deferTouch = event.pointerType === 'touch' && activePointers.size === 0 && shouldDeferSingleTouch()
    activePointers.set(event.pointerId, {
      startX: event.clientX,
      startY: event.clientY,
      lastEvent: event,
      forwarded: !deferTouch,
    })
    if (deferTouch)
      return

    // If a second touch arrives while the first was deferred for native vertical
    // transcript scroll, promote the first pointer so Panzoom handles the pinch.
    for (const [id, existing] of activePointers.entries()) {
      if (id !== event.pointerId && !existing.forwarded) {
        existing.forwarded = true
        pz.handleDown(existing.lastEvent)
      }
    }
    if (activePointers.size >= 2) {
      movedBeyondThreshold = true
      onInteract?.()
    }
    pz.handleDown(event)
  }

  const onClickCapture = (event: MouseEvent) => {
    if (!suppressNextClick)
      return
    if (event.detail === 0 || isExcludedTarget(event.target))
      return
    suppressNextClick = false
    clearSuppressTimer()
    event.preventDefault()
    event.stopPropagation()
  }

  viewportEl.addEventListener('pointerdown', onPointerDownCapture, { capture: true })
  viewportEl.addEventListener('click', onClickCapture, { capture: true })

  return () => {
    clearSuppressTimer()
    detachDocumentPointerListeners()
    activePointers.clear()
    viewportEl.removeEventListener('pointerdown', onPointerDownCapture, { capture: true })
    viewportEl.removeEventListener('click', onClickCapture, { capture: true })
  }
}

export interface PanState {
  point?: Point2D
}

export interface PanZoomControllerOptions {
  panState?: PanState | undefined
  viewportEl: HTMLElement
  stageEl: HTMLElement
  surfaceEl: HTMLElement
  keyboardTargetEl?: HTMLElement | undefined
  excludeClass: string
  defaultViewportPadding: ViewportPadding
  allowTextSelection?: boolean | undefined
  /**
   * When true, the viewport is embedded inside a scrollable container (such as
   * the chat transcript): plain wheel events always pass through to the parent
   * scroller, and single-finger touch scroll passes through vertically until
   * the user zooms past fit.
   */
  inline?: boolean | undefined
  initialZoom?: ZoomMode | undefined
  getControlledZoom?: (() => ZoomMode | undefined) | undefined
  contentSize: Size2D | null
  layerCount?: number | undefined
  onZoomChange?: ((mode: ZoomMode) => void) | undefined
  onFitScaleChange?: ((fitScale: number | null) => void) | undefined
  onZoomRangeChange?: ((range: ZoomRange) => void) | undefined
  onInteract?: (() => void) | undefined
}

/** A pinch that began on a preview before the viewer mounted. */
export interface OpeningPinch {
  /** Point on the preview as fractions of its width and height. */
  anchor: Point2D
  /** Current midpoint of the fingers in client coordinates. */
  center: Point2D
  /** Current distance between the fingers relative to their initial separation. */
  factor: number
}

export interface PanZoomController {
  applyOpeningPinch: (pinch: OpeningPinch) => void
  setZoom: (mode: ZoomMode, opts?: { forceRefit?: boolean }) => void
  zoomIn: () => void
  zoomOut: () => void
  setContentSize: (size: Size2D | null) => void
  setLayerCount: (layerCount: number) => void
  setAllowTextSelection: (allow: boolean) => void
  setInline: (inline: boolean) => void
  getZoom: () => ZoomMode
  getFitScale: () => number | null
  getZoomRange: () => ZoomRange
  destroy: () => void
}

/**
 * Framework-free `@panzoom/panzoom` controller managing resize tracking,
 * pointer drag/pinch sessions with click suppression, wheel pan & focal zoom,
 * keyboard shortcuts (`+`/`=`/`-`/`0`/`1`/arrows), SVG text selection bypass,
 * and controlled or uncontrolled zoom ownership.
 */
export function createPanZoomController(options: PanZoomControllerOptions): PanZoomController {
  const {
    viewportEl,
    stageEl,
    surfaceEl,
    excludeClass,
    defaultViewportPadding,
  } = options
  const keyboardTargetEl = options.keyboardTargetEl ?? viewportEl
  const excludeSelector = `.${excludeClass}`

  let destroyed = false
  let contentSize: Size2D | null = options.contentSize
  let layerCount = Number.isFinite(options.layerCount) && (options.layerCount ?? 1) > 1
    ? options.layerCount!
    : 1
  let allowTextSelection = Boolean(options.allowTextSelection)
  let inline = Boolean(options.inline)
  let internalZoom: ZoomMode = options.initialZoom ?? 'fit'
  let viewportSize: Size2D = { w: 0, h: 0 }
  let stagePadding: ViewportPadding = defaultViewportPadding
  let currentFitScale: number | null = null
  let currentZoomRange = effectiveZoomRange(null, contentSize, readDevicePixelRatio(), layerCount)
  let pz: PanzoomObject | undefined
  let surfaceToken: symbol | undefined
  let lastWrittenTransform: { x: number, y: number, scale: number } | undefined

  // Shared controlled-zoom sync guard across `panzoomzoom` (touch pinch) and
  // `Ctrl/Meta+wheel` so a reactive parent echo does not re-zoom away from the
  // gesture's focal point.
  let syncedNumericScale: number | undefined
  let appliedZoomMode: ZoomMode | undefined
  let hasAppliedInitialZoom = false

  const isControlled = (): boolean => options.getControlledZoom?.() !== undefined
  const getZoom = (): ZoomMode => options.getControlledZoom?.() ?? internalZoom
  const isExcludedTarget = (target: EventTarget | null): boolean =>
    target instanceof Element && Boolean(target.closest(excludeSelector))

  const isZoomedPastFit = (): boolean => {
    if (!pz)
      return false
    const mode = getZoom()
    if (mode === 'fit')
      return false
    const fit = currentFitScale ?? 1
    return pz.getScale() > fit + SCALE_EPSILON
  }

  const syncTouchAction = () => {
    if (!pz)
      return
    const nextTouchAction = inline && !isZoomedPastFit()
      ? 'pan-y'
      : 'none'
    pz.setOptions({ touchAction: nextTouchAction })
    viewportEl.style.touchAction = nextTouchAction
  }

  const syncUserSelectStyles = () => {
    const value = allowTextSelection
      ? ''
      : 'none'
    viewportEl.style.userSelect = value
    stageEl.style.userSelect = value
    surfaceEl.style.userSelect = value
  }

  const clampPan = (instance: PanzoomObject) => {
    const current = instance.getPan()
    const clamped = clampPanCoords(
      current,
      instance.getScale(),
      contentSize,
      viewportSize,
      stagePadding,
    )
    if (Math.abs(clamped.x - current.x) > SCALE_EPSILON || Math.abs(clamped.y - current.y) > SCALE_EPSILON) {
      instance.pan(clamped.x, clamped.y, {
        relative: false,
        animate: false,
        force: true,
        silent: true,
      })
    }
  }

  let restorePending = !!options.panState?.point

  function commitGesture(instance: PanzoomObject) {
    clampPan(instance)
    if (options.panState && currentFitScale === null) {
      // Pending geometry must restore the reader's latest gesture, even
      // when Fit recalculates its scale and resets the live translation.
      const point = instance.getPan()
      options.panState.point = point
      restorePending = true
      instance.setOptions({ startX: point.x, startY: point.y })
    }
  }

  function savePan() {
    if (options.panState && pz && currentFitScale !== null && !restorePending)
      options.panState.point = pz.getPan()
  }

  function clearSavedPan() {
    restorePending = false
    if (options.panState)
      delete options.panState.point
  }

  function restorePan() {
    if (!pz || !restorePending || currentFitScale === null || !options.panState?.point)
      return
    restorePending = false
    const { x, y } = clampPanCoords(options.panState.point, pz.getScale(), contentSize, viewportSize, stagePadding)
    // Panzoom's constructor reads the start coordinates again in a timer.
    pz.setOptions({ startX: x, startY: y })
    pz.pan(x, y, { animate: false, force: true, relative: false })
  }

  const applyFit = (instance: PanzoomObject, animate: boolean) => {
    const targetScale = currentFitScale ?? 1
    instance.setOptions({ startScale: targetScale, startX: 0, startY: 0 })
    instance.reset({ animate: animate && !prefersReducedMotion(), force: true })
  }

  const refreshZoomRange = (notify?: boolean): ZoomRange => {
    const nextRange = effectiveZoomRange(currentFitScale, contentSize, readDevicePixelRatio(), layerCount)
    const changed = Math.abs(nextRange.min - currentZoomRange.min) > SCALE_EPSILON
      || Math.abs(nextRange.max - currentZoomRange.max) > SCALE_EPSILON
    currentZoomRange = nextRange
    if (pz && changed) {
      pz.setOptions({
        minScale: currentZoomRange.min,
        maxScale: currentZoomRange.max,
      })
    }
    if (changed || notify)
      options.onZoomRangeChange?.(currentZoomRange)
    return currentZoomRange
  }

  const notifyNumericScale = (scale: number) => {
    const current = getZoom()
    if (typeof current === 'number' && Math.abs(current - scale) <= SCALE_EPSILON)
      return
    if (!isControlled()) {
      internalZoom = scale
      appliedZoomMode = scale
      options.onZoomChange?.(scale)
      return
    }
    syncedNumericScale = scale
    options.onZoomChange?.(scale)
    if (syncedNumericScale !== undefined) {
      const after = options.getControlledZoom?.()
      if (typeof after !== 'number' || Math.abs(after - scale) > SCALE_EPSILON) {
        syncedNumericScale = undefined
        // The wrapped Panzoom instance moved to `scale`, diverging from the
        // controlled mode; clear `appliedZoomMode` so a subsequent `setZoom`
        // restoring the controlled mode is not dropped as a no-op.
        appliedZoomMode = undefined
      }
    }
  }

  const clampScale = (scale: number) => clampZoomScale(scale, currentZoomRange.min, currentZoomRange.max)

  const reconcileLiveScale = () => {
    if (!pz)
      return
    const mode = getZoom()
    if (mode === 'fit')
      return
    const liveScale = pz.getScale()
    const targetScale = clampScale(mode === 'actual'
      ? 1
      : liveScale)
    if (Math.abs(targetScale - liveScale) > SCALE_EPSILON) {
      pz.zoom(targetScale, { animate: false, force: true })
      clampPan(pz)
      if (typeof mode === 'number' && currentFitScale !== null)
        notifyNumericScale(targetScale)
    }
  }

  const applyZoom = (
    mode: ZoomMode,
    { forceRefit = false, gainedGeometry = false }: { forceRefit?: boolean, gainedGeometry?: boolean } = {},
  ) => {
    refreshZoomRange()
    const normalizedMode: ZoomMode = typeof mode === 'number'
      ? clampScale(mode)
      : mode
    if (!isControlled() && !gainedGeometry) {
      internalZoom = currentFitScale === null && typeof mode === 'number' && Number.isFinite(mode) && mode > 0
        ? mode
        : normalizedMode
    }
    if (!pz)
      return

    if (!gainedGeometry && typeof normalizedMode === 'number' && syncedNumericScale !== undefined && Math.abs(normalizedMode - syncedNumericScale) <= SCALE_EPSILON) {
      syncedNumericScale = undefined
      appliedZoomMode = normalizedMode
      hasAppliedInitialZoom = true
      return
    }
    syncedNumericScale = undefined

    if (!forceRefit && !gainedGeometry && sameZoomMode(appliedZoomMode, normalizedMode)) {
      // A display change can alter the allowed scale without resizing the viewport.
      if (normalizedMode === 'actual') {
        reconcileLiveScale()
        syncTouchAction()
      }
      return
    }

    const isInitial = !hasAppliedInitialZoom
    const animate = !isInitial && !gainedGeometry && !prefersReducedMotion()
    hasAppliedInitialZoom = true

    if (normalizedMode === 'fit') {
      if (!isInitial || forceRefit)
        clearSavedPan()
      const animateFit = !isInitial && (forceRefit || appliedZoomMode !== 'fit')
      appliedZoomMode = normalizedMode
      applyFit(pz, animateFit)
      syncTouchAction()
      return
    }

    appliedZoomMode = normalizedMode
    if (normalizedMode === 'actual') {
      pz.zoom(clampScale(1), { animate, force: true })
      clampPan(pz)
      syncTouchAction()
      return
    }

    pz.zoom(normalizedMode, {
      animate,
      force: true,
    })
    clampPan(pz)
    if (gainedGeometry)
      notifyNumericScale(normalizedMode)
    syncTouchAction()
  }

  const updateMetrics = (
    nextViewportSize: Size2D,
    nextStagePadding: ViewportPadding,
    opts?: { applyFitOnChange?: boolean, notifyInitial?: boolean },
  ) => {
    viewportSize = nextViewportSize
    stagePadding = nextStagePadding
    const nextFit = computeFitScale(contentSize, viewportSize, stagePadding)
    const gainedGeometry = currentFitScale === null && nextFit !== null
    const fitChanged = !sameFitScale(nextFit, currentFitScale)
    currentFitScale = nextFit
    refreshZoomRange(opts?.notifyInitial)
    if (fitChanged || opts?.notifyInitial)
      options.onFitScaleChange?.(currentFitScale)
    if (pz) {
      const mode = getZoom()
      if (mode === 'fit') {
        if (opts?.applyFitOnChange && fitChanged)
          applyFit(pz, false)
      }
      else if (gainedGeometry) {
        // The scale applied before measurement may use provisional limits.
        applyZoom(mode, { gainedGeometry: true })
      }
      else {
        reconcileLiveScale()
      }
      restorePan()
    }
    syncTouchAction()
  }

  const requestKeyZoom = (next: ZoomMode) => {
    if (!pz)
      return
    options.onInteract?.()
    if (next === 'fit' && getZoom() === 'fit') {
      // Pan is uncontrolled and `'fit' -> 'fit'` is a parent signal no-op, so
      // recenter immediately before notifying the parent.
      applyZoom('fit', { forceRefit: true })
      options.onZoomChange?.('fit')
      return
    }
    if (isControlled()) {
      if (next === 'actual' && getZoom() === 'actual')
        applyZoom(next)
      options.onZoomChange?.(next)
      return
    }
    applyZoom(next)
    options.onZoomChange?.(next)
  }

  // Initial measurement + ResizeObserver setup.
  updateMetrics(
    readViewportContentSize(viewportEl) ?? viewportSize,
    readStagePadding(stageEl, defaultViewportPadding),
    { applyFitOnChange: true, notifyInitial: true },
  )
  const observer = createRafResizeObserver(([entry]) => {
    if (destroyed || !entry)
      return
    const { width, height } = entry.contentRect
    if (width <= 0 || height <= 0)
      return
    updateMetrics(
      { w: width, h: height },
      readStagePadding(stageEl, defaultViewportPadding),
      { applyFitOnChange: true },
    )
  })
  observer?.observe(viewportEl)

  let detachConnectedListeners: (() => void) | undefined

  if (surfaceEl.isConnected) {
    surfaceToken = Symbol('panzoom-surface')
    activeSurfaceTokens.set(surfaceEl, surfaceToken)

    pz = Panzoom(surfaceEl, {
      minScale: currentZoomRange.min,
      maxScale: currentZoomRange.max,
      step: ZOOM_STEP,
      canvas: true,
      pinchAndPan: true,
      noBind: true,
      excludeClass,
      // Do not suppress default pointerdown behavior or stop propagation so
      // clicking the stage focuses the viewport (enabling keyboard shortcuts),
      // clears SVG text selection, and lets descendant/ancestor listeners run.
      handleStartEvent: () => {},
      setTransform: (elem, value, panzoomOpts) => {
        if (destroyed) {
          // @panzoom/panzoom copies options before queuing rAF, so destroy()'s
          // pz.setOptions({ silent: true }) does not reach in-flight frames.
          // Mutating panzoomOpts silences the trigger calls that follow setTransform.
          if (panzoomOpts)
            panzoomOpts.silent = true
          if (!activeSurfaceTokens.has(elem))
            elem.style.transition = ''
          return
        }
        // Coalesce same-frame zoom+clampPan or rapid pinch bursts: skip writing
        // superseded intermediate transforms that no longer match live state.
        if (pz) {
          const liveScale = pz.getScale()
          const livePan = pz.getPan()
          if (
            Math.abs(value.scale - liveScale) > SCALE_EPSILON
            || Math.abs(value.x - livePan.x) > SCALE_EPSILON
            || Math.abs(value.y - livePan.y) > SCALE_EPSILON
          ) {
            return
          }
        }
        if (
          lastWrittenTransform !== undefined
          && elem.style.transform !== ''
          && Math.abs(value.scale - lastWrittenTransform.scale) <= SCALE_EPSILON
          && Math.abs(value.x - lastWrittenTransform.x) <= SCALE_EPSILON
          && Math.abs(value.y - lastWrittenTransform.y) <= SCALE_EPSILON
        ) {
          return
        }
        lastWrittenTransform = { x: value.x, y: value.y, scale: value.scale }
        Panzoom.defaultOptions.setTransform?.(elem, value, panzoomOpts)
      },
    })
    syncUserSelectStyles()
    applyZoom(getZoom())
    restorePan()
    syncTouchAction()

    const detachDragSession = attachPointerDragSession({
      viewportEl,
      pz,
      isExcludedTarget,
      allowTextSelection: () => allowTextSelection,
      shouldDeferSingleTouch: () => inline && !isZoomedPastFit(),
      clampPan: commitGesture,
      onInteract: options.onInteract,
    })

    const onPanzoomZoom = (event: Event) => {
      if (!pz)
        return
      const detail = (event as CustomEvent<PanzoomEventDetail>).detail
      if (!detail?.originalEvent)
        return
      if (Math.abs(detail.scale - pz.getScale()) > SCALE_EPSILON)
        return
      options.onInteract?.()
      notifyNumericScale(detail.scale)
      syncTouchAction()
    }

    const onWheel = (event: WheelEvent) => {
      if (!pz || isExcludedTarget(event.target))
        return
      const isZoomGesture = event.ctrlKey || event.metaKey
      if (inline && !isZoomGesture)
        return
      event.preventDefault()
      options.onInteract?.()

      if (isZoomGesture) {
        const range = refreshZoomRange()
        const toScale = wheelZoomScale(
          pz.getScale(),
          event.deltaY,
          event.deltaMode,
          range.min,
          range.max,
          viewportSize.h,
        )
        if (hasPositiveStageEffectiveArea(stageEl)) {
          pz.zoomToPoint(
            toScale,
            { clientX: event.clientX, clientY: event.clientY },
            { animate: false, force: true },
          )
        }
        else {
          pz.zoom(toScale, { animate: false, force: true })
        }
        commitGesture(pz)
        notifyNumericScale(toScale)
        syncTouchAction()
        return
      }

      const dx = normalizeWheelDelta(event.deltaX, event.deltaMode, viewportSize.w)
      const dy = normalizeWheelDelta(event.deltaY, event.deltaMode, viewportSize.h)
      const scale = pz.getScale() || 1
      pz.pan(-dx / scale, -dy / scale, {
        relative: true,
        animate: false,
      })
      commitGesture(pz)
    }

    const onKeyDown = (event: KeyboardEvent) => {
      if (!pz || event.defaultPrevented || isExcludedTarget(event.target))
        return
      if (event.ctrlKey || event.metaKey || event.altKey)
        return
      if (isTypingElement(event.target instanceof Element
        ? event.target
        : null)) {
        return
      }

      switch (event.key) {
        case '+':
        case '=':
          event.preventDefault()
          refreshZoomRange()
          requestKeyZoom(zoomIn(getZoom(), currentFitScale, contentSize, readDevicePixelRatio(), layerCount))
          break
        case '-':
          event.preventDefault()
          refreshZoomRange()
          requestKeyZoom(zoomOut(getZoom(), currentFitScale, contentSize, readDevicePixelRatio(), layerCount))
          break
        case '0':
          event.preventDefault()
          requestKeyZoom('fit')
          break
        case '1':
          event.preventDefault()
          requestKeyZoom('actual')
          break
        case 'ArrowUp':
        case 'ArrowDown':
        case 'ArrowLeft':
        case 'ArrowRight': {
          event.preventDefault()
          options.onInteract?.()
          const step = KEYBOARD_PAN_STEP_PX / (pz.getScale() || 1)
          const dx = event.key === 'ArrowLeft'
            ? step
            : event.key === 'ArrowRight'
              ? -step
              : 0
          const dy = event.key === 'ArrowUp'
            ? step
            : event.key === 'ArrowDown'
              ? -step
              : 0
          pz.pan(dx, dy, { relative: true, animate: !prefersReducedMotion() })
          commitGesture(pz)
          break
        }
        default:
          break
      }
    }

    // Prevent WebKit's native Safari/iOS pinch-magnification gesture from
    // fighting Panzoom when pinching over the viewport.
    const onWebKitGesture = (event: Event) => {
      if (isExcludedTarget(event.target))
        return
      event.preventDefault()
    }

    viewportEl.addEventListener('wheel', onWheel, { passive: false })
    viewportEl.addEventListener('gesturestart', onWebKitGesture, { passive: false })
    viewportEl.addEventListener('gesturechange', onWebKitGesture, { passive: false })
    surfaceEl.addEventListener('panzoomzoom', onPanzoomZoom)
    keyboardTargetEl.addEventListener('keydown', onKeyDown)

    detachConnectedListeners = () => {
      detachDragSession()
      viewportEl.removeEventListener('wheel', onWheel)
      viewportEl.removeEventListener('gesturestart', onWebKitGesture)
      viewportEl.removeEventListener('gesturechange', onWebKitGesture)
      surfaceEl.removeEventListener('panzoomzoom', onPanzoomZoom)
      keyboardTargetEl.removeEventListener('keydown', onKeyDown)
    }
  }

  return {
    applyOpeningPinch: ({ anchor, center, factor }) => {
      if (!pz || !contentSize || currentFitScale === null)
        return
      const scale = clampScale(currentFitScale * factor)
      const rect = viewportEl.getBoundingClientRect()
      const originX = rect.left + (rect.width + stagePadding.left - stagePadding.right) / 2
      const originY = rect.top + (rect.height + stagePadding.top - stagePadding.bottom) / 2
      // Panzoom translates before scaling. Keep the pixel that started
      // between the fingers at their current midpoint, even at the zoom limit.
      const pan = clampPanCoords({
        x: (center.x - originX) / scale - (anchor.x - 0.5) * contentSize.w,
        y: (center.y - originY) / scale - (anchor.y - 0.5) * contentSize.h,
      }, scale, contentSize, viewportSize, stagePadding)
      // Panzoom reads these again in its deferred initial pan.
      pz.setOptions({ startX: pan.x, startY: pan.y })
      pz.zoom(scale, { animate: false, force: true })
      pz.pan(pan.x, pan.y, { animate: false, force: true })
      notifyNumericScale(scale)
      syncTouchAction()
    },
    setZoom: (mode, opts) => {
      if (destroyed)
        return
      applyZoom(mode, opts)
    },
    zoomIn: () => {
      if (destroyed)
        return
      refreshZoomRange()
      requestKeyZoom(zoomIn(getZoom(), currentFitScale, contentSize, readDevicePixelRatio(), layerCount))
    },
    zoomOut: () => {
      if (destroyed)
        return
      refreshZoomRange()
      requestKeyZoom(zoomOut(getZoom(), currentFitScale, contentSize, readDevicePixelRatio(), layerCount))
    },
    setContentSize: (size) => {
      if (destroyed || sameSize(contentSize, size))
        return
      savePan()
      restorePending = !!options.panState?.point
      contentSize = size
      updateMetrics(viewportSize, stagePadding, { applyFitOnChange: true })
    },
    setLayerCount: (nextLayerCount) => {
      const normalized = Number.isFinite(nextLayerCount) && nextLayerCount > 1
        ? nextLayerCount
        : 1
      if (destroyed || layerCount === normalized)
        return
      layerCount = normalized
      refreshZoomRange()
      reconcileLiveScale()
      syncTouchAction()
    },
    setAllowTextSelection: (allow) => {
      if (destroyed || allowTextSelection === allow)
        return
      allowTextSelection = allow
      if (pz)
        syncUserSelectStyles()
    },
    setInline: (nextInline) => {
      if (destroyed || inline === nextInline)
        return
      inline = nextInline
      syncTouchAction()
    },
    getZoom,
    getFitScale: () => currentFitScale,
    getZoomRange: () => refreshZoomRange(),
    destroy: () => {
      if (destroyed)
        return
      savePan()
      destroyed = true
      if (surfaceToken !== undefined && activeSurfaceTokens.get(surfaceEl) === surfaceToken)
        activeSurfaceTokens.delete(surfaceEl)
      observer?.disconnect()
      detachConnectedListeners?.()
      if (pz) {
        pz.setOptions({ silent: true })
        pz.resetStyle()
        pz.destroy()
        pz = undefined
        surfaceEl.style.transform = ''
        surfaceEl.style.transition = ''
        viewportEl.style.touchAction = ''
        viewportEl.style.userSelect = ''
        stageEl.style.userSelect = ''
        surfaceEl.style.userSelect = ''
      }
    },
  }
}
