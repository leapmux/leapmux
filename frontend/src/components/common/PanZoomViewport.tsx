import type { PanzoomEventDetail, PanzoomObject } from '@panzoom/panzoom'
import type { JSX } from 'solid-js'
import type { Size2D, ViewportPadding, ZoomMode } from './panZoomMath'
import Panzoom from '@panzoom/panzoom'
import { createEffect, createMemo, createSignal, onCleanup, onMount } from 'solid-js'
import { prefersReducedMotion } from '~/lib/prefersReducedMotion'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { clampZoomScale, computeFitScale, ZOOM_MAX, ZOOM_MIN, ZOOM_STEP, zoomIn, zoomOut } from './panZoomMath'
import { PanZoomToolbar } from './PanZoomToolbar'
import * as styles from './PanZoomViewport.css'

const VIEWPORT_PADDING: ViewportPadding = {
  top: 44,
  right: 16,
  bottom: 16,
  left: 16,
}
const DRAG_THRESHOLD_PX = 4
const KEYBOARD_PAN_STEP_PX = 48
const WHEEL_ZOOM_SENSITIVITY = 0.01
const SCALE_EPSILON = 1e-6

function isExcludedTarget(target: EventTarget | null): boolean {
  return target instanceof Element && Boolean(target.closest(`.${styles.PANZOOM_EXCLUDE_CLASS}`))
}

function isSvgTextTarget(target: EventTarget | null): boolean {
  return target instanceof Element && Boolean(target.closest('svg text, svg tspan'))
}

function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement))
    return false
  const tag = target.tagName
  return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || target.isContentEditable
}

export interface PanZoomViewportProps {
  contentSize: Size2D | null
  zoom: ZoomMode
  onZoomChange: (mode: ZoomMode) => void
  allowTextSelection?: boolean | undefined
  extraActions?: JSX.Element | undefined
  onDragStateChange?: ((dragging: boolean) => void) | undefined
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
  let surfaceEl!: HTMLDivElement

  const [viewportSize, setViewportSize] = createSignal<Size2D>({ w: 0, h: 0 })
  const [panzoom, setPanzoom] = createSignal<PanzoomObject | undefined>(undefined)

  const fitScale = createMemo(() => computeFitScale(props.contentSize, viewportSize(), VIEWPORT_PADDING))
  const effectiveMinScale = createMemo(() => {
    const fs = fitScale()
    return fs != null
      ? Math.min(ZOOM_MIN, fs)
      : ZOOM_MIN
  })
  const effectiveMaxScale = createMemo(() => {
    const fs = fitScale()
    return fs != null
      ? Math.max(ZOOM_MAX, fs)
      : ZOOM_MAX
  })

  // Shared controlled-zoom sync guard across both `panzoomzoom` (touch pinch)
  // and `Ctrl/Meta+wheel` so the reactive `props.zoom` effect does not re-zoom
  // away from the gesture's focal point.
  let syncedNumericScale: number | undefined
  let prevZoomMode: ZoomMode | undefined

  const notifyNumericScale = (scale: number) => {
    syncedNumericScale = scale
    props.onZoomChange(scale)
  }

  const applyFit = (pz: PanzoomObject, animate: boolean) => {
    const targetScale = fitScale() ?? 1
    pz.setOptions({ startScale: targetScale, startX: 0, startY: 0 })
    pz.reset({ animate: animate && !prefersReducedMotion(), force: true })
  }

  const handleZoomChange = (mode: ZoomMode) => {
    if (mode === 'fit' && props.zoom === 'fit') {
      const pz = panzoom()
      if (pz)
        applyFit(pz, true)
    }
    props.onZoomChange(mode)
  }

  const syncUserSelectStyles = () => {
    if (!viewportEl || !surfaceEl)
      return
    if (props.allowTextSelection) {
      viewportEl.style.userSelect = ''
      surfaceEl.style.userSelect = ''
    }
    else {
      viewportEl.style.userSelect = 'none'
      surfaceEl.style.userSelect = 'none'
    }
  }

