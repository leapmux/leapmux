import type { PanzoomEventDetail, PanzoomObject } from '@panzoom/panzoom'
import type { JSX } from 'solid-js'
import type { Size2D, ViewportPadding, ZoomMode } from './panZoomMath'
import Panzoom from '@panzoom/panzoom'
import { createEffect, createMemo, createSignal, onCleanup, onMount, untrack } from 'solid-js'
import { joinClassNames } from '~/lib/classNames'
import { createOwnedTimers } from '~/lib/ownedTimers'
import { prefersReducedMotion } from '~/lib/prefersReducedMotion'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { isTypingElement } from '~/lib/textInputBehavior'
import { floatingToolbarClearancePx } from '~/styles/tokens'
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
import { PanZoomToolbar } from './PanZoomToolbar'
import * as styles from './PanZoomViewport.css'
import { dismissActiveTooltip } from './Tooltip'

// Fallback matching `.stage` padding (`${floatingToolbarClearance} var(--space-4) var(--space-4)`)
// at the default 16px root font-size when stylesheets are not computed (e.g. jsdom).
const DEFAULT_VIEWPORT_PADDING: ViewportPadding = {
  top: floatingToolbarClearancePx,
  right: 16,
  bottom: 16,
  left: 16,
}

function sameViewportPadding(a: ViewportPadding, b: ViewportPadding): boolean {
  return a.top === b.top && a.right === b.right && a.bottom === b.bottom && a.left === b.left
}

function readStagePadding(el: HTMLElement): ViewportPadding {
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
  return DEFAULT_VIEWPORT_PADDING
}
const DRAG_THRESHOLD_PX = 4
const KEYBOARD_PAN_STEP_PX = 48
const SCALE_EPSILON = 1e-6

function isExcludedTarget(target: EventTarget | null): boolean {
  return target instanceof Element && Boolean(target.closest(`.${styles.PANZOOM_EXCLUDE_CLASS}`))
}

function isSvgTextTarget(target: EventTarget | null): boolean {
  return target instanceof Element && Boolean(target.closest('svg text, svg tspan'))
}

export interface PanZoomViewportProps {
  contentSize: Size2D | null
  zoom?: ZoomMode | undefined
  onZoomChange?: ((mode: ZoomMode) => void) | undefined
  allowTextSelection?: boolean | undefined
  extraActions?: JSX.Element | undefined
  class?: string | undefined
  children: JSX.Element
}

/**
 * Shared `@panzoom/panzoom`-powered pan/zoom stage with floating toolbar,
 * wheel zoom-to-cursor, plain-wheel pan, touch pinch-to-zoom, optional SVG text
 * selection, drag-threshold click suppression, and keyboard shortcuts.
 */
