import type { Component } from 'solid-js'
import type { FrameMetrics, PaneRect, Point } from './browserGeometry'
import type { TouchTap } from './browserInputEvents'
import type { BrowserFrameDelivery, BrowserViewSize } from './browserStream'
import type { BrowserInputEvent, BrowserMediaFrame, BrowserPage } from '~/generated/proto/leapmux/v1/browser_pb'
import type { MediaDecoderFeedback, MediaStreamDecoder } from '~/lib/media/offscreenDecoderHost'
import type { BrowserFrameInfo } from '~/stores/browser.store'
import { createEffect, createMemo, createRenderEffect, createSignal, For, on, onCleanup, onMount, Show, untrack } from 'solid-js'
import { BrowserMouseAction } from '~/generated/proto/leapmux/v1/browser_pb'
import { MediaCodec } from '~/generated/proto/leapmux/v1/media_pb'
import { clamp } from '~/lib/clamp'
import { createLogger } from '~/lib/logger'
import { stillMimeType } from '~/lib/media/codecs'
import { createOffscreenDecoderHost } from '~/lib/media/offscreenDecoderHost'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { isMac } from '~/lib/shortcuts/platform'
import { browserFrameInfo, browserFrameSeq } from '~/stores/browser.store'
import { blitCanvasBitmap, clearCanvas, currentDevicePixelRatio, withDecodedImage } from './browserCanvas'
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

/** A frame whose image is with the decoder worker, and whose metadata is here. */
interface UndrawnFrame {
  frame: BrowserMediaFrame
  /** The value of `generation` when the frame arrived, or -1 for a paused stream. */
  drawGeneration: number
}

interface TouchKeyboardCheck {
  page: Point
  acceptsText?: boolean
  tap?: TouchTap
}

export interface BrowserViewportProps {
  /**
   * The tab is on screen and shows the live stream. While inactive, the
   * viewport keeps the last painted frame as a read-only preview until
   * `previewKey` or `restartId` changes or the pane unmounts.
   */
  active: boolean
  /**
   * Identity key for the retained preview frame (account, Worker, tab, and
   * stream generation). Any change clears the canvas and drops the saved frame
   * immediately. A change also ends the stream.
   */
  previewKey: string
  /**
   * The restart of the browser that the stream reported last. A change clears
   * the frames of the browser before it. The stream goes on, and the decoder
   * worker can already hold a frame of the new browser, which stays.
   */
  restartId?: string | undefined
  /**
   * True while the stream is paused (tab off-screen or document hidden).
   * Decoupled from `active` so overlaying the recording player over an active
   * stream does not mark the preview stale.
   */
  streamPaused: boolean
  /** Fill the pane even when Chromium captures fewer pixels than the display. */
  fitToPane: boolean
  /** The user controls the tab: pointer, wheel and keys go to the page. */
  inputEnabled: boolean
  /**
   * The element picker runs. A mouse picks with its click, as Chromium's
   * inspect mode takes it. A finger cannot hover, so a tap only moves the
   * pointer, which shows the element under it, and **Use This Element** at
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
   * This is not the acknowledgement. The viewport acknowledges each frame that
   * it decodes itself, and `onMediaFeedback` acknowledges the others.
   */
  onFrameDone?: ((frame: BrowserFrameInfo, painted: boolean) => void) | undefined
  /** The viewport's size changed; the screencast follows it. */
  onViewSize: (view: BrowserViewSize) => void
  page: Pick<BrowserPage, 'pageId' | 'url'> | undefined
  textInputAt: (pageId: string, point: Point) => Promise<boolean>
  onInput: (event: BrowserInputEvent) => void
  /** A press while an agent controls: the pane points the user at Take Control. */
  onPressWhileLocked: () => void
  /** The copy chord while the user controls; see `attachTextInput`. */
  onCopy: () => void
  /** Take the function that reads where the frame is drawn now; undefined after unmount. */
  geometryRef?: (read: (() => BrowserViewportGeometry) | undefined) => void
  /** The decoder worker failed, and the media port of the stream with it: open the stream again. */
  onDecoderRestart?: () => void
  /** Take the decoder that gives each stream its media port; undefined after unmount. */
  mediaDecoderRef?: (decoder: MediaStreamDecoder | undefined) => void
  /** Send what the decoder worker took, and its request for a keyframe, on the stream of `streamEpoch`. */
  onMediaFeedback?: (feedback: MediaDecoderFeedback) => void
}