  onMount(() => {
    if (!viewportEl || !surfaceEl)
      return

    const rect = viewportEl.getBoundingClientRect()
    if (rect.width > 0 && rect.height > 0)
      setViewportSize({ w: rect.width, h: rect.height })

    const observer = createRafResizeObserver(([entry]) => {
      if (entry)
        setViewportSize({ w: entry.contentRect.width, h: entry.contentRect.height })
    })
    observer?.observe(viewportEl)
    onCleanup(() => observer?.disconnect())

    if (!surfaceEl.isConnected)
      return

    const pz = Panzoom(surfaceEl, {
      minScale: effectiveMinScale(),
      maxScale: effectiveMaxScale(),
      step: ZOOM_STEP,
      canvas: true,
      pinchAndPan: true,
      noBind: true,
      excludeClass: styles.PANZOOM_EXCLUDE_CLASS,
    })
    syncUserSelectStyles()
    setPanzoom(pz)

    let activePointerId: number | undefined
    let startX = 0
    let startY = 0
    let movedBeyondThreshold = false
    let suppressNextClick = false
    let suppressTimer: ReturnType<typeof setTimeout> | undefined

    const clearSuppressTimer = () => {
      if (suppressTimer !== undefined) {
        clearTimeout(suppressTimer)
        suppressTimer = undefined
      }
    }

    const finishPointer = (event: PointerEvent) => {
      if (activePointerId !== undefined && event.pointerId !== activePointerId && event.type === 'pointerleave')
        pz.handleUp({ pointerId: activePointerId } as PointerEvent)
      else
        pz.handleUp(event)
      if (activePointerId === undefined)
        return
      const matchesEnd
        = event.pointerId === activePointerId
          || event.type === 'pointerleave'
          || (event.type === 'pointermove' && event.pointerType === 'mouse' && event.buttons === 0)
      if (!matchesEnd)
        return
      const wasDragging = movedBeyondThreshold
      activePointerId = undefined
      movedBeyondThreshold = false
      if (wasDragging) {
        props.onDragStateChange?.(false)
        suppressNextClick = true
        clearSuppressTimer()
        suppressTimer = setTimeout(() => {
          suppressTimer = undefined
          suppressNextClick = false
        }, 0)
      }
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

      if (activePointerId === undefined) {
        activePointerId = event.pointerId
        startX = event.clientX
        startY = event.clientY
        movedBeyondThreshold = false
      }
      pz.handleDown(event)
    }

    const onDocumentPointerMove = (event: PointerEvent) => {
      if (event.pointerType === 'mouse' && event.buttons === 0 && activePointerId !== undefined) {
        finishPointer(event)
        return
      }
      if (activePointerId === event.pointerId && !movedBeyondThreshold) {
        if (Math.hypot(event.clientX - startX, event.clientY - startY) > DRAG_THRESHOLD_PX) {
          movedBeyondThreshold = true
          props.onDragStateChange?.(true)
        }
      }
      pz.handleMove(event)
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
      notifyNumericScale(detail.scale)
    }

    const onWheel = (event: WheelEvent) => {
      if (isExcludedTarget(event.target))
        return
      event.preventDefault()

      if (event.ctrlKey || event.metaKey) {
        const currentScale = pz.getScale()
        const toScale = clampZoomScale(
          currentScale * (1 + -event.deltaY * WHEEL_ZOOM_SENSITIVITY),
          effectiveMinScale(),
          effectiveMaxScale(),
        )
        const vRect = viewportEl.getBoundingClientRect()
        if (vRect.width > 0 && vRect.height > 0) {
          pz.zoomToPoint(
            toScale,
            { clientX: event.clientX, clientY: event.clientY },
            { animate: false, force: true },
          )
        }
        else {
          pz.zoom(toScale, { animate: false, force: true })
        }
        notifyNumericScale(toScale)
        return
      }

      const scale = pz.getScale() || 1
      pz.pan(-event.deltaX / scale, -event.deltaY / scale, {
        relative: true,
        animate: false,
      })
    }

    viewportEl.addEventListener('pointerdown', onPointerDownCapture, { capture: true })
    viewportEl.addEventListener('click', onClickCapture, { capture: true })
    viewportEl.addEventListener('wheel', onWheel, { passive: false })
    document.addEventListener('pointermove', onDocumentPointerMove, { passive: true })
    document.addEventListener('pointerup', finishPointer, { passive: true })
    document.addEventListener('pointerleave', finishPointer, { passive: true })
    document.addEventListener('pointercancel', finishPointer, { passive: true })
    surfaceEl.addEventListener('panzoomzoom', onPanzoomZoom)

    onCleanup(() => {
      clearSuppressTimer()
      viewportEl.removeEventListener('pointerdown', onPointerDownCapture, { capture: true })
      viewportEl.removeEventListener('click', onClickCapture, { capture: true })
      viewportEl.removeEventListener('wheel', onWheel)
      document.removeEventListener('pointermove', onDocumentPointerMove)
      document.removeEventListener('pointerup', finishPointer)
      document.removeEventListener('pointerleave', finishPointer)
      document.removeEventListener('pointercancel', finishPointer)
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

  // Keep Panzoom min/max bounds synced with fitScale so large images (fitScale < 0.25) fit cleanly.
  createEffect(() => {
    const pz = panzoom()
    if (!pz)
      return
    pz.setOptions({
      minScale: effectiveMinScale(),
      maxScale: effectiveMaxScale(),
    })
  })

  // Apply controlled `props.zoom` and fitScale updates to Panzoom.
  createEffect(() => {
    const pz = panzoom()
    const mode = props.zoom
    const currentFitScale = fitScale()
    if (!pz)
      return

    if (mode === 'fit') {
      syncedNumericScale = undefined
      const animate = prevZoomMode !== undefined && prevZoomMode !== 'fit'
      prevZoomMode = mode
      void currentFitScale
      applyFit(pz, animate)
      return
    }

    prevZoomMode = mode
    if (mode === 'actual') {
      syncedNumericScale = undefined
      pz.zoom(1, { animate: !prefersReducedMotion(), force: true })
      return
    }

    if (syncedNumericScale !== undefined && Math.abs(mode - syncedNumericScale) <= SCALE_EPSILON) {
      syncedNumericScale = undefined
      return
    }
    syncedNumericScale = undefined
    pz.zoom(clampZoomScale(mode, effectiveMinScale(), effectiveMaxScale()), {
      animate: !prefersReducedMotion(),
      force: true,
    })
  })

  const handleKeyDown: JSX.EventHandler<HTMLDivElement, KeyboardEvent> = (event) => {
    if (event.ctrlKey || event.metaKey || event.altKey)
      return
    if (isEditableTarget(event.target))
      return
    const pz = panzoom()
    if (!pz)
      return

    switch (event.key) {
      case '+':
      case '=':
        event.preventDefault()
        handleZoomChange(zoomIn(props.zoom, fitScale()))
        break
      case '-':
        event.preventDefault()
        handleZoomChange(zoomOut(props.zoom, fitScale()))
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
        break
      }
      default:
        break
    }
  }

  return (
    <div
      ref={viewportEl}
      class={props.class
        ? `${styles.viewport} ${props.class}`
        : styles.viewport}
      tabIndex={0}
      onKeyDown={handleKeyDown}
    >
      <PanZoomToolbar
        zoom={props.zoom}
        fitScale={fitScale()}
        onZoomChange={handleZoomChange}
        extraActions={props.extraActions}
      />
      <div
        ref={surfaceEl}
        class={[
          styles.surface,
          props.contentSize !== null
            ? styles.surfaceSized
            : '',
          props.allowTextSelection ? styles.surfaceSelectable : '',
        ].filter(Boolean).join(' ')}
        data-panzoom-surface=""
      >
        {props.children}
      </div>
    </div>
  )
}
