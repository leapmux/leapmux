import type { Component } from 'solid-js'
import type { FrameMetrics, PaneRect, Point } from './browserGeometry'
import type { TouchTap } from './browserInput'
import type { BrowserViewSize } from './browserStream'
import type { BrowserFrame, BrowserInputEvent } from '~/generated/proto/leapmux/v1/browser_pb'
import type { BrowserFrameInfo } from '~/stores/browser.store'
import { createEffect, createSignal, on, onCleanup, onMount, Show } from 'solid-js'
import { BrowserMouseAction } from '~/generated/proto/leapmux/v1/browser_pb'
import { createLogger } from '~/lib/logger'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { isMac } from '~/lib/shortcuts/platform'
import { browserFrameInfo } from '~/stores/browser.store'
import { fitFrame, pagePxPerPanePx, paneToPage } from './browserGeometry'
import { attachTextInput, clickInputs, createClickCounter, createTouchGestures, hoverInput, modifiersOf, mouseInput, wheelDelta, wheelInput } from './browserInput'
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
   * The tab is on screen. A viewport that is not active draws nothing and
   * keeps no frame: its canvas is emptied and the last frame's bytes dropped.
   */
  active: boolean
  /** The user controls the tab: pointer, wheel and keys go to the page. */
  inputEnabled: boolean
  /**
   * The element picker runs. A mouse picks with its click, as Chromium's
   * inspect mode takes it. A finger cannot hover, so a tap only moves the
   * pointer, which shows the element under it, and **Use this element** at
   * the tap sends the click that picks it.
   */
  picking: boolean
  /**
   * Take the function that draws a frame. The pane hands each frame of the
   * stream to it; undefined after unmount.
   */
  frameRef: (draw: ((frame: BrowserFrame) => void) | undefined) => void
  /**
   * A frame is done: drawn (`painted`), or dropped because it did not decode
   * or the viewport was not active. The pane acknowledges either, because
   * the Worker sends no more frames than two that wait for an answer.
   */
  onFrameDone: (frame: BrowserFrameInfo, painted: boolean) => void
  /** The viewport's size changed; the screencast follows it. */
  onViewSize: (view: BrowserViewSize) => void
  onInput: (event: BrowserInputEvent) => void
  /** A press while an agent controls: the pane points the user at Take control. */
  onPressWhileLocked: () => void
  /** The copy chord while the user controls; see `attachTextInput`. */
  onCopy: () => void
  /** Take the function that reads where the frame is drawn now. */
  geometryRef?: (read: () => BrowserViewportGeometry) => void
}

