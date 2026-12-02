import type { PanzoomEventDetail, PanzoomObject } from '@panzoom/panzoom'
import type { Size2D, ViewportPadding, ZoomMode } from './panZoomMath'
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
  wheelZoomScale,
  ZOOM_STEP,
  zoomIn,
  zoomOut,
} from './panZoomMath'

const DRAG_THRESHOLD_PX = 4
const KEYBOARD_PAN_STEP_PX = 48
const SCALE_EPSILON = 1e-6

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

function isSvgTextTarget(target: EventTarget | null): boolean {
  return target instanceof Element && Boolean(target.closest('svg text, svg tspan'))
}

export interface PanZoomControllerOptions {
  viewportEl: HTMLElement
  stageEl: HTMLElement
  surfaceEl: HTMLElement
  keyboardTargetEl?: HTMLElement | undefined
  excludeClass: string
  defaultViewportPadding: ViewportPadding
  allowTextSelection?: boolean | undefined
  initialZoom?: ZoomMode | undefined
  getControlledZoom?: (() => ZoomMode | undefined) | undefined
  contentSize: Size2D | null
  onZoomChange?: ((mode: ZoomMode) => void) | undefined
  onFitScaleChange?: ((fitScale: number | null) => void) | undefined
  onInteract?: (() => void) | undefined
}

export interface PanZoomController {
  setZoom: (mode: ZoomMode, opts?: { forceRefit?: boolean }) => void
  setContentSize: (size: Size2D | null) => void
  setAllowTextSelection: (allow: boolean) => void
  getZoom: () => ZoomMode
  getFitScale: () => number | null
  refresh: () => void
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
  let allowTextSelection = Boolean(options.allowTextSelection)
  let internalZoom: ZoomMode = options.initialZoom ?? 'fit'
  let viewportSize: Size2D = { w: 0, h: 0 }
  let stagePadding: ViewportPadding = readStagePadding(stageEl, defaultViewportPadding)
  let currentFitScale: number | null = null
  let currentZoomRange = effectiveZoomRange(null)
  let pz: PanzoomObject | undefined

  // Shared controlled-zoom sync guard across `panzoomzoom` (touch pinch) and
  // `Ctrl/Meta+wheel` so a reactive parent echo does not re-zoom away from the
  // gesture's focal point.
  let syncedNumericScale: number | undefined
  let appliedZoomMode: ZoomMode | undefined

  const isControlled = (): boolean => options.getControlledZoom?.() !== undefined
  const getZoom = (): ZoomMode => options.getControlledZoom?.() ?? internalZoom
  const isExcludedTarget = (target: EventTarget | null): boolean =>
    target instanceof Element && Boolean(target.closest(excludeSelector))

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

  const applyFit = (instance: PanzoomObject, animate: boolean) => {
    const targetScale = currentFitScale ?? 1
    instance.setOptions({ startScale: targetScale, startX: 0, startY: 0 })
    instance.reset({ animate: animate && !prefersReducedMotion(), force: true })
  }

  const updateMetrics = (
    nextViewportSize: Size2D,
    nextStagePadding: ViewportPadding,
    opts?: { applyFitOnChange?: boolean, forceFitInFitMode?: boolean, notifyInitial?: boolean },
  ) => {
    viewportSize = nextViewportSize
    stagePadding = nextStagePadding
    const nextFit = computeFitScale(contentSize, viewportSize, stagePadding)
    const fitChanged = nextFit !== currentFitScale
    currentFitScale = nextFit
    currentZoomRange = effectiveZoomRange(nextFit)
    if (pz) {
      pz.setOptions({
        minScale: currentZoomRange.min,
        maxScale: currentZoomRange.max,
      })
    }
    if (fitChanged || opts?.notifyInitial)
      options.onFitScaleChange?.(currentFitScale)
    if (pz && getZoom() === 'fit' && (opts?.forceFitInFitMode || (opts?.applyFitOnChange && fitChanged)))
      applyFit(pz, false)
  }

  const measureAndSync = (forceFitInFitMode: boolean, notifyInitial = false) => {
    const nextPadding = readStagePadding(stageEl, defaultViewportPadding)
    const rect = viewportEl.getBoundingClientRect()
    const nextViewport = rect.width > 0 && rect.height > 0
      ? { w: rect.width, h: rect.height }
      : viewportSize
    updateMetrics(nextViewport, nextPadding, {
      applyFitOnChange: true,
      forceFitInFitMode,
      notifyInitial,
    })
  }

