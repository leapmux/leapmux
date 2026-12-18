import type { Component } from 'solid-js'
import type { FrameMetrics, PaneRect, Point } from './browserGeometry'
import type { TouchTap } from './browserInputEvents'
import type { BrowserFrameDelivery, BrowserViewSize } from './browserStream'
import type { BrowserFrame, BrowserInputEvent } from '~/generated/proto/leapmux/v1/browser_pb'
import type { BrowserFrameInfo } from '~/stores/browser.store'
import { createEffect, createMemo, createRenderEffect, createSignal, on, onCleanup, onMount, Show, untrack } from 'solid-js'
import { BrowserMouseAction } from '~/generated/proto/leapmux/v1/browser_pb'
import { clamp } from '~/lib/clamp'
import { createLogger } from '~/lib/logger'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { isMac } from '~/lib/shortcuts/platform'
import { browserFrameInfo } from '~/stores/browser.store'
import { blitCanvasBitmap, clearCanvas, currentDevicePixelRatio, withDecodedJpeg } from './browserCanvas'
import { fitFrame, pagePxPerPanePx, pageViewportHeight, paneToPage } from './browserGeometry'
import { attachTextInput, clickInputs, createClickCounter, createTouchGestures, hoverInput, modifiersOf, mouseInput, pickerPointerLeaveInput, wheelDelta, wheelInput } from './browserInputEvents'
import * as styles from './BrowserPane.css'

const log = createLogger('BrowserViewport')

/** Where the drawn frame sits, for a popover anchored at a page box. */
export interface BrowserViewportGeometry {
  /** The viewport element's place on screen. */
  paneOnScreen: { left: number, top: number }
  drawn: PaneRect | null
  metrics: FrameMetrics | undefined
}

export interface BrowserViewportProps {
  /**
   * The tab is on screen and shows the live stream. When inactive, the
   * viewport releases the canvas and drops the last frame's bytes.
   */
  active: boolean
  /** Fill the pane even when Chromium captures fewer pixels than the display. */
  fitToPane: boolean
  /** The user controls the tab: pointer, wheel and keys go to the page. */
  inputEnabled: boolean
  /**
   * The element picker runs. A mouse picks with its click, as Chromium's
   * inspect mode takes it. A finger cannot hover, so a tap only moves the
   * pointer, which shows the element under it, and **Use this element** at
   * the tap sends the click that picks it.
   */
  picking: boolean
  /** The Worker activation that owns the current hover highlight. */
  pickerActivationId?: string
  /**
   * Take the function that draws a frame. The pane hands each frame of the
   * stream to it; undefined after unmount.
   */
  frameRef: (draw: ((delivery: BrowserFrameDelivery) => void) | undefined) => void
  /**
   * A frame of the current attempt is done: drawn (`painted`) or dropped.
   * The viewport acknowledges either, because the Worker sends at most two
   * frames that wait for an acknowledgement.
   */
  onFrameDone?: ((frame: BrowserFrameInfo, painted: boolean) => void) | undefined
  /** The viewport's size changed; the screencast follows it. */
  onViewSize: (view: BrowserViewSize) => void
  onInput: (event: BrowserInputEvent) => void
  /** A press while an agent controls: the pane points the user at Take control. */
  onPressWhileLocked: () => void
  /** The copy chord while the user controls; see `attachTextInput`. */
  onCopy: () => void
  /** Take the function that reads where the frame is drawn now; undefined after unmount. */
  geometryRef?: (read: (() => BrowserViewportGeometry) | undefined) => void
}

/**
 * How far **Use this element** keeps from the pane's sides and the finger, in
 * CSS px: half the button's width, and a fingertip.
 */
const USE_ELEMENT_HALF_WIDTH_PX = 72
const USE_ELEMENT_FINGER_PX = 48