function inlineImageBytesOf(frame: BrowserMediaFrame): { bytes: Uint8Array, mimeType: string } | undefined {
  const pkt = frame.packet?.packet
  if (pkt?.case === 'video' && pkt.value.codec === MediaCodec.JPEG && pkt.value.data.byteLength > 0)
    return { bytes: pkt.value.data, mimeType: 'image/jpeg' }
  if (pkt?.case === 'stillPatch' && pkt.value.image.byteLength > 0)
    return { bytes: pkt.value.image, mimeType: stillMimeType(pkt.value.format) }
  return undefined
}

/**
 * How far a touch action stays from the sides of the pane and the finger, in
 * CSS px: half the button's width, and a fingertip.
 */
const TAP_ACTION_HALF_WIDTH_PX = 72
const TAP_ACTION_FINGER_PX = 48

/**
 * The live page of a Browser tab: each screencast frame drawn on a canvas,
 * scaled to fit and letterboxed, and the user's input mapped back to the page.
 *
 * A decoder worker draws the frames where the browser can move the canvas to
 * it. The viewport then gets only the metadata of a frame, and applies it when
 * the worker reports that the picture is on the canvas. Elsewhere the viewport
 * decodes each JPEG frame with `createImageBitmap`, one at a time and in order,
 * and closes the bitmap at once: an unclosed bitmap holds its pixels until
 * garbage collection, and a frame arrives up to 60 times a second.
 *
 * The last picture stays as a read-only preview across hides, resizes and the
 * end of a stream, until `previewKey` or `restartId` changes or the viewport
 * unmounts.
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
  let lastFrame: BrowserMediaFrame | undefined
  let lastPaintedSize = { width: 0, height: 0 }
  let lastPaintedFitToPane: boolean | undefined
  let drawing: Promise<void> = Promise.resolve()
  let generation = 0
  let lastAttemptId: number | undefined
  let lastAspectAttr: string | undefined
  let resetTextInput: (() => void) | undefined
  // The frames that the worker did not draw yet, by sequence. A frame reaches
  // the worker and this thread over two ports, so either can be first.
  const undrawnFrames = new Map<bigint, UndrawnFrame>()
  let newestDrawnSeq = 0n
  // The newest frame of the open stream whose metadata arrived here.
  let newestSeenSeq = 0n
  const [canvasKey, setCanvasKey] = createSignal(1)
  const [canvasRectStyle, setCanvasRectStyle] = createSignal<Record<string, string> | undefined>(undefined)
  const [previewStale, setPreviewStale] = createSignal(false)
  const [tapAction, setTapAction] = createSignal<{ tap: TouchTap, kind: 'pick' | 'keyboard' }>()
  let keyboardCheck: TouchKeyboardCheck | undefined

  const inputBlockedByPreview = () => previewStale() || props.streamPaused
  const canSendInput = () => props.inputEnabled && !inputBlockedByPreview()

  const cancelTouchKeyboard = () => {
    keyboardCheck = undefined
    if (untrack(tapAction)?.kind === 'keyboard')
      setTapAction(undefined)
  }
  let pickerHover: { pointerId: number, activationId: string } | undefined
  const clickCount = createClickCounter()
  // Keep the pointer and its last page point for each forwarded press. A
  // cancelled pointer gives no release point.
  const pressed = new Map<number, { pointerId: number, count: number, point: Point }>()

  const decoderHost = createOffscreenDecoderHost({
    keepPictureAtEnd: true,
    onFeedback: feedback => props.onMediaFeedback?.(feedback),
    onDrawn: stats => onOffscreenFrameDrawn(stats.lastDecodedSeq),
    onRestart: restartDecoder,
  })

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

  /** Show no picture, or only one that is newer than `throughSeq` and that the decoder worker drew already. */
  const resetPaint = (throughSeq?: bigint) => {
    cancelTouchKeyboard()
    drawn = null
    metrics = undefined
    lastPaintedSize = { width: 0, height: 0 }
    lastPaintedFitToPane = undefined
    syncFrameAttributes()
    setCanvasRectStyle(undefined)
    if (!decoderHost.ownsCanvas()) {
      if (canvas)
        clearCanvas(canvas)
    }
    else if (throughSeq === undefined) {
      decoderHost.clearFrame()
    }
    else {
      decoderHost.clearThrough(throughSeq)
    }
  }

  const clearRetainedPreview = (throughSeq?: bigint) => {
    generation++
    undrawnFrames.clear()
    lastFrame = undefined
    setPreviewStale(false)
    resetPaint(throughSeq)
  }

  const computeLetterboxRect = (sourceWidth: number, sourceHeight: number, frame: BrowserMediaFrame): PaneRect | null => {
    const fitToPane = props.fitToPane
    const availableSize = fitToPane
      ? paneSize
      : {
          width: Math.min(paneSize.width, frame.deviceWidth),
          height: Math.min(paneSize.height, frame.deviceHeight),
        }
    const rectangle = fitFrame(availableSize, { width: sourceWidth, height: sourceHeight }, fitToPane)
    if (!rectangle || !(frame.deviceWidth > 0 && frame.deviceHeight > 0))
      return null
    rectangle.x = (paneSize.width - rectangle.width) / 2
    rectangle.y = (paneSize.height - rectangle.height) / 2
    return rectangle
  }

  const paint = (bitmap: ImageBitmap, frame: BrowserMediaFrame): boolean => {
    const dpr = currentDevicePixelRatio()
    const rectangle = computeLetterboxRect(bitmap.width / dpr, bitmap.height / dpr, frame)
    if (!rectangle) {
      resetPaint()
      return false
    }
    if (!blitCanvasBitmap(canvas, bitmap, paneSize, rectangle, dpr)) {
      resetPaint()
      return false
    }
    if (lastFrame?.pageId !== frame.pageId)
      cancelTouchKeyboard()
    drawn = rectangle
    metrics = frame
    syncFrameAttributes(browserFrameSeq(frame), rectangle.width / rectangle.height)
    return true
  }

  /**
   * Place the canvas of the decoder worker for `frame`, whose picture it shows.
   * Returns false when the pane has no place for the picture. The canvas then
   * hides and keeps its pixels, because no other copy of the picture exists.
   */
  const placeOffscreenFrame = (frame: BrowserMediaFrame): boolean => {
    if (lastFrame?.pageId !== frame.pageId)
      cancelTouchKeyboard()
    lastFrame = frame
    lastPaintedSize = { width: paneSize.width, height: paneSize.height }
    lastPaintedFitToPane = props.fitToPane
    const dpr = currentDevicePixelRatio()
    const pkt = frame.packet?.packet
    const encodedW = pkt?.case === 'video' ? pkt.value.encodedWidth : pkt?.case === 'stillPatch' ? pkt.value.frameWidth : 0
    const encodedH = pkt?.case === 'video' ? pkt.value.encodedHeight : pkt?.case === 'stillPatch' ? pkt.value.frameHeight : 0
    const srcW = encodedW > 0 ? encodedW / dpr : frame.deviceWidth
    const srcH = encodedH > 0 ? encodedH / dpr : frame.deviceHeight
    const rectangle = computeLetterboxRect(srcW, srcH, frame)
    if (!rectangle) {
      cancelTouchKeyboard()
      drawn = null
      metrics = undefined
      syncFrameAttributes()
      setCanvasRectStyle({ visibility: 'hidden' })
      return false
    }
    drawn = rectangle
    metrics = frame
    setCanvasRectStyle({
      left: `${rectangle.x}px`,
      top: `${rectangle.y}px`,
      width: `${rectangle.width}px`,
      height: `${rectangle.height}px`,
    })
    syncFrameAttributes(browserFrameSeq(frame), rectangle.width / rectangle.height)
    return true
  }

  /** The canvas shows `frame` now. Input unlocks only for a frame that arrived after the last pause. */
  const showOffscreenFrame = ({ frame, drawGeneration }: UndrawnFrame) => untrack(() => {
    const painted = placeOffscreenFrame(frame)
    if (painted && props.active && !props.streamPaused && drawGeneration === generation)
      setPreviewStale(false)
    props.onFrameDone?.(browserFrameInfo(frame), painted)
  })

  /** Keep the metadata of a frame until the worker reports that it drew the frame, or a newer one. */
  const awaitOffscreenFrame = (undrawn: UndrawnFrame) => {
    const seq = browserFrameSeq(undrawn.frame)
    if (seq > newestDrawnSeq)
      undrawnFrames.set(seq, undrawn)
    else if (seq === newestDrawnSeq)
      showOffscreenFrame(undrawn)
    else
      props.onFrameDone?.(browserFrameInfo(undrawn.frame), false)
  }

  function onOffscreenFrameDrawn(drawnSeq: bigint) {
    newestDrawnSeq = drawnSeq
    // The map holds the frames in the order of their sequences.
    for (const [seq, undrawn] of undrawnFrames) {
      if (seq > drawnSeq)
        return
      undrawnFrames.delete(seq)
      awaitOffscreenFrame(undrawn)
    }
  }

  /** The decoder worker failed. Show nothing until the stream opens again on a new canvas. */
  function restartDecoder(nextCanvasKey: number) {
    // First the new canvas: the page cannot clear the one of the worker.
    setCanvasKey(nextCanvasKey)
    clearRetainedPreview()
    props.onDecoderRestart?.()
  }

  /** Decode and draw one frame, with no delivery when redrawing saved pixels. */
  const drawFrame = (frame: BrowserMediaFrame, drawGeneration: number, delivery?: BrowserFrameDelivery): Promise<void> => {
    const canPaint = () => props.active
      && !disposed
      && drawGeneration === generation
      && (delivery === undefined || (!props.streamPaused && delivery.isCurrent()))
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
    const inline = inlineImageBytesOf(frame)
    if (!inline || decoderHost.ownsCanvas()) {
      finish(false)
      return Promise.resolve()
    }
    return withDecodedImage(inline.bytes, inline.mimeType, bitmap => untrack(() => {
      let painted = false
      if (canPaint()) {
        painted = paint(bitmap, frame)
        if (painted) {
          lastFrame = frame
          lastPaintedSize = { width: paneSize.width, height: paneSize.height }
          lastPaintedFitToPane = props.fitToPane
          // Only a live authoritative delivery clears `previewStale`; redrawing
          // the retained preview (`delivery === undefined`) keeps input locked.
          if (delivery !== undefined)
            setPreviewStale(false)
        }
      }
      finish(painted)
    })).then(undefined, (err: unknown) => {
      if (!settled) {
        log.debug('a frame did not decode', { seq: browserFrameSeq(frame), err })
        finish(false)
      }
    })
  }

  const enqueue = (delivery: BrowserFrameDelivery) => {
    if (!delivery.isCurrent())
      return
    if (delivery.attemptId !== lastAttemptId) {
      cancelTouchKeyboard()
      lastAttemptId = delivery.attemptId
      generation++
      // The new attempt can paint while an old decode is still pending.
      drawing = Promise.resolve()
    }
    const drawGeneration = props.streamPaused
      ? -1
      : generation
    if (decoderHost.decodesStream(delivery.attemptId)) {
      newestSeenSeq = delivery.seq
      awaitOffscreenFrame({ frame: delivery.frame, drawGeneration })
      return
    }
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
    if (decoderHost.ownsCanvas()) {
      placeOffscreenFrame(lastFrame)
      return
    }
    const drawGeneration = generation
    drawing = drawing.then(() => (lastFrame
      ? drawFrame(lastFrame, drawGeneration)
      : undefined))
  }

  createEffect(on(() => props.fitToPane, redrawLastFrame, { defer: true }))

  // Clear the retained preview whenever the session identity or account changes
  // (`previewKey` encodes the account epoch as well as worker/tab/stream).
  createRenderEffect(on(() => props.previewKey, () => clearRetainedPreview(), { defer: true }))

  // The report of a restart follows the metadata of each frame before it. A
  // frame that the worker drew and that this thread did not see yet is a newer
  // one, and a static page sends no other frame after it.
  createRenderEffect(on(() => props.restartId, () => clearRetainedPreview(newestSeenSeq), { defer: true }))

  // Mark the retained preview stale and invalidate in-flight decodes whenever
  // the stream pauses (off-screen or hidden document), decoupled from
  // `props.active` so playing a recording over a live tab does not deadlock
  // input on a static page.
  createRenderEffect(on(() => props.streamPaused, (paused) => {
    if (paused) {
      generation++
      setPreviewStale(true)
    }
  }, { defer: true }))

  // Inactive: cancel pending decodes while keeping the last painted frame as a
  // read-only preview. On reactivation, re-letterbox only if geometry or fit
  // mode changed while hidden.
  createRenderEffect(on(() => props.active, (active) => {
    if (!active) {
      generation++
      return
    }
    if (
      lastFrame
      && (lastPaintedSize.width !== paneSize.width
        || lastPaintedSize.height !== paneSize.height
        || lastPaintedFitToPane !== props.fitToPane)
    ) {
      redrawLastFrame()
    }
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
    setTapAction(undefined)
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

  const focusKeyboard = () => {
    resetTextInput?.()
    textarea.focus({ preventScroll: true })
  }

  // Start the hit test while the finger is down. Safari needs focus to
  // move during a user gesture. If the answer arrives after the tap on
  // Apple devices, offer a fresh gesture without clicking the page again.
  const checkKeyboard = (page: Point) => {
    if (!lastFrame || props.page?.pageId !== lastFrame.pageId)
      return
    const check: TouchKeyboardCheck = { page }
    keyboardCheck = check
    void props.textInputAt(lastFrame.pageId, page).then((acceptsText) => {
      if (disposed || keyboardCheck !== check)
        return
      check.acceptsText = acceptsText
      if (!acceptsText || !check.tap || document.activeElement !== container)
        return
      if (isMac())
        setTapAction({ tap: check.tap, kind: 'keyboard' })
      else
        focusKeyboard()
    }).catch((err: unknown) => log.debug('Could not check the touch target', { err }))
  }

  const focusForTap = (tap: TouchTap) => {
    // The click uses the release point. Only reuse a hit test of the
    // same CSS pixel, even if the gesture stayed within the tap tolerance.
    const start = keyboardCheck?.page
    if (!start || Math.round(start.x) !== Math.round(tap.page.x) || Math.round(start.y) !== Math.round(tap.page.y))
      checkKeyboard(tap.page)
    if (keyboardCheck?.acceptsText) {
      focusKeyboard()
      return
    }
    container.focus({ preventScroll: true })
    if (keyboardCheck)
      keyboardCheck.tap = tap
  }

  const touch = createTouchGestures({
    push: event => props.onInput(event),
    toPage,
    pagePxPerPanePx: () => metrics
      ? pagePxPerPanePx(drawn, metrics)
      : 1,
    onTap: (tap) => {
      if (!props.picking) {
        focusForTap(tap)
        return false
      }
      // The latest hover now belongs to the touch choice. A delayed leave
      // from an earlier mouse hover must keep that choice visible.
      pickerHover = undefined
      props.onInput(hoverInput(tap.page))
      setTapAction({ tap, kind: 'pick' })
      return true
    },
  })

  // Navigation can happen after the hit test answers but before the
  // finger lifts. Never apply the old gesture to the next document.
  const pageId = createMemo(() => props.page?.pageId)
  const pageUrl = createMemo(() => props.page?.url)
  createRenderEffect(on([pageId, pageUrl], () => {
    touch.reset()
    cancelTouchKeyboard()
  }, { defer: true }))

  const runTapAction = () => {
    const action = tapAction()
    if (!action || !canSendInput())
      return
    setTapAction(undefined)
    if (action.kind === 'keyboard') {
      focusKeyboard()
      return
    }
    for (const event of clickInputs(action.tap.page))
      props.onInput(event)
  }

  /** Keep the action inside the pane, above the finger if there is room. */
  const tapActionPlace = (tap: TouchTap) => {
    const above = tap.pane.y >= TAP_ACTION_FINGER_PX * 2
    return {
      left: `${clamp(tap.pane.x, TAP_ACTION_HALF_WIDTH_PX, Math.max(TAP_ACTION_HALF_WIDTH_PX, paneSize.width - TAP_ACTION_HALF_WIDTH_PX))}px`,
      top: `${above
        ? tap.pane.y - TAP_ACTION_FINGER_PX
        : tap.pane.y + TAP_ACTION_FINGER_PX}px`,
    }
  }

  const onPointerDown = (e: PointerEvent) => {
    if (e.button === 3 || e.button === 4)
      return
    if (props.streamPaused)
      return
    if (!props.inputEnabled) {
      props.onPressWhileLocked()
      return
    }
    if (previewStale())
      return
    cancelTouchKeyboard()
    const at = panePoint(e, true)
    if (e.pointerType === 'touch') {
      const page = toPage(at)
      if (page && !props.picking)
        checkKeyboard(page)
      touch.down({
        pointerId: e.pointerId,
        ...at,
      })
      return
    }
    container.setPointerCapture?.(e.pointerId)
    focusKeyboard()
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
    if (props.picking && props.active && canSendInput() && props.pickerActivationId === hover.activationId)
      props.onInput(pickerPointerLeaveInput(hover.activationId))
  }

  const onPointerMove = (e: PointerEvent) => {
    if (!canSendInput())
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
    if (e.button === 3 || e.button === 4)
      return
    if (!canSendInput()) {
      pressed.delete(e.button)
      return
    }
    if (e.pointerType === 'touch') {
      // WebKit can report (0, 0) for a touch release without coordinates.
      const release = e.clientX === 0 && e.clientY === 0
        ? { pointerId: e.pointerId }
        : {
            pointerId: e.pointerId,
            ...panePoint(e),
          }
      touch.up(release)
      return
    }
    const press = pressed.get(e.button)
    if (!press || press.pointerId !== e.pointerId)
      return
    pressed.delete(e.button)
    const point = toPageClamped(panePoint(e)) ?? press.point
    props.onInput(mouseInput(BrowserMouseAction.UP, point, e, press.count))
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
      if (canSendInput()) {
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
    if (!props.active || !canSendInput()) {
      pressed.clear()
      pickerHover = undefined
      touch.reset()
      cancelTouchKeyboard()
      textarea?.blur()
    }
    else if (props.picking) {
      cancelTouchKeyboard()
      if (document.activeElement === textarea)
        container.focus({ preventScroll: true })
    }
  })

  const onWheel = (e: WheelEvent) => {
    if (!canSendInput() || !metrics)
      return
    e.preventDefault()
    const point = toPage(panePoint(e, true))
    if (!point)
      return
    const delta = wheelDelta(e, pagePxPerPanePx(drawn, metrics), pageViewportHeight(metrics))
    props.onInput(wheelInput(point, delta, modifiersOf(e)))
  }

  const mountCanvas = (el: HTMLCanvasElement) => {
    canvas = el
    decoderHost.mountCanvas(el)
  }

  onMount(() => {
    props.mediaDecoderRef?.({
      openPort: (streamEpoch) => {
        undrawnFrames.clear()
        newestDrawnSeq = 0n
        newestSeenSeq = 0n
        return decoderHost.openPort(streamEpoch)
      },
      acceptsCodec: decoderHost.acceptsCodec,
    })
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
      viewport: container,
      push: (event) => {
        if (canSendInput())
          props.onInput(event)
      },
      onCopy: () => {
        if (canSendInput())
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
      props.mediaDecoderRef?.(undefined)
      lastFrame = undefined
      decoderHost.dispose()
      resetPaint()
    })
  })

  return (
    <div
      ref={container}
      class={styles.viewport}
      tabIndex={-1}
      data-browser-viewport=""
      data-testid="browser-viewport"
      onFocusOut={(e) => {
        if (!(e.relatedTarget instanceof Node && container.contains(e.relatedTarget)))
          cancelTouchKeyboard()
      }}
      onPointerEnter={invalidatePaneOrigin}
      onPointerDown={onPointerDown}
      onPointerMove={onPointerMove}
      onPointerLeave={onPointerLeave}
      onPointerUp={onPointerUp}
      onPointerCancel={onPointerCancel}
      onLostPointerCapture={onPointerCancel}
      // Keep the focus that the pane chose and prevent host selection.
      onMouseDown={e => e.preventDefault()}
      onContextMenu={(e) => {
        if (canSendInput())
          e.preventDefault()
      }}
    >
      <For each={[canvasKey()]}>
        {() => (
          <canvas
            ref={mountCanvas}
            class={styles.canvas}
            style={canvasRectStyle()}
            width={0}
            height={0}
            aria-hidden="true"
          />
        )}
      </For>
      <textarea
        ref={textarea}
        class={styles.keyboardSink}
        aria-label="Keyboard input to the page"
        autocomplete="off"
        autocorrect="off"
        autocapitalize="off"
        spellcheck={false}
        tabIndex={canSendInput()
          ? 0
          : -1}
        data-testid="browser-keyboard"
      />
      <Show when={tapAction()}>
        {action => (
          <button
            type="button"
            class={`small ${styles.tapAction}`}
            style={tapActionPlace(action().tap)}
            data-testid={action().kind === 'pick'
              ? 'browser-use-element'
              : 'browser-show-keyboard'}
            // The press belongs to this button, not to the page under it.
            onPointerDown={e => e.stopPropagation()}
            onPointerUp={e => e.stopPropagation()}
            onClick={runTapAction}
          >
            {action().kind === 'pick'
              ? 'Use This Element'
              : 'Show Keyboard'}
          </button>
        )}
      </Show>
    </div>
  )
}