  const applyZoom = (mode: ZoomMode, opts?: { forceRefit?: boolean }) => {
    if (!pz)
      return

    if (typeof mode === 'number' && syncedNumericScale !== undefined && Math.abs(mode - syncedNumericScale) <= SCALE_EPSILON) {
      syncedNumericScale = undefined
      appliedZoomMode = mode
      if (!isControlled())
        internalZoom = mode
      return
    }
    syncedNumericScale = undefined

    const forceRefit = Boolean(opts?.forceRefit)
    if (!forceRefit && sameZoomMode(appliedZoomMode, mode)) {
      if (!isControlled())
        internalZoom = mode
      return
    }

    const isInitial = appliedZoomMode === undefined
    const animate = !isInitial && !prefersReducedMotion()

    if (mode === 'fit') {
      const animateFit = !isInitial && (forceRefit || appliedZoomMode !== 'fit')
      appliedZoomMode = mode
      if (!isControlled())
        internalZoom = mode
      applyFit(pz, animateFit)
      return
    }

    appliedZoomMode = mode
    if (!isControlled())
      internalZoom = mode
    if (mode === 'actual') {
      pz.zoom(1, { animate, force: true })
      clampPan(pz)
      return
    }

    pz.zoom(clampZoomScale(mode, currentZoomRange.min, currentZoomRange.max), {
      animate,
      force: true,
    })
    clampPan(pz)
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
      if (typeof after !== 'number' || Math.abs(after - scale) > SCALE_EPSILON)
        syncedNumericScale = undefined
    }
  }

  const requestKeyZoom = (next: ZoomMode) => {
    if (!pz)
      return
    options.onInteract?.()
    if (next === 'fit' && getZoom() === 'fit') {
      // Pan is uncontrolled and `'fit' -> 'fit'` is a parent signal no-op, so
      // recenter immediately before notifying the parent.
      applyFit(pz, true)
      appliedZoomMode = 'fit'
      if (!isControlled())
        internalZoom = 'fit'
      options.onZoomChange?.('fit')
      return
    }
    if (isControlled()) {
      options.onZoomChange?.(next)
      return
    }
    applyZoom(next)
    options.onZoomChange?.(next)
  }

  // Initial measurement + ResizeObserver setup.
  measureAndSync(false, true)
  const observer = createRafResizeObserver(([entry]) => {
    if (destroyed || !entry)
      return
    updateMetrics(
      { w: entry.contentRect.width, h: entry.contentRect.height },
      readStagePadding(stageEl, defaultViewportPadding),
      { applyFitOnChange: true },
    )
  })
  observer?.observe(viewportEl)

  if (!surfaceEl.isConnected) {
    return {
      setZoom: (mode) => {
        if (!destroyed && !isControlled())
          internalZoom = mode
      },
      setContentSize: (size) => {
        if (destroyed || sameSize(contentSize, size))
          return
        contentSize = size
        updateMetrics(viewportSize, stagePadding)
      },
      setAllowTextSelection: (allow) => {
        if (!destroyed)
          allowTextSelection = allow
      },
      getZoom,
      getFitScale: () => currentFitScale,
      refresh: () => {
        if (!destroyed)
          measureAndSync(false)
      },
      destroy: () => {
        if (destroyed)
          return
        destroyed = true
        observer?.disconnect()
      },
    }
  }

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
  })
  syncUserSelectStyles()
  applyZoom(getZoom())

  const activePointers = new Map<number, { startX: number, startY: number }>()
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
      }, 0)
    }
  }

  const releaseAllPointers = () => {
    if (pz) {
      for (const pointerId of activePointers.keys())
        pz.handleUp({ pointerId } as PointerEvent)
    }
    activePointers.clear()
    finishSessionIfIdle()
  }

  function onDocumentPointerMove(event: PointerEvent) {
    if (!pz)
      return
    const origin = activePointers.get(event.pointerId)
    if (!origin)
      return
    if (event.pointerType === 'mouse' && event.buttons === 0) {
      releaseAllPointers()
      return
    }
    if (!movedBeyondThreshold) {
      if (Math.hypot(event.clientX - origin.startX, event.clientY - origin.startY) > DRAG_THRESHOLD_PX) {
        movedBeyondThreshold = true
        options.onInteract?.()
      }
    }
    pz.handleMove(event)
    clampPan(pz)
  }

  function onDocumentPointerEnd(event: PointerEvent) {
    if (!pz || !activePointers.has(event.pointerId))
      return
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

    if (!pz)
      return
    if (event.pointerType === 'mouse' && event.button !== 0)
      return
    if (isExcludedTarget(event.target))
      return
    if (allowTextSelection && event.pointerType === 'mouse' && isSvgTextTarget(event.target))
      return

    if (activePointers.size === 0) {
      movedBeyondThreshold = false
      attachDocumentPointerListeners()
    }
    activePointers.set(event.pointerId, { startX: event.clientX, startY: event.clientY })
    if (activePointers.size >= 2) {
      movedBeyondThreshold = true
      options.onInteract?.()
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
  }

  const onWheel = (event: WheelEvent) => {
    if (!pz || isExcludedTarget(event.target))
      return
    event.preventDefault()
    options.onInteract?.()

    if (event.ctrlKey || event.metaKey) {
      const toScale = wheelZoomScale(
        pz.getScale(),
        event.deltaY,
        event.deltaMode,
        currentZoomRange.min,
        currentZoomRange.max,
        viewportSize.h,
      )
      const stageRect = stageEl.getBoundingClientRect()
      if (stageRect.width > 0 && stageRect.height > 0) {
        pz.zoomToPoint(
          toScale,
          { clientX: event.clientX, clientY: event.clientY },
          { animate: false, force: true },
        )
      }
      else {
        pz.zoom(toScale, { animate: false, force: true })
      }
      clampPan(pz)
      notifyNumericScale(toScale)
      return
    }

    const dx = normalizeWheelDelta(event.deltaX, event.deltaMode, viewportSize.w)
    const dy = normalizeWheelDelta(event.deltaY, event.deltaMode, viewportSize.h)
    const scale = pz.getScale() || 1
    pz.pan(-dx / scale, -dy / scale, {
      relative: true,
      animate: false,
    })
    clampPan(pz)
  }

  const onKeyDown = (event: KeyboardEvent) => {
    if (!pz)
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
        requestKeyZoom(zoomIn(getZoom(), currentFitScale))
        break
      case '-':
        event.preventDefault()
        requestKeyZoom(zoomOut(getZoom(), currentFitScale))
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
        clampPan(pz)
        break
      }
      default:
        break
    }
  }

  viewportEl.addEventListener('pointerdown', onPointerDownCapture, { capture: true })
  viewportEl.addEventListener('click', onClickCapture, { capture: true })
  viewportEl.addEventListener('wheel', onWheel, { passive: false })
  surfaceEl.addEventListener('panzoomzoom', onPanzoomZoom)
  keyboardTargetEl.addEventListener('keydown', onKeyDown)

  return {
    setZoom: (mode, opts) => {
      if (destroyed)
        return
      applyZoom(mode, opts)
    },
    setContentSize: (size) => {
      if (destroyed || sameSize(contentSize, size))
        return
      contentSize = size
      updateMetrics(viewportSize, stagePadding, { applyFitOnChange: true })
    },
    setAllowTextSelection: (allow) => {
      if (destroyed || allowTextSelection === allow)
        return
      allowTextSelection = allow
      syncUserSelectStyles()
    },
    getZoom,
    getFitScale: () => currentFitScale,
    refresh: () => {
      if (!destroyed)
        measureAndSync(true)
    },
    destroy: () => {
      if (destroyed)
        return
      destroyed = true
      clearSuppressTimer()
      detachDocumentPointerListeners()
      activePointers.clear()
      observer?.disconnect()
      viewportEl.removeEventListener('pointerdown', onPointerDownCapture, { capture: true })
      viewportEl.removeEventListener('click', onClickCapture, { capture: true })
      viewportEl.removeEventListener('wheel', onWheel)
      surfaceEl.removeEventListener('panzoomzoom', onPanzoomZoom)
      keyboardTargetEl.removeEventListener('keydown', onKeyDown)
      if (pz) {
        pz.resetStyle()
        pz.destroy()
        pz = undefined
      }
    },
  }
}