export function PanZoomViewport(props: PanZoomViewportProps): JSX.Element {
  let viewportEl!: HTMLDivElement
  let stageEl!: HTMLDivElement
  let surfaceEl!: HTMLDivElement

  const [internalZoom, setInternalZoom] = createSignal<ZoomMode>('fit')
  const [viewportSize, setViewportSize] = createSignal<Size2D>({ w: 0, h: 0 })
  const [stagePadding, setStagePadding] = createSignal<ViewportPadding>(DEFAULT_VIEWPORT_PADDING, {
    equals: sameViewportPadding,
  })
  const [panzoom, setPanzoom] = createSignal<PanzoomObject | undefined>(undefined)

  const activeZoom = () => props.zoom ?? internalZoom()
  const setZoomMode = (mode: ZoomMode) => {
    if (props.zoom === undefined)
      setInternalZoom(mode)
    props.onZoomChange?.(mode)
  }

  const fitScale = createMemo(() => computeFitScale(props.contentSize, viewportSize(), stagePadding()))
  const zoomRange = createMemo(() => effectiveZoomRange(fitScale()))

  // Shared controlled-zoom sync guard across both `panzoomzoom` (touch pinch)
  // and `Ctrl/Meta+wheel` so the reactive zoom effect does not re-zoom away
  // from the gesture's focal point.
  let syncedNumericScale: number | undefined
  let prevZoomMode: ZoomMode | undefined

  const notifyNumericScale = (scale: number) => {
    const current = untrack(activeZoom)
    if (typeof current === 'number' && Math.abs(current - scale) <= SCALE_EPSILON)
      return
    syncedNumericScale = scale
    setZoomMode(scale)
    if (syncedNumericScale !== undefined) {
      const after = untrack(activeZoom)
      if (typeof after !== 'number' || Math.abs(after - scale) > SCALE_EPSILON)
        syncedNumericScale = undefined
    }
  }

  const clampPan = (pz: PanzoomObject) => {
    const current = pz.getPan()
    const clamped = clampPanCoords(
      current,
      pz.getScale(),
      props.contentSize,
      untrack(viewportSize),
      untrack(stagePadding),
    )
    if (Math.abs(clamped.x - current.x) > SCALE_EPSILON || Math.abs(clamped.y - current.y) > SCALE_EPSILON) {
      pz.pan(clamped.x, clamped.y, {
        relative: false,
        animate: false,
        force: true,
        silent: true,
      })
    }
  }

  const applyFit = (pz: PanzoomObject, animate: boolean) => {
    const targetScale = fitScale() ?? 1
    pz.setOptions({ startScale: targetScale, startX: 0, startY: 0 })
    pz.reset({ animate: animate && !prefersReducedMotion(), force: true })
  }

  const handleZoomChange = (mode: ZoomMode) => {
    dismissActiveTooltip()
    if (mode === 'fit' && activeZoom() === 'fit') {
      const pz = panzoom()
      if (pz)
        applyFit(pz, true)
    }
    setZoomMode(mode)
  }

  const syncUserSelectStyles = () => {
    if (!viewportEl || !stageEl || !surfaceEl)
      return
    const value = props.allowTextSelection ? '' : 'none'
    viewportEl.style.userSelect = value
    stageEl.style.userSelect = value
    surfaceEl.style.userSelect = value
  }

  onMount(() => {
    if (!viewportEl || !stageEl || !surfaceEl)
      return

    setStagePadding(readStagePadding(stageEl))
    const rect = viewportEl.getBoundingClientRect()
    if (rect.width > 0 && rect.height > 0)
      setViewportSize({ w: rect.width, h: rect.height })

    const observer = createRafResizeObserver(([entry]) => {
      if (entry) {
        setViewportSize({ w: entry.contentRect.width, h: entry.contentRect.height })
        setStagePadding(readStagePadding(stageEl))
      }
    })
    observer?.observe(viewportEl)
    onCleanup(() => observer?.disconnect())

    if (!surfaceEl.isConnected)
      return

    const initialRange = zoomRange()
    const pz = Panzoom(surfaceEl, {
      minScale: initialRange.min,
      maxScale: initialRange.max,
      step: ZOOM_STEP,
      canvas: true,
      pinchAndPan: true,
      noBind: true,
      excludeClass: styles.PANZOOM_EXCLUDE_CLASS,
      // Do not suppress default pointerdown behavior or stop propagation so
      // clicking the stage focuses the viewport (enabling keyboard shortcuts),
      // clears SVG text selection, and lets descendant/ancestor listeners run.
      handleStartEvent: () => {},
    })
    syncUserSelectStyles()
    setPanzoom(pz)

    const timers = createOwnedTimers()
    const activePointers = new Map<number, { startX: number, startY: number }>()
    let docListenersAttached = false
    let movedBeyondThreshold = false
    let suppressNextClick = false
    let cancelSuppressTimer: (() => void) | undefined

    const clearSuppressTimer = () => {
      cancelSuppressTimer?.()
      cancelSuppressTimer = undefined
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
        cancelSuppressTimer = timers.after(0, () => {
          cancelSuppressTimer = undefined
          suppressNextClick = false
        })
      }
    }

    const releaseAllPointers = () => {
      for (const pointerId of activePointers.keys())
        pz.handleUp({ pointerId } as PointerEvent)
      activePointers.clear()
      finishSessionIfIdle()
    }

    function onDocumentPointerMove(event: PointerEvent) {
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
          dismissActiveTooltip()
        }
      }
      pz.handleMove(event)
      clampPan(pz)
    }

    function onDocumentPointerEnd(event: PointerEvent) {
      if (!activePointers.has(event.pointerId))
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

      if (event.pointerType === 'mouse' && event.button !== 0)
        return
      if (isExcludedTarget(event.target))
        return
      if (props.allowTextSelection && event.pointerType === 'mouse' && isSvgTextTarget(event.target))
        return

      if (activePointers.size === 0) {
        movedBeyondThreshold = false
        attachDocumentPointerListeners()
      }
      activePointers.set(event.pointerId, { startX: event.clientX, startY: event.clientY })
      if (activePointers.size >= 2) {
        movedBeyondThreshold = true
        dismissActiveTooltip()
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
      const detail = (event as CustomEvent<PanzoomEventDetail>).detail
      if (!detail?.originalEvent)
        return
      if (Math.abs(detail.scale - pz.getScale()) > SCALE_EPSILON)
        return
      dismissActiveTooltip()
      notifyNumericScale(detail.scale)
    }

    const onWheel = (event: WheelEvent) => {
      if (isExcludedTarget(event.target))
        return
      event.preventDefault()
      dismissActiveTooltip()

      const vSize = viewportSize()
      if (event.ctrlKey || event.metaKey) {
        const range = zoomRange()
        const toScale = wheelZoomScale(
          pz.getScale(),
          event.deltaY,
          event.deltaMode,
          range.min,
          range.max,
          vSize.h,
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

      const dx = normalizeWheelDelta(event.deltaX, event.deltaMode, vSize.w)
      const dy = normalizeWheelDelta(event.deltaY, event.deltaMode, vSize.h)
      const scale = pz.getScale() || 1
      pz.pan(-dx / scale, -dy / scale, {
        relative: true,
        animate: false,
      })
      clampPan(pz)
    }

    viewportEl.addEventListener('pointerdown', onPointerDownCapture, { capture: true })
    viewportEl.addEventListener('click', onClickCapture, { capture: true })
    viewportEl.addEventListener('wheel', onWheel, { passive: false })
    surfaceEl.addEventListener('panzoomzoom', onPanzoomZoom)

    onCleanup(() => {
      clearSuppressTimer()
      detachDocumentPointerListeners()
      activePointers.clear()
      viewportEl.removeEventListener('pointerdown', onPointerDownCapture, { capture: true })
      viewportEl.removeEventListener('click', onClickCapture, { capture: true })
      viewportEl.removeEventListener('wheel', onWheel)
      surfaceEl.removeEventListener('panzoomzoom', onPanzoomZoom)
      pz.resetStyle()
      pz.destroy()
      setPanzoom(undefined)
    })
  })

  // Keep user-select override synchronized if `allowTextSelection` changes.
  createEffect(() => {
    void props.allowTextSelection
    if (panzoom())
      syncUserSelectStyles()
  })

  // Keep Panzoom min/max limits synced with fitScale so large images (fitScale < 0.25) fit cleanly.
  createEffect(() => {
    const pz = panzoom()
    if (!pz)
      return
    const range = zoomRange()
    pz.setOptions({
      minScale: range.min,
      maxScale: range.max,
    })
  })

  // Apply zoom mode updates (and `fitScale` resizes in `'fit'` mode) to Panzoom.
  createEffect(() => {
    const pz = panzoom()
    const mode = activeZoom()
    if (!pz)
      return

    const isInitial = prevZoomMode === undefined
    const animate = !isInitial && !prefersReducedMotion()

    if (mode === 'fit') {
      syncedNumericScale = undefined
      const animateFit = !isInitial && prevZoomMode !== 'fit'
      prevZoomMode = mode
      void fitScale()
      applyFit(pz, animateFit)
      return
    }

    prevZoomMode = mode
    if (mode === 'actual') {
      syncedNumericScale = undefined
      pz.zoom(1, { animate, force: true })
      clampPan(pz)
      return
    }

    if (syncedNumericScale !== undefined && Math.abs(mode - syncedNumericScale) <= SCALE_EPSILON) {
      syncedNumericScale = undefined
      return
    }
    syncedNumericScale = undefined
    const range = untrack(zoomRange)
    pz.zoom(clampZoomScale(mode, range.min, range.max), {
      animate,
      force: true,
    })
    clampPan(pz)
  })

  const handleKeyDown: JSX.EventHandler<HTMLDivElement, KeyboardEvent> = (event) => {
    if (event.ctrlKey || event.metaKey || event.altKey)
      return
    if (isTypingElement(event.target instanceof Element
      ? event.target
      : null)) {
      return
    }
    const pz = panzoom()
    if (!pz)
      return

    switch (event.key) {
      case '+':
      case '=':
        event.preventDefault()
        handleZoomChange(zoomIn(activeZoom(), fitScale()))
        break
      case '-':
        event.preventDefault()
        handleZoomChange(zoomOut(activeZoom(), fitScale()))
        break
      case '0':
        event.preventDefault()
        handleZoomChange('fit')
        break
      case '1':
        event.preventDefault()
        handleZoomChange('actual')
        break
      case 'ArrowUp':
      case 'ArrowDown':
      case 'ArrowLeft':
      case 'ArrowRight': {
        event.preventDefault()
        dismissActiveTooltip()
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

  return (
    <div
      ref={viewportEl}
      class={joinClassNames(styles.viewport, props.class)}
      tabIndex={0}
      onKeyDown={handleKeyDown}
    >
      <PanZoomToolbar
        zoom={activeZoom()}
        fitScale={fitScale()}
        onZoomChange={handleZoomChange}
        extraActions={props.extraActions}
      />
      <div
        ref={stageEl}
        class={styles.stage}
        data-panzoom-stage=""
      >
        <div
          ref={surfaceEl}
          class={joinClassNames(
            styles.surface,
            props.contentSize !== null && styles.surfaceSized,
            props.allowTextSelection && styles.surfaceSelectable,
          )}
          data-panzoom-surface=""
        >
          {props.children}
        </div>
      </div>
    </div>
  )
}