/**
 * The live page of a Browser tab: each screencast frame drawn on a canvas,
 * scaled to fit and letterboxed, and the user's input mapped back to the page.
 *
 * Each frame is decoded with `createImageBitmap`, drawn, and its bitmap closed
 * at once: an unclosed bitmap holds its pixels until garbage collection, and a
 * frame arrives up to 60 times a second. Frames are drawn in the order they
 * arrive, one at a time; the Worker keeps at most two in flight. The last
 * frame's JPEG bytes stay, to draw it again after a resize, until the
 * viewport stops being active.
 *
 * The element carries `data-browser-viewport`, which is what the shortcut
 * context `browserFocused` reads. Tests read `data-frame-seq` and
 * `data-frame-aspect` from the frame it painted.
 */
export const BrowserViewport: Component<BrowserViewportProps> = (props) => {
  let container!: HTMLDivElement
  let canvas!: HTMLCanvasElement
  let textarea!: HTMLTextAreaElement
  let disposed = false
  let paneSize = { width: 0, height: 0 }
  let paneOrigin: { left: number, top: number } | undefined
  let drawn: PaneRect | null = null
  let metrics: FrameMetrics | undefined
  let lastFrame: BrowserFrame | undefined
  let drawing: Promise<void> = Promise.resolve()
  let generation = 0
  let lastAttemptId: number | undefined
  let lastAspectAttr: string | undefined
  let resetTextInput: (() => void) | undefined
  // The last tap while picking: where Use this element shows, and where its
  // click goes.
  const [pickTap, setPickTap] = createSignal<TouchTap>()
  let pickerHover: { pointerId: number, activationId: string } | undefined
  const clickCount = createClickCounter()
  // Keep the pointer and its last page point for each forwarded press. A
  // cancelled pointer gives no release point.
  const pressed = new Map<number, { pointerId: number, count: number, point: Point }>()

  const syncFrameAttributes = (seq?: bigint, aspect?: number) => {
    if (!container)
      return
    if (seq === undefined || aspect === undefined) {
      container.removeAttribute('data-frame-seq')
      container.removeAttribute('data-frame-aspect')
      lastAspectAttr = undefined
      return
    }
    container.setAttribute('data-frame-seq', seq.toString())
    const nextAspect = String(aspect)
    if (nextAspect !== lastAspectAttr) {
      container.setAttribute('data-frame-aspect', nextAspect)
      lastAspectAttr = nextAspect
    }
  }

  const resetPaint = () => {
    drawn = null
    metrics = undefined
    syncFrameAttributes()
    clearCanvas(canvas)
  }

  const paint = (bitmap: ImageBitmap, frame: BrowserFrame): boolean => {
    const dpr = currentDevicePixelRatio()
    // The JPEG supplies the aspect ratio. A fixed viewport also limits the
    // drawing to the page's CSS size and the JPEG's decoded size.
    const fitToPane = props.fitToPane
    const availableSize = fitToPane
      ? paneSize
      : {
          width: Math.min(paneSize.width, frame.deviceWidth),
          height: Math.min(paneSize.height, frame.deviceHeight),
        }
    const rectangle = fitFrame(availableSize, {
      width: bitmap.width / dpr,
      height: bitmap.height / dpr,
    }, fitToPane)
    if (!rectangle || !(frame.deviceWidth > 0 && frame.deviceHeight > 0)) {
      resetPaint()
      return false
    }

    rectangle.x = (paneSize.width - rectangle.width) / 2
    rectangle.y = (paneSize.height - rectangle.height) / 2
    if (!blitCanvasBitmap(canvas, bitmap, paneSize, rectangle, dpr)) {
      resetPaint()
      return false
    }
    drawn = rectangle
    metrics = frame
    syncFrameAttributes(frame.seq, rectangle.width / rectangle.height)
    return true
  }

  /** Decode and draw one frame, with no delivery when redrawing saved pixels. */
  const drawFrame = (frame: BrowserFrame, drawGeneration: number, delivery?: BrowserFrameDelivery): Promise<void> => {
    const canPaint = () => props.active && !disposed && drawGeneration === generation && (delivery?.isCurrent() ?? true)
    let settled = false
    const finish = (painted: boolean) => {
      if (settled)
        return
      settled = true
      if (delivery?.isCurrent() && !disposed) {
        props.onFrameDone?.(browserFrameInfo(frame), painted)
        delivery.acknowledge()
      }
    }
    if (!canPaint()) {
      finish(false)
      return Promise.resolve()
    }
    return withDecodedJpeg(frame.jpeg, bitmap => untrack(() => {
      let painted = false
      if (canPaint()) {
        painted = paint(bitmap, frame)
        if (painted)
          lastFrame = frame
      }
      finish(painted)
    })).then(undefined, (err) => {
      if (!settled) {
        log.debug('a frame did not decode', { seq: frame.seq, err })
        finish(false)
      }
    })
  }

  const enqueue = (delivery: BrowserFrameDelivery) => {
    if (!delivery.isCurrent())
      return
    if (delivery.attemptId !== lastAttemptId) {
      lastAttemptId = delivery.attemptId
      generation++
      // The new attempt can paint while an old decode is still pending.
      drawing = Promise.resolve()
    }
    const drawGeneration = generation
    drawing = drawing.then(() => drawFrame(delivery.frame, drawGeneration, delivery))
  }

  const readPaneOrigin = () => {
    const rect = container.getBoundingClientRect()
    paneOrigin = { left: rect.left, top: rect.top }
    return paneOrigin
  }

  const invalidatePaneOrigin = () => {
    paneOrigin = undefined
  }

  const measure = () => {
    const rect = container.getBoundingClientRect()
    paneSize = { width: rect.width, height: rect.height }
    paneOrigin = { left: rect.left, top: rect.top }
    props.onViewSize({
      width: rect.width,
      height: rect.height,
      devicePixelRatio: currentDevicePixelRatio(),
    })
  }

  const redrawLastFrame = () => {
    if (!lastFrame)
      return
    const drawGeneration = generation
    drawing = drawing.then(() => (lastFrame
      ? drawFrame(lastFrame, drawGeneration)
      : undefined))
  }

  createEffect(on(() => props.fitToPane, redrawLastFrame, { defer: true }))

  // Not active: draw nothing and keep nothing.
  createRenderEffect(on(() => props.active, (active) => {
    if (active)
      return
    generation++
    lastFrame = undefined
    resetPaint()
  }, { defer: true }))

  // A touch choice belongs to the activation that produced it, even when
  // the stream skips the inactive state between two activations.
  // A new stream snapshot can report the same activation after a tap.
  // Clear the choice only when the active picker actually changes.
  const activePicker = createMemo(() => props.active && props.inputEnabled && props.picking
    ? props.pickerActivationId ?? ''
    : undefined)
  createEffect(on(activePicker, () => {
    pickerHover = undefined
    setPickTap(undefined)
  }, { defer: true }))

  const panePoint = (e: { clientX: number, clientY: number }, refreshOrigin = false): Point => {
    const origin = refreshOrigin
      ? readPaneOrigin()
      : paneOrigin ?? readPaneOrigin()
    return { x: e.clientX - origin.left, y: e.clientY - origin.top }
  }

  const toPage = (point: Point): Point | null => metrics
    ? paneToPage(point, drawn, metrics)
    : null

  // A drag that leaves the frame still moves and releases at its edge, so the
  // page never keeps a button held.
  const toPageClamped = (point: Point): Point | null => metrics
    ? paneToPage(point, drawn, metrics, 'clamp')
    : null

  const touch = createTouchGestures({
    push: event => props.onInput(event),
    toPage,
    pagePxPerPanePx: () => metrics
      ? pagePxPerPanePx(drawn, metrics)
      : 1,
    onTap: (tap) => {
      if (!props.picking) {
        // Safari opens its keyboard only when focus moves during the tap.
        resetTextInput?.()
        textarea.focus({ preventScroll: true })
        return false
      }
      // The latest hover now belongs to the touch choice. A delayed leave
      // from an earlier mouse hover must keep that choice visible.
      pickerHover = undefined
      props.onInput(hoverInput(tap.page))
      setPickTap(tap)
      return true
    },
  })

  /** Use this element: the click that the picker turns into the pick. */
  const usePickedElement = () => {
    const tap = pickTap()
    if (!tap || !props.inputEnabled)
      return
    setPickTap(undefined)
    for (const event of clickInputs(tap.page))
      props.onInput(event)
  }

  /** Where Use this element shows: above the finger, or below it at the top edge, inside the pane. */
  const useElementPlace = (tap: TouchTap) => {
    const above = tap.pane.y >= USE_ELEMENT_FINGER_PX * 2
    return {
      left: `${clamp(tap.pane.x, USE_ELEMENT_HALF_WIDTH_PX, Math.max(USE_ELEMENT_HALF_WIDTH_PX, paneSize.width - USE_ELEMENT_HALF_WIDTH_PX))}px`,
      top: `${above
        ? tap.pane.y - USE_ELEMENT_FINGER_PX
        : tap.pane.y + USE_ELEMENT_FINGER_PX}px`,
    }
  }

  const onPointerDown = (e: PointerEvent) => {
    if (!props.inputEnabled) {
      props.onPressWhileLocked()
      return
    }
    const at = panePoint(e, true)
    if (e.pointerType === 'touch') {
      touch.down({
        pointerId: e.pointerId,
        ...at,
      })
      return
    }
    container.setPointerCapture?.(e.pointerId)
    resetTextInput?.()
    textarea.focus({ preventScroll: true })
    const point = toPage(at)
    if (!point)
      return
    const count = clickCount(e)
    pressed.set(e.button, { pointerId: e.pointerId, count, point })
    props.onInput(mouseInput(BrowserMouseAction.DOWN, point, e, count))
  }

  const onPointerLeave = (e: PointerEvent) => {
    const hover = pickerHover
    if (!hover || e.pointerType === 'touch' || e.pointerId !== hover.pointerId)
      return
    pickerHover = undefined
    if (props.picking && props.active && props.inputEnabled && props.pickerActivationId === hover.activationId)
      props.onInput(pickerPointerLeaveInput(hover.activationId))
  }

  const onPointerMove = (e: PointerEvent) => {
    if (!props.inputEnabled)
      return
    if (e.pointerType === 'touch') {
      touch.move({
        pointerId: e.pointerId,
        ...panePoint(e),
      })
      return
    }
    const at = panePoint(e)
    const picking = props.picking
    const point = !picking && pressed.size > 0
      ? toPageClamped(at)
      : toPage(at)
    if (!point) {
      if (picking)
        onPointerLeave(e)
      return
    }
    const activationId = props.pickerActivationId
    if (picking && activationId)
      pickerHover = { pointerId: e.pointerId, activationId }
    for (const press of pressed.values()) {
      if (press.pointerId === e.pointerId)
        press.point = point
    }
    props.onInput(mouseInput(BrowserMouseAction.MOVE, point, e, 0))
  }

  const onPointerUp = (e: PointerEvent) => {
    if (e.pointerType === 'touch') {
      if (props.inputEnabled) {
        // WebKit can report (0, 0) for a touch release without coordinates.
        const release = e.clientX === 0 && e.clientY === 0
          ? { pointerId: e.pointerId }
          : {
              pointerId: e.pointerId,
              ...panePoint(e),
            }
        touch.up(release)
      }
      return
    }
    const press = pressed.get(e.button)
    if (!press || press.pointerId !== e.pointerId)
      return
    pressed.delete(e.button)
    if (props.inputEnabled) {
      const point = toPageClamped(panePoint(e)) ?? press.point
      props.onInput(mouseInput(BrowserMouseAction.UP, point, e, press.count))
    }
  }

  const onPointerCancel = (e: PointerEvent) => {
    if (e.pointerType === 'touch') {
      touch.cancel({
        pointerId: e.pointerId,
        ...panePoint(e),
      })
      return
    }
    for (const [button, press] of pressed) {
      if (press.pointerId !== e.pointerId)
        continue
      pressed.delete(button)
      if (props.inputEnabled) {
        const { altKey, ctrlKey, metaKey, shiftKey } = e
        props.onInput(mouseInput(BrowserMouseAction.UP, press.point, {
          altKey,
          ctrlKey,
          metaKey,
          shiftKey,
          button,
          buttons: 0,
        }, press.count))
      }
    }
  }

  createRenderEffect(() => {
    if (!props.active || !props.inputEnabled) {
      pressed.clear()
      touch.reset()
    }
  })

  const onWheel = (e: WheelEvent) => {
    if (!props.inputEnabled || !metrics)
      return
    e.preventDefault()
    const point = toPage(panePoint(e, true))
    if (!point)
      return
    const delta = wheelDelta(e, pagePxPerPanePx(drawn, metrics), pageViewportHeight(metrics))
    props.onInput(wheelInput(point, delta, modifiersOf(e)))
  }

  onMount(() => {
    props.frameRef(enqueue)
    props.geometryRef?.(() => {
      const origin = readPaneOrigin()
      return {
        paneOnScreen: origin,
        drawn,
        metrics,
      }
    })
    measure()
    const observer = createRafResizeObserver(() => {
      measure()
      redrawLastFrame()
    })
    observer?.observe(container)
    window.addEventListener('resize', invalidatePaneOrigin)
    window.addEventListener('scroll', invalidatePaneOrigin, { capture: true, passive: true })
    // Not passive: a wheel over the page scrolls the page, never the host.
    container.addEventListener('wheel', onWheel, { passive: false })
    const detachText = attachTextInput(textarea, {
      push: (event) => {
        if (props.inputEnabled)
          props.onInput(event)
      },
      onCopy: () => {
        if (props.inputEnabled)
          props.onCopy()
      },
      isMac,
      resetRef: (reset) => {
        resetTextInput = reset
      },
    })
    onCleanup(() => {
      disposed = true
      observer?.disconnect()
      window.removeEventListener('resize', invalidatePaneOrigin)
      window.removeEventListener('scroll', invalidatePaneOrigin, true)
      container.removeEventListener('wheel', onWheel)
      detachText()
      props.frameRef(undefined)
      props.geometryRef?.(undefined)
      lastFrame = undefined
      resetPaint()
    })
  })

  return (
    <div
      ref={container}
      class={styles.viewport}
      data-browser-viewport=""
      data-testid="browser-viewport"
      onPointerEnter={invalidatePaneOrigin}
      onPointerDown={onPointerDown}
      onPointerMove={onPointerMove}
      onPointerLeave={onPointerLeave}
      onPointerUp={onPointerUp}
      onPointerCancel={onPointerCancel}
      onLostPointerCapture={onPointerCancel}
      // The pane decides where focus goes -- the keyboard sink or Take
      // control -- so a press must not move it, nor start a host selection.
      onMouseDown={e => e.preventDefault()}
      onContextMenu={(e) => {
        if (props.inputEnabled)
          e.preventDefault()
      }}
    >
      <canvas ref={canvas} class={styles.canvas} width={0} height={0} aria-hidden="true" />
      <textarea
        ref={textarea}
        class={styles.keyboardSink}
        aria-label="Keyboard input to the page"
        autocomplete="off"
        autocorrect="off"
        autocapitalize="off"
        spellcheck={false}
        tabIndex={props.inputEnabled
          ? 0
          : -1}
        data-testid="browser-keyboard"
      />
      <Show when={pickTap()}>
        {tap => (
          <button
            type="button"
            class={`small ${styles.useElement}`}
            style={useElementPlace(tap())}
            data-testid="browser-use-element"
            // The press belongs to this button, not to the page under it.
            onPointerDown={e => e.stopPropagation()}
            onPointerUp={e => e.stopPropagation()}
            onClick={usePickedElement}
          >
            Use this element
          </button>
        )}
      </Show>
    </div>
  )
}