/** `value` held inside `[min, max]`. */
function clamp(value: number, min: number, max: number): number {
  return Math.min(Math.max(value, min), max)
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
 * context `browserFocused` reads, and `data-frame-seq`, the seq of the frame
 * it shows, for tests.
 */
export const BrowserViewport: Component<BrowserViewportProps> = (props) => {
  let container!: HTMLDivElement
  let canvas!: HTMLCanvasElement
  let textarea!: HTMLTextAreaElement
  let disposed = false
  let paneSize = { width: 0, height: 0 }
  let drawn: PaneRect | null = null
  let metrics: FrameMetrics | undefined
  let lastFrame: BrowserFrame | undefined
  let drawing: Promise<void> = Promise.resolve()
  const [frameSeq, setFrameSeq] = createSignal<bigint>()
  // The last tap while picking: where Use this element shows, and where its
  // click goes.
  const [pickTap, setPickTap] = createSignal<TouchTap>()
  const clickCount = createClickCounter()
  // The buttons whose press reached the page, each with its click count, so
  // their release does too, with the same count, and a release of a press that
  // began in the letterbox does not.
  const pressed = new Map<number, number>()

  const devicePixelRatio = () => (typeof window !== 'undefined' && window.devicePixelRatio > 0)
    ? window.devicePixelRatio
    : 1

  const clearCanvas = () => {
    // A zero size releases the canvas's backing store, not only its pixels.
    canvas.width = 0
    canvas.height = 0
  }

  const paint = (bitmap: ImageBitmap, frame: BrowserFrame) => {
    const dpr = devicePixelRatio()
    const width = Math.round(paneSize.width * dpr)
    const height = Math.round(paneSize.height * dpr)
    if (canvas.width !== width)
      canvas.width = width
    if (canvas.height !== height)
      canvas.height = height
    const context = canvas.getContext('2d')
    drawn = fitFrame(paneSize, { width: frame.deviceWidth, height: frame.deviceHeight })
    metrics = frame
    if (!context)
      return
    context.clearRect(0, 0, width, height)
    if (drawn) {
      context.imageSmoothingQuality = 'high'
      context.drawImage(bitmap, drawn.x * dpr, drawn.y * dpr, drawn.width * dpr, drawn.height * dpr)
    }
  }

  /** Decode and draw one frame; `report` says whether the pane hears of it. */
  const drawFrame = async (frame: BrowserFrame, report: boolean) => {
    let painted = false
    if (props.active && !disposed) {
      let bitmap: ImageBitmap | undefined
      try {
        bitmap = await createImageBitmap(new Blob([frame.jpeg as BlobPart], { type: 'image/jpeg' }))
        if (props.active && !disposed) {
          paint(bitmap, frame)
          lastFrame = frame
          painted = true
          setFrameSeq(frame.seq)
        }
      }
      catch (err) {
        log.debug('a frame did not decode', { seq: frame.seq, err })
      }
      finally {
        bitmap?.close()
      }
    }
    if (report && !disposed)
      props.onFrameDone(browserFrameInfo(frame), painted)
  }

  const enqueue = (frame: BrowserFrame, report: boolean) => {
    drawing = drawing.then(() => drawFrame(frame, report))
  }

  const measure = () => {
    const rect = container.getBoundingClientRect()
    paneSize = { width: rect.width, height: rect.height }
    props.onViewSize({
      width: rect.width,
      height: rect.height,
      devicePixelRatio: devicePixelRatio(),
    })
  }

  // Not active: draw nothing and keep nothing.
  createEffect(on(() => props.active, (active) => {
    if (active)
      return
    lastFrame = undefined
    drawn = null
    setFrameSeq(undefined)
    clearCanvas()
  }, { defer: true }))

  // A tap's element is a choice within one run of the picker, on the page
  // that the pane shows now.
  createEffect(() => {
    if (!props.picking || !props.active || !props.inputEnabled)
      setPickTap(undefined)
  })

  const panePoint = (e: { clientX: number, clientY: number }): Point => {
    const rect = container.getBoundingClientRect()
    return { x: e.clientX - rect.left, y: e.clientY - rect.top }
  }

  const toPage = (point: Point): Point | null => metrics
    ? paneToPage(point, drawn, metrics)
    : null

  // A drag that leaves the frame still moves and releases at its edge, so the
  // page never keeps a button held.
  const toPageClamped = (point: Point): Point | null => {
    if (!drawn || !metrics)
      return null
    const edge = 0.001
    return paneToPage({
      x: clamp(point.x, drawn.x, drawn.x + drawn.width - edge),
      y: clamp(point.y, drawn.y, drawn.y + drawn.height - edge),
    }, drawn, metrics)
  }

  const touch = createTouchGestures({
    push: event => props.onInput(event),
    toPage,
    pagePxPerPanePx: () => metrics
      ? pagePxPerPanePx(drawn, metrics)
      : 1,
    onTap: (tap) => {
      if (!props.picking)
        return false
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
    if (e.pointerType === 'touch') {
      touch.down({
        pointerId: e.pointerId,
        ...panePoint(e),
      })
      return
    }
    container.setPointerCapture?.(e.pointerId)
    textarea.focus({ preventScroll: true })
    const point = toPage(panePoint(e))
    if (!point)
      return
    const count = clickCount(e)
    pressed.set(e.button, count)
    props.onInput(mouseInput(BrowserMouseAction.DOWN, point, e, count))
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
    const point = pressed.size > 0
      ? toPageClamped(panePoint(e))
      : toPage(panePoint(e))
    if (point)
      props.onInput(mouseInput(BrowserMouseAction.MOVE, point, e, 0))
  }

  const onPointerUp = (e: PointerEvent) => {
    if (e.pointerType === 'touch') {
      if (props.inputEnabled) {
        touch.up({
          pointerId: e.pointerId,
          ...panePoint(e),
        })
      }
      return
    }
    const count = pressed.get(e.button)
    if (count === undefined)
      return
    pressed.delete(e.button)
    const point = toPageClamped(panePoint(e))
    if (point && props.inputEnabled)
      props.onInput(mouseInput(BrowserMouseAction.UP, point, e, count))
  }

  const onPointerCancel = (e: PointerEvent) => {
    if (e.pointerType === 'touch') {
      touch.cancel({
        pointerId: e.pointerId,
        ...panePoint(e),
      })
    }
    pressed.clear()
  }

  const onWheel = (e: WheelEvent) => {
    if (!props.inputEnabled || !metrics)
      return
    e.preventDefault()
    const point = toPage(panePoint(e))
    if (!point)
      return
    const delta = wheelDelta(e, pagePxPerPanePx(drawn, metrics), metrics.deviceHeight)
    props.onInput(wheelInput(point, delta, modifiersOf(e)))
  }

  onMount(() => {
    props.frameRef(frame => enqueue(frame, true))
    props.geometryRef?.(() => {
      const rect = container.getBoundingClientRect()
      return {
        paneOnScreen: { left: rect.left, top: rect.top },
        drawn,
        metrics,
      }
    })
    measure()
    const observer = createRafResizeObserver(() => {
      measure()
      if (lastFrame)
        enqueue(lastFrame, false)
    })
    observer?.observe(container)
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
    })
    onCleanup(() => {
      disposed = true
      observer?.disconnect()
      container.removeEventListener('wheel', onWheel)
      detachText()
      props.frameRef(undefined)
      lastFrame = undefined
      clearCanvas()
    })
  })

  return (
    <div
      ref={container}
      class={styles.viewport}
      data-browser-viewport=""
      data-testid="browser-viewport"
      data-frame-seq={frameSeq()?.toString()}
      onPointerDown={onPointerDown}
      onPointerMove={onPointerMove}
      onPointerUp={onPointerUp}
      onPointerCancel={onPointerCancel}
      // The pane decides where focus goes -- the keyboard sink or Take
      // control -- so a press must not move it, nor start a host selection.
      onMouseDown={e => e.preventDefault()}
      onContextMenu={(e) => {
        if (props.inputEnabled)
          e.preventDefault()
      }}
    >
      <canvas ref={canvas} class={styles.canvas} aria-hidden="true" />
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
