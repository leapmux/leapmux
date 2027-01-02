import type { Component, JSX } from 'solid-js'
import type { DesktopRect } from './computerGeometry'
import type { ComputerInputEvent, PointerButton } from './computerInputEvents'
import type { ComputerClearNotice, ComputerMediaDelivery, ComputerViewSize } from './computerStream'
import type { ComputerScaleMode, ComputerTelemetry } from './ComputerToolbar'
import type { CursorShape } from './cursorShapes'
import type { PaneRect, Point, Size } from '~/components/browser/browserGeometry'
import type { ComputerDisplay, ComputerKeycapEvent, ComputerModifier, ComputerPick } from '~/generated/proto/leapmux/v1/computer_pb'
import type { MediaCursorUpdate, MediaVideoFrame } from '~/generated/proto/leapmux/v1/media_pb'
import type { MediaDecoderFeedback, MediaStreamDecoder } from '~/lib/media/offscreenDecoderHost'
import MousePointer from 'lucide-solid/icons/mouse-pointer'
import { createEffect, createMemo, createRenderEffect, createSignal, For, on, onCleanup, onMount, Show, untrack } from 'solid-js'
import { blitCanvasBitmap, clearCanvas, currentDevicePixelRatio, withDecodedImage } from '~/components/browser/browserCanvas'
import { fitFrame } from '~/components/browser/browserGeometry'
import { wheelDelta } from '~/components/browser/browserInputEvents'
import { Icon } from '~/components/common/Icon'
import { showWarnToast } from '~/components/common/Toast'
import { canvasSourceToPng } from '~/components/media/canvasPng'
import { MediaCodec } from '~/generated/proto/leapmux/v1/media_pb'
import { clamp } from '~/lib/clamp'
import { createLogger } from '~/lib/logger'
import { stillMimeType } from '~/lib/media/codecs'
import { createOffscreenDecoderHost } from '~/lib/media/offscreenDecoderHost'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { isMac } from '~/lib/shortcuts/platform'
import {
  clipToPicture,
  desktopRectToPane,
  desktopToPane,
  desktopUnitsPerPanePx,
  isOnPicture,
  paneRectToDesktop,
  paneToDesktop,
  pictureMapping,
  placeAtRealSize,
} from './computerGeometry'
import {
  buttonInput,
  createComputerTouch,
  createTwoFingerScroll,
  keyInput,
  modifiersOf,
  MOUSE_BUTTON_BIT,
  mouseButtonOf,
  moveInput,
  scrollInput,
} from './computerInputEvents'
import * as styles from './ComputerPane.css'
import { createCursorShapes, paintCursorShape } from './cursorShapes'
import { createDrawnFrames } from './drawnFrames'
import { attachRemoteTextInput } from './remoteTextInput'

const log = createLogger('ComputerViewport')

/** Minimum pointer drag distance in CSS px to enter region box-select mode. */
const REGION_DRAG_THRESHOLD_PX = 8

export interface ComputerViewportImperative {
  handleMedia: (delivery: ComputerMediaDelivery) => void
  handleClearFrame: (notice: ComputerClearNotice) => void
  handleKeycap: (event: ComputerKeycapEvent) => void
  /** Where a box of the desktop is in the pane; null while the pane shows no picture. */
  desktopRectToPane: (rect: DesktopRect | undefined) => PaneRect | null
  /**
   * The picture of a box of the display `displayId`, as a PNG in the quality of the drawn
   * picture. Undefined when the pane does not show that box, or cannot read it.
   */
  captureDesktopRect: (rect: DesktopRect, displayId: string) => Promise<Uint8Array | undefined>
  /** Give the keyboard to the desktop, when the viewport can send input. */
  focusKeyboard: () => void
  /** Whether the viewport has the focus and sends each key to the desktop. */
  sendsKeys: () => boolean
}

export interface ComputerViewportProps {
  /**
   * The stream sends frames for this viewport. It does not while the pane is off
   * screen, while the document is hidden, and while a recording plays.
   */
  active: boolean
  cleared: boolean
  clearedMessage: string | undefined
  /** Why the system gives no picture for a time. The message covers the last picture, which stays. */
  interruption: string | undefined
  privateEntry: boolean
  /** An agent has control. Without it, its pointer marks nothing, so the pane hides it. */
  agentControls: boolean
  scaleMode: ComputerScaleMode
  /** The displays of the session, which give each picture its place in the desktop. */
  displays: readonly ComputerDisplay[]
  inputEnabled: boolean
  picking: boolean
  pickerScope: object | undefined
  hoverPick: ComputerPick | undefined
  captureShortcuts: boolean
  keycapHudEnabled: boolean
  viewportRef: (api: ComputerViewportImperative | undefined) => void
  /** The decoder worker failed, and the media port of the stream with it: open the stream again. */
  onDecoderRestart?: () => void
  /** Take the decoder that gives each stream its media port; undefined after unmount. */
  mediaDecoderRef?: (decoder: MediaStreamDecoder | undefined) => void
  onViewSize: (view: ComputerViewSize) => void
  /** Send what the decoder took, and its request for a keyframe, on the stream of `streamEpoch`. */
  onMediaFeedback?: (feedback: MediaDecoderFeedback) => void
  onTelemetry?: (telemetry: ComputerTelemetry) => void
  onInput: (event: ComputerInputEvent) => void
  /**
   * The user pressed a button or a key over the message of an interruption. `point` is
   * the place on the desktop. The press itself goes nowhere.
   */
  onWake: (point: Point) => void
  onPressWhileLocked: () => void
  /** Each point and each box of a pick is in the desktop space, and `displayId` is the display of the drawn picture. */
  onPickerHover: (point: Point, displayId: string) => void
  onPickerHoverLeave: () => void
  onPickPoint: (point: Point, displayId: string) => void
  onPickRegion: (rect: DesktopRect, cropPng: Uint8Array, displayId: string) => void
  onReleaseShortcutCapture: () => void
}

/** What the canvas shows: the display, and the size of the picture in units of the desktop. */
interface Picture extends Size {
  displayId: string
}

interface PointerCursor extends Point {
  shape?: CursorShape | undefined
}

interface AgentCursor extends Point {
  label: string
}

interface Ripple extends Point {
  id: number
}

interface DragBox {
  pointerId: number
  /** Where the drag began, from the top left corner of the scroll range. */
  origin: Point
  /** Where the pointer is now, in the pane. */
  current: Point
}

/** The bits of Back and Forward in `MouseEvent.buttons`. */
const HISTORY_BUTTON_BITS = 8 | 16

/**
 * Whether only Back or Forward cause this event. The two belong to the history of
 * LeapMux, also while the user picks an element or controls the desktop.
 */
function isHistoryEvent(e: PointerEvent): boolean {
  return e.button === 3 || e.button === 4
    || (e.buttons !== 0 && (e.buttons & ~HISTORY_BUTTON_BITS) === 0)
}

/** Whether `e` is the release of a finger that WebKit reports without its position, as (0, 0). */
function isReleaseWithoutPosition(e: PointerEvent): boolean {
  return e.pointerType === 'touch' && e.clientX === 0 && e.clientY === 0
}

function isLocalShortcutReleaseChord(e: KeyboardEvent): boolean {
  return e.key === 'Escape' && e.ctrlKey && e.altKey && e.shiftKey
}

function sameSize(a: Size, b: Size): boolean {
  return a.width === b.width && a.height === b.height
}

function samePoint(a: Point, b: Point): boolean {
  return a.x === b.x && a.y === b.y
}

function samePicture(a: Picture | undefined, b: Picture | undefined): boolean {
  return a === b || (a !== undefined && b !== undefined && a.displayId === b.displayId && sameSize(a, b))
}

/** The rectangle of a drag, or undefined while the pointer stays close to its start. */
function dragRect(start: Point, current: Point): PaneRect | undefined {
  const width = Math.abs(current.x - start.x)
  const height = Math.abs(current.y - start.y)
  return width > REGION_DRAG_THRESHOLD_PX || height > REGION_DRAG_THRESHOLD_PX
    ? { x: Math.min(start.x, current.x), y: Math.min(start.y, current.y), width, height }
    : undefined
}

/**
 * The live desktop of a Computer tab: each frame drawn on a canvas, and the input of
 * the user mapped back to the desktop. The picture fits the pane, or has its real size.
 *
 * A picture of real size can be larger than the pane, and then the user scrolls it. The
 * element that scrolls lies around the viewport, and also holds an empty box of the size
 * of the picture. The viewport itself sticks to the visible part, and moves the picture
 * by the scroll position. So every position in the pane counts from the same corner, and
 * the pointer on a scrollbar never reaches the desktop.
 *
 * `picture` states what the canvas shows. It is set only when a frame is drawn, and
 * every loss of the picture clears it: a pause, a hidden pane, the end of
 * the stream, and an image that does not decode. The canvas is hidden without it, and
 * the viewport then sends no input. A user can therefore never see or act on an old
 * picture.
 */
export const ComputerViewport: Component<ComputerViewportProps> = (props) => {
  let scroller!: HTMLDivElement
  let container!: HTMLDivElement
  let canvas: HTMLCanvasElement | undefined
  let textarea!: HTMLTextAreaElement
  let disposed = false

  const [canvasKey, setCanvasKey] = createSignal(1)
  const [paneSize, setPaneSize] = createSignal<Size>({ width: 0, height: 0 }, { equals: sameSize })
  const [picture, setPicture] = createSignal<Picture | undefined>(undefined, { equals: samePicture })
  const [decodeFailed, setDecodeFailed] = createSignal(false)
  const [frameSeqAttr, setFrameSeqAttr] = createSignal<string | undefined>(undefined)
  const [frameClearedAttr, setFrameClearedAttr] = createSignal(false)
  const [cursor, setCursor] = createSignal<PointerCursor>()
  const [agentCursor, setAgentCursor] = createSignal<AgentCursor>()
  const [ripples, setRipples] = createSignal<readonly Ripple[]>([])
  const [keycapLabel, setKeycapLabel] = createSignal<string>()
  const [dragBox, setDragBox] = createSignal<DragBox>()
  /** How far the user scrolled a picture of real size. */
  const [scroll, setScroll] = createSignal<Point>({ x: 0, y: 0 }, { equals: samePoint })

  const realSize = () => props.scaleMode === 'actual'

  /**
   * The rectangle that the picture fills, in the pixels of the pane. A resize, the scale mode
   * and the scroll position change it without a new frame.
   */
  const drawnRect = createMemo(() => {
    const shown = picture()
    if (!shown)
      return null
    return realSize()
      ? placeAtRealSize(paneSize(), shown, scroll())
      : fitFrame(paneSize(), shown, true)
  })
  const mapping = createMemo(() => pictureMapping(picture()?.displayId, props.displays, drawnRect()))

  // The size that the user can scroll through. It outlives the picture, so that the scroll position
  // does too: Private Entry and a switch of tabs remove the picture for a moment.
  const scrollSize = createMemo<Size | undefined>(previous => realSize()
    ? picture() ?? previous
    : undefined)

  const interrupted = () => !props.cleared && props.interruption !== undefined
  /** A message lies over the picture, so the user cannot see what a press would hit. */
  const covered = () => props.cleared || interrupted()

  const canSendInput = createMemo(() => props.active && props.inputEnabled && !covered() && !props.picking && picture() !== undefined)

  /** A finger acts on the desktop or selects a region. Otherwise, the browser scrolls with it. */
  const takesTouches = () => canSendInput() || props.picking

  // The pixels of the canvas. The page cannot read them from a canvas that the
  // decoder worker owns.
  let canvasPixels: Size | undefined
  let clearSerial = 0
  let lastInlineSeq = 0n
  let minGeneration = 0n
  let minStreamEpoch = 0
  const frames = createDrawnFrames<Picture>()
  // The images in a row that did not decode, and the newest one of them.
  let lostImages = 0
  let reportedLostSeq: bigint | undefined
  const shapeFor = createCursorShapes()
  let rippleSeq = 0
  let keycapTimer: ReturnType<typeof setTimeout> | undefined
  let fpsWindowStart: number | undefined
  let fpsWindowFrames = 0
  let currentFps = 0

  const decoderHost = createOffscreenDecoderHost({
    onFeedback: (feedback) => {
      if (disposed)
        return
      props.onMediaFeedback?.(feedback)
      frames.consumed(feedback.lastDecodedSeq)
      checkLostImage(feedback.streamEpoch)
    },
    onDrawn: (stats) => {
      if (!canShowFrames() || stats.streamEpoch < minStreamEpoch || stats.sessionGeneration < minGeneration)
        return
      const shown = frames.drawn(stats.videoSeq)
      canvasPixels = { width: stats.width, height: stats.height }
      if (shown)
        showPicture(shown)
      // Without a picture, the metadata of the frame did not arrive yet, and it sets the number.
      if (picture() !== undefined)
        setFrameSeqAttr(stats.lastDecodedSeq.toString())
      recordFpsAndTelemetry(stats.codec, stats)
    },
    // The worker reports in order, so every picture that it reported before this is gone.
    onCleared: hidePicture,
    onRestart: (nextKey) => {
      // First the new canvas: the page cannot clear the one of the worker.
      setCanvasKey(nextKey)
      clearPaintedCanvas()
      props.onDecoderRestart?.()
    },
  })

  function recordFpsAndTelemetry(codec: MediaCodec, { width, height }: Size) {
    const now = performance.now()
    // The first picture starts the measurement. Time spent connecting
    // to the desktop tells us nothing about the frame rate.
    if (fpsWindowStart === undefined) {
      fpsWindowStart = now
    }
    else {
      fpsWindowFrames++
      const elapsed = now - fpsWindowStart
      if (elapsed >= 1000) {
        currentFps = (fpsWindowFrames * 1000) / elapsed
        fpsWindowFrames = 0
        fpsWindowStart = now
      }
    }
    props.onTelemetry?.({ codec, width, height, fps: currentFps })
  }

  /** The canvas shows nothing. The metadata of a frame that is not drawn yet stays. */
  function hidePicture() {
    fpsWindowStart = undefined
    fpsWindowFrames = 0
    currentFps = 0
    canvasPixels = undefined
    setPicture(undefined)
    setFrameSeqAttr(undefined)
    setFrameClearedAttr(true)
  }

  function clearPaintedCanvas(opts: { minGeneration?: bigint, minStreamEpoch?: number } = {}) {
    if (opts.minStreamEpoch !== undefined && opts.minStreamEpoch > minStreamEpoch) {
      minStreamEpoch = opts.minStreamEpoch
      // A generation is comparable only within one stream: a Worker that starts again
      // counts from 1. The epoch still rejects each frame of the stream that ended.
      minGeneration = 0n
    }
    if (opts.minGeneration !== undefined && opts.minGeneration > minGeneration)
      minGeneration = opts.minGeneration
    clearSerial++
    lastInlineSeq = 0n
    frames.reset()
    lostImages = 0
    reportedLostSeq = undefined
    hidePicture()
    setDecodeFailed(false)
    setCursor(undefined)
    setAgentCursor(undefined)
    setRipples([])
    setKeycapLabel(undefined)
    setDragBox(undefined)
    if (decoderHost.ownsCanvas())
      decoderHost.clearFrame(opts)
    else if (canvas)
      clearCanvas(canvas)
  }

  /** The canvas shows `shown` now. A frame that states no size has the size of its image. */
  function showPicture(shown: Picture) {
    lostImages = 0
    setDecodeFailed(false)
    setFrameClearedAttr(false)
    setPicture(shown.width > 0 && shown.height > 0 ? shown : { ...shown, ...canvasPixels })
  }

  /**
   * An image did not decode, so the canvas shows an older picture. Ask one time for a
   * new image, because a desktop that does not change sends none. When that fails too,
   * the browser cannot show this desktop: remove the old picture and say so. A later
   * image that decodes ends that state.
   */
  function onImageLost(streamEpoch: number) {
    lostImages++
    if (lostImages === 1)
      props.onMediaFeedback?.({ streamEpoch, lastDecodedSeq: 0n, decodeQueueDepth: 0, requestKeyframe: true })
    if (lostImages !== 2)
      return
    clearPaintedCanvas()
    lostImages = 2
    setDecodeFailed(true)
  }

  function canShowFrames(): boolean {
    return !disposed && props.active && !props.cleared
  }

  function checkLostImage(streamEpoch: number) {
    const seq = frames.newestLostImage()
    if (seq === undefined || seq === reportedLostSeq || !canShowFrames())
      return
    reportedLostSeq = seq
    log.debug('the decoder worker could not decode an image', { seq })
    onImageLost(streamEpoch)
  }

  const isDeliveryCurrent = (delivery: ComputerMediaDelivery) =>
    canShowFrames() && delivery.isCurrent() && delivery.streamEpoch >= minStreamEpoch

  /** Report that the page took an image, drawn or not, so the Worker can send later ones. */
  const acknowledgeImage = (seq: bigint, streamEpoch: number) =>
    props.onMediaFeedback?.({ streamEpoch, lastDecodedSeq: seq, decodeQueueDepth: 0, requestKeyframe: false })

  const reportInlinePaint = (seq: bigint, streamEpoch: number) => {
    lastInlineSeq = seq
    setFrameSeqAttr(seq.toString())
    acknowledgeImage(seq, streamEpoch)
  }

  const receiveVideo = (video: MediaVideoFrame, delivery: ComputerMediaDelivery) => {
    if (video.sessionGeneration < minGeneration || !canvas)
      return
    const metadata: Picture = {
      displayId: video.displayId,
      width: video.logicalWidth || video.encodedWidth,
      height: video.logicalHeight || video.encodedHeight,
    }

    if (decoderHost.decodesStream(delivery.streamEpoch)) {
      const shown = frames.received(video.seq, metadata, video.codec === MediaCodec.JPEG)
      if (shown) {
        showPicture(shown)
        setFrameSeqAttr(video.seq.toString())
      }
      checkLostImage(delivery.streamEpoch)
      return
    }

    if (video.codec !== MediaCodec.JPEG || video.data.byteLength === 0 || decoderHost.ownsCanvas())
      return
    const targetCanvas = canvas
    const serial = clearSerial
    const isObsolete = () => serial !== clearSerial || targetCanvas !== canvas || !isDeliveryCurrent(delivery)
      || video.sessionGeneration < minGeneration || video.seq <= lastInlineSeq
    void withDecodedImage(video.data, 'image/jpeg', bitmap => untrack(() => {
      if (isObsolete())
        return
      // The canvas has the size of the image, and its CSS rectangle scales it. A resize
      // of the pane then needs no new frame.
      const pixels = { width: bitmap.width, height: bitmap.height }
      if (!blitCanvasBitmap(targetCanvas, bitmap, pixels, { x: 0, y: 0, ...pixels }, 1))
        return
      canvasPixels = pixels
      showPicture(metadata)
      recordFpsAndTelemetry(video.codec, pixels)
      reportInlinePaint(video.seq, delivery.streamEpoch)
    })).catch((err: unknown) => {
      log.debug('inline JPEG computer frame decode failed', { seq: video.seq, err })
      if (isObsolete())
        return
      acknowledgeImage(video.seq, delivery.streamEpoch)
      onImageLost(delivery.streamEpoch)
    })
  }

  const spawnClickRipple = (point: Point) => {
    const id = ++rippleSeq
    setRipples(prev => [...prev.slice(-4), { id, x: point.x, y: point.y }])
    setTimeout(() => {
      setRipples(prev => prev.filter(r => r.id !== id))
    }, 450)
  }

  const receiveCursor = (update: MediaCursorUpdate, delivery: ComputerMediaDelivery) => {
    // The stream sends the image of a shape once. Remember it also while the pane shows no
    // frame, and while the pointer is hidden.
    const shape = shapeFor(update)
    if (!isDeliveryCurrent(delivery) || update.sessionGeneration < minGeneration)
      return
    const { visible, x, y } = update
    if (update.agentCursor) {
      setAgentCursor(visible ? { x, y, label: update.agentLabel } : undefined)
      if (visible && update.agentClick)
        spawnClickRipple({ x, y })
      return
    }
    setCursor(visible ? { x, y, shape } : undefined)
  }

  const handleMedia = (delivery: ComputerMediaDelivery) => {
    const pkt = delivery.packet.packet
    if (pkt.case === 'cursor') {
      receiveCursor(pkt.value, delivery)
      return
    }
    if (!isDeliveryCurrent(delivery))
      return
    switch (pkt.case) {
      case 'video':
        receiveVideo(pkt.value, delivery)
        break
      case 'stillPatch': {
        const patch = pkt.value
        if (patch.sessionGeneration < minGeneration || patch.image.byteLength === 0 || !canvas || decoderHost.ownsCanvas())
          break
        const targetCanvas = canvas
        const serial = clearSerial
        void withDecodedImage(patch.image, stillMimeType(patch.format), bitmap => untrack(() => {
          if (serial !== clearSerial || targetCanvas !== canvas || !isDeliveryCurrent(delivery) || patch.sessionGeneration < minGeneration || patch.seq <= lastInlineSeq)
            return
          // Its picture still decodes. Drawn now, the patch would make that picture obsolete,
          // and with it the display that a point of the user belongs to.
          if (patch.baseVideoSeq > lastInlineSeq)
            return
          const ctx = targetCanvas.getContext('2d')
          // A patch covers a part of the picture, so it needs the picture below it.
          if (!ctx || !canvasPixels)
            return
          const scaleX = canvasPixels.width / (patch.frameWidth || bitmap.width)
          const scaleY = canvasPixels.height / (patch.frameHeight || bitmap.height)
          ctx.drawImage(
            bitmap,
            patch.x * scaleX,
            patch.y * scaleY,
            (patch.width || bitmap.width) * scaleX,
            (patch.height || bitmap.height) * scaleY,
          )
          reportInlinePaint(patch.seq, delivery.streamEpoch)
        })).catch((err: unknown) => {
          log.debug('inline computer still patch decode failed', { seq: patch.seq, err })
        })
        break
      }
      default:
        break
    }
  }

  const handleClearFrame = (notice: ComputerClearNotice) => {
    clearPaintedCanvas({
      ...(notice.sessionGeneration > 0n ? { minGeneration: notice.sessionGeneration } : {}),
      ...(notice.streamEnded && notice.nextMinStreamEpoch !== undefined
        ? { minStreamEpoch: notice.nextMinStreamEpoch }
        : {}),
    })
  }

  const handleKeycap = (event: ComputerKeycapEvent) => {
    if (!props.keycapHudEnabled || !canShowFrames() || event.sessionGeneration < minGeneration)
      return
    const text = props.privateEntry || event.redacted ? '[redacted]' : event.label
    if (!text)
      return
    setKeycapLabel(text)
    clearTimeout(keycapTimer)
    keycapTimer = setTimeout(() => setKeycapLabel(undefined), 2400)
  }

  /** The pixels of `box`, which lies on the picture, as a PNG. Undefined when the browser cannot give them. */
  const captureRegionPng = async (box: PaneRect, drawn: PaneRect): Promise<Uint8Array | undefined> => {
    if (!canvas || !canvasPixels)
      return undefined
    const scaleX = canvasPixels.width / drawn.width
    const scaleY = canvasPixels.height / drawn.height
    const x = Math.floor((box.x - drawn.x) * scaleX)
    const y = Math.floor((box.y - drawn.y) * scaleY)
    const width = Math.ceil((box.x + box.width - drawn.x) * scaleX) - x
    const height = Math.ceil((box.y + box.height - drawn.y) * scaleY) - y
    try {
      return await canvasSourceToPng(canvas, { x, y, width, height })
    }
    catch (err) {
      log.debug('a desktop region could not be cropped', { err })
      return undefined
    }
  }

  const captureDesktopRect: ComputerViewportImperative['captureDesktopRect'] = async (rect, displayId) => {
    const shown = mapping()
    if (covered() || shown?.display.displayId !== displayId)
      return undefined
    const box = clipToPicture(desktopRectToPane(rect, shown), shown.drawn)
    if (!box)
      return undefined
    const serial = clearSerial
    const png = await captureRegionPng(box, shown.drawn)
    // The session can pause while the browser encodes the image.
    return serial === clearSerial ? png : undefined
  }

  const panePoint = (e: { clientX: number, clientY: number }): Point => {
    const rect = container.getBoundingClientRect()
    return { x: e.clientX - rect.left, y: e.clientY - rect.top }
  }

  /** The nearest point of the pane. A region ends there, because the user does not see the picture beyond it. */
  const clampToPane = (point: Point): Point => {
    const { width, height } = paneSize()
    return { x: clamp(point.x, 0, width), y: clamp(point.y, 0, height) }
  }

  /** The point of the desktop at a pane point. Null for a picture whose display the session does not list. */
  const toDesktop = (point: Point, edge: 'reject' | 'clamp' = 'reject'): Point | null => {
    const shown = mapping()
    return shown ? paneToDesktop(point, shown, edge) : null
  }

  // --- Mouse buttons -------------------------------------------------------

  // The buttons that the viewport pressed on the desktop, in the order of the presses.
  // Each keeps its pointer and the last point, because a cancelled pointer gives none.
  const pressed = new Map<PointerButton, { pointerId: number, point: Point }>()

  const releaseButton = (button: PointerButton, point: Point, modifiers: ComputerModifier[]) => {
    if (pressed.delete(button))
      props.onInput(buttonInput('mouseUp', point, button, modifiers))
  }

  /** Release every button, or every button of one pointer, where the desktop last saw the pointer. */
  const releaseButtons = (pointerId?: number) => {
    for (const [button, press] of pressed) {
      if (pointerId === undefined || press.pointerId === pointerId)
        releaseButton(button, press.point, [])
    }
  }

  /**
   * Release each button that `e` no longer reports. The browser reports the release of
   * one of several pressed buttons as a move, and a release outside of the window not
   * at all.
   */
  const releaseLiftedButtons = (e: PointerEvent) => {
    for (const [button, press] of pressed) {
      if (press.pointerId === e.pointerId && (e.buttons & MOUSE_BUTTON_BIT[button]) === 0)
        releaseButton(button, toDesktop(panePoint(e), 'clamp') ?? press.point, modifiersOf(e))
    }
  }

  const pressButton = (button: PointerButton, e: PointerEvent) => {
    const point = toDesktop(panePoint(e))
    if (!point)
      return
    // A press of a button that is down follows a release that never arrived.
    releaseButton(button, point, modifiersOf(e))
    pressed.set(button, { pointerId: e.pointerId, point })
    props.onInput(buttonInput('mouseDown', point, button, modifiersOf(e)))
  }

  const focusKeyboard = () => {
    if (canSendInput())
      textarea.focus({ preventScroll: true })
  }

  const touch = createComputerTouch({
    push: event => props.onInput(event),
    toDesktop,
    unitsPerPanePx: () => {
      const shown = mapping()
      return shown ? desktopUnitsPerPanePx(shown) : 1
    },
    onTap: focusKeyboard,
  })
  const isTouchInput = (e: PointerEvent) => e.pointerType === 'touch' && !props.picking

  const twoFingerScroll = createTwoFingerScroll({
    position: () => ({ x: scroller.scrollLeft, y: scroller.scrollTop }),
    scrollTo: ({ x, y }) => {
      scroller.scrollLeft = x
      scroller.scrollTop = y
    },
  })

  /**
   * Ask for a move to `at` during an interruption, because a display that sleeps turns on
   * for it. Without a place, as in a pane that lost its picture, the middle of the display
   * serves as well: the move does not reach the desktop before the interruption ends.
   */
  const wake = (at: Point | null | undefined) => {
    if (!props.active || !interrupted())
      return
    const display = mapping()?.display ?? props.displays[0]
    const point = at ?? (display && {
      x: display.originX + display.logicalWidth / 2,
      y: display.originY + display.logicalHeight / 2,
    })
    if (point)
      props.onWake(point)
  }

  const onPointerDown = (e: PointerEvent) => {
    const button = mouseButtonOf(e.button)
    if (button === undefined)
      return
    if (covered()) {
      wake(toDesktop(panePoint(e), 'clamp'))
      return
    }
    if (e.pointerType === 'touch' && takesTouches() && twoFingerScroll.down({ pointerId: e.pointerId, ...panePoint(e) })) {
      // The second finger ends what the first one began.
      touch.reset()
      setDragBox(undefined)
      return
    }
    if (props.picking) {
      e.preventDefault()
      container.setPointerCapture?.(e.pointerId)
      const current = panePoint(e)
      const { x, y } = scroll()
      setDragBox({ pointerId: e.pointerId, origin: { x: current.x + x, y: current.y + y }, current })
      return
    }
    if (!props.inputEnabled) {
      props.onPressWhileLocked()
      return
    }
    if (!canSendInput())
      return
    if (isTouchInput(e)) {
      touch.down({ pointerId: e.pointerId, ...panePoint(e) })
      return
    }
    container.setPointerCapture?.(e.pointerId)
    focusKeyboard()
    releaseLiftedButtons(e)
    pressButton(button, e)
  }

  const onPointerMove = (e: PointerEvent) => {
    if (e.pointerType === 'touch' && twoFingerScroll.move({ pointerId: e.pointerId, ...panePoint(e) }))
      return
    if (isTouchInput(e)) {
      touch.move({ pointerId: e.pointerId, ...panePoint(e) })
      return
    }
    releaseLiftedButtons(e)
    if (covered() || isHistoryEvent(e))
      return
    const at = panePoint(e)
    if (props.picking) {
      const box = dragBox()
      if (box) {
        setDragBox({ ...box, current: clampToPane(at) })
        return
      }
      const point = toDesktop(at)
      if (point)
        props.onPickerHover(point, picture()!.displayId)
      return
    }
    if (!canSendInput())
      return
    // The browser reports the press of a second button as a move.
    const button = mouseButtonOf(e.button)
    if (button !== undefined && (e.buttons & MOUSE_BUTTON_BIT[button]) !== 0 && !pressed.has(button))
      pressButton(button, e)
    const point = toDesktop(at, pressed.size > 0 ? 'clamp' : 'reject')
    if (!point)
      return
    for (const press of pressed.values())
      press.point = point
    props.onInput(moveInput(point))
  }

  /** The rectangle of the drag in the pane. Its start moves with the picture when the user scrolls during the drag. */
  const draggedRect = ({ origin, current }: DragBox): PaneRect | undefined => {
    const { x, y } = scroll()
    return dragRect({ x: origin.x - x, y: origin.y - y }, current)
  }

  const pickDraggedRegion = (box: DragBox) => {
    const shown = mapping()
    if (!shown || covered())
      return
    const rect = draggedRect(box)
    if (!rect) {
      const point = toDesktop(box.current)
      if (point)
        props.onPickPoint(point, shown.display.displayId)
      return
    }
    const region = clipToPicture(rect, shown.drawn)
    if (!region)
      return
    const scope = props.pickerScope
    const serial = clearSerial
    void captureRegionPng(region, shown.drawn).then((crop) => {
      if (disposed || !props.active || covered() || props.pickerScope !== scope || clearSerial !== serial)
        return
      if (!crop) {
        showWarnToast('Cannot capture that region')
        return
      }
      const { x, y, width, height } = paneRectToDesktop(region, shown)
      props.onPickRegion({ x, y, width: Math.max(1, width), height: Math.max(1, height) }, crop, shown.display.displayId)
    })
  }

  const onPointerUp = (e: PointerEvent) => {
    twoFingerScroll.up(e.pointerId)
    if (isTouchInput(e)) {
      touch.up(isReleaseWithoutPosition(e)
        ? { pointerId: e.pointerId }
        : { pointerId: e.pointerId, ...panePoint(e) })
      return
    }
    releaseLiftedButtons(e)
    if (mouseButtonOf(e.button) === undefined)
      return
    const box = dragBox()
    if (!box || box.pointerId !== e.pointerId)
      return
    setDragBox(undefined)
    if (props.picking && props.pickerScope)
      pickDraggedRegion(isReleaseWithoutPosition(e) ? box : { ...box, current: clampToPane(panePoint(e)) })
  }

  /** The browser took the pointer away. This also follows each normal release, which leaves nothing to end. */
  const onPointerCancel = (e: PointerEvent) => {
    twoFingerScroll.up(e.pointerId)
    touch.cancel({ pointerId: e.pointerId, ...panePoint(e) })
    releaseButtons(e.pointerId)
    if (dragBox()?.pointerId === e.pointerId)
      setDragBox(undefined)
  }

  const onPointerLeave = () => {
    if (props.picking)
      props.onPickerHoverLeave()
  }

  const onMouseDown = (e: MouseEvent) => {
    // The default action moves the focus to the container. An input method then has no
    // editable target, and a press on a locked desktop takes the focus from Take Control.
    if (!covered() && mouseButtonOf(e.button) !== undefined)
      e.preventDefault()
  }

  const onWheel = (e: WheelEvent) => {
    if (!canSendInput())
      return
    e.preventDefault()
    const shown = mapping()
    const point = toDesktop(panePoint(e))
    if (shown && point)
      props.onInput(scrollInput(point, wheelDelta(e, desktopUnitsPerPanePx(shown), shown.display.logicalHeight), modifiersOf(e)))
  }

  const onKey = (e: KeyboardEvent): boolean => {
    if (props.captureShortcuts && isLocalShortcutReleaseChord(e)) {
      props.onReleaseShortcutCapture()
      return true
    }
    const input = keyInput(e, isMac())
    if (!input)
      return false
    props.onInput(input)
    return true
  }

  // Listen to the keyboard only while the desktop takes input. The textarea can hold a
  // part of a password, so it is emptied and loses the focus when that ends.
  createEffect(() => {
    if (!canSendInput())
      return
    onCleanup(attachRemoteTextInput(textarea, {
      viewport: container,
      isMac,
      onKey,
      onText: text => props.onInput({ case: 'type', value: text }),
      onBackspace: () => props.onInput({ case: 'press', value: { key: 'Backspace', modifiers: [] } }),
    }))
    if (document.activeElement === container)
      focusKeyboard()
  })

  createRenderEffect(on(canSendInput, (enabled) => {
    if (enabled)
      return
    // The queue of the pane sends these releases while this viewer holds the control.
    // Otherwise, the Worker released the buttons.
    releaseButtons()
    touch.reset()
    if (document.activeElement !== textarea)
      return
    if (untrack(() => props.active))
      container.focus({ preventScroll: true })
    else
      textarea.blur()
  }, { defer: true }))

  const measure = () => {
    const { width, height } = container.getBoundingClientRect()
    setPaneSize({ width, height })
    props.onViewSize({ width, height, devicePixelRatio: currentDevicePixelRatio() })
  }

  const mountCanvas = (el: HTMLCanvasElement) => {
    canvas = el
    decoderHost.mountCanvas(el)
  }

  createRenderEffect(on(() => props.active && !props.cleared, (showsFrames) => {
    if (!showsFrames)
      clearPaintedCanvas()
  }, { defer: true }))

  createEffect(on(() => props.pickerScope, () => setDragBox(undefined), { defer: true }))

  createEffect(on(() => props.privateEntry, () => {
    clearTimeout(keycapTimer)
    setKeycapLabel(undefined)
  }, { defer: true }))

  onMount(() => {
    props.mediaDecoderRef?.(decoderHost)
    props.viewportRef({
      handleMedia,
      handleClearFrame,
      handleKeycap,
      desktopRectToPane: (rect) => {
        const shown = mapping()
        return rect && shown ? desktopRectToPane(rect, shown) : null
      },
      captureDesktopRect,
      focusKeyboard,
      sendsKeys: () => canSendInput() && (document.activeElement === textarea || document.activeElement === container),
    })

    measure()
    const observer = createRafResizeObserver(measure)
    observer?.observe(container)
    // Not passive: a wheel of the viewer in control scrolls the desktop, and neither the picture nor the page.
    container.addEventListener('wheel', onWheel, { passive: false })
    // The release of a button outside of an inactive window never arrives.
    const onWindowBlur = () => releaseButtons()
    window.addEventListener('blur', onWindowBlur)

    onCleanup(() => {
      disposed = true
      clearTimeout(keycapTimer)
      observer?.disconnect()
      container.removeEventListener('wheel', onWheel)
      window.removeEventListener('blur', onWindowBlur)
      props.viewportRef(undefined)
      props.mediaDecoderRef?.(undefined)
      const pageOwnsCanvas = !decoderHost.ownsCanvas()
      decoderHost.dispose()
      if (canvas && pageOwnsCanvas)
        clearCanvas(canvas)
    })
  })

  const canvasStyle = (): JSX.CSSProperties => {
    const rect = drawnRect()
    return rect
      ? { left: `${rect.x}px`, top: `${rect.y}px`, width: `${rect.width}px`, height: `${rect.height}px` }
      : { visibility: 'hidden' }
  }

  const hoverBox = () => {
    const shown = mapping()
    const bounds = props.hoverPick?.bounds
    return shown && bounds ? desktopRectToPane(bounds, shown) : undefined
  }
  const dragOverlayRect = () => {
    const box = dragBox()
    return box ? draggedRect(box) : undefined
  }

  /** The message over the picture. A pause comes first, because it also removes the picture. */
  const curtain = (): { testId: string, message: string | undefined } | undefined => {
    if (props.cleared)
      return { testId: 'computer-cleared-curtain', message: props.clearedMessage }
    if (props.interruption !== undefined)
      return { testId: 'computer-interruption', message: props.interruption }
    return decodeFailed()
      ? { testId: 'computer-decode-failure', message: 'This browser cannot decode the picture of this desktop.' }
      : undefined
  }

  /** Where a point of the desktop is in the pane; undefined beside the picture, such as on another display. */
  const pointOnPicture = (point: Point | undefined): Point | undefined => {
    const shown = mapping()
    if (!shown || !point)
      return undefined
    const at = desktopToPane(point, shown)
    return isOnPicture(at, shown.drawn) ? at : undefined
  }

  /** The style of a pointer image, whose hotspot is at `at`. */
  const cursorShapeStyle = (shape: CursorShape) => {
    const shown = mapping()
    const scale = shown ? 1 / desktopUnitsPerPanePx(shown) / shape.scale : 0
    return {
      'width': `${shape.width * scale}px`,
      'height': `${shape.height * scale}px`,
      'margin-left': `${-shape.hotspotX * scale}px`,
      'margin-top': `${-shape.hotspotY * scale}px`,
    }
  }

  return (
    <>
      <div
        ref={scroller}
        class={styles.viewportScroller}
        classList={{ [styles.viewportScrollerActive]: realSize() && picture() !== undefined && !covered() }}
        data-testid="computer-viewport-scroller"
        onScroll={() => setScroll({ x: scroller.scrollLeft, y: scroller.scrollTop })}
      >
        <div
          ref={container}
          class={styles.viewport}
          classList={{ [styles.viewportScrollsByTouch]: realSize() && !takesTouches() }}
          tabIndex={-1}
          data-testid="computer-viewport"
          data-computer-viewport=""
          data-frame-seq={frameSeqAttr()}
          data-frame-cleared={frameClearedAttr() ? 'true' : 'false'}
          data-capturing-shortcuts={props.captureShortcuts ? 'true' : 'false'}
          onPointerDown={onPointerDown}
          onPointerMove={onPointerMove}
          onPointerUp={onPointerUp}
          onPointerCancel={onPointerCancel}
          onLostPointerCapture={onPointerCancel}
          onPointerLeave={onPointerLeave}
          onMouseDown={onMouseDown}
          onKeyDown={() => wake(cursor())}
          onContextMenu={e => e.preventDefault()}
        >
          <For each={[canvasKey()]}>
            {() => (
              <canvas
                ref={mountCanvas}
                class={styles.canvas}
                style={canvasStyle()}
                data-testid="computer-canvas"
                aria-hidden="true"
              />
            )}
          </For>

          <textarea
            ref={textarea}
            class={styles.keyboardSink}
            aria-label="Remote desktop keyboard input"
            autocomplete="off"
            autocorrect="off"
            autocapitalize="off"
            spellcheck={false}
            tabIndex={-1}
          />

          <Show when={props.picking && (hoverBox() || dragOverlayRect())}>
            <svg class={styles.overlaySvg} aria-hidden="true" data-testid="computer-pick-overlay">
              <Show when={hoverBox()}>
                {box => (
                  <rect
                    class={styles.pickHoverBox}
                    x={box().x}
                    y={box().y}
                    width={box().width}
                    height={box().height}
                  />
                )}
              </Show>
              <Show when={dragOverlayRect()}>
                {box => (
                  <rect
                    class={styles.pickDragBox}
                    x={box().x}
                    y={box().y}
                    width={box().width}
                    height={box().height}
                    data-testid="computer-region-drag-box"
                  />
                )}
              </Show>
            </svg>
          </Show>

          <Show when={pointOnPicture(cursor())}>
            {at => (
              <div
                class={styles.remoteCursor}
                style={{ left: `${at().x}px`, top: `${at().y}px` }}
                data-testid="computer-remote-cursor"
                aria-hidden="true"
              >
                <Show
                  when={cursor()?.shape}
                  keyed
                  fallback={<span class={styles.cursorArrow}><Icon icon={MousePointer} size="sm" /></span>}
                >
                  {shape => (
                    <canvas
                      ref={el => paintCursorShape(el, shape)}
                      class={styles.cursorShape}
                      style={cursorShapeStyle(shape)}
                      data-testid="computer-cursor-shape"
                    />
                  )}
                </Show>
              </div>
            )}
          </Show>

          <Show when={props.agentControls && pointOnPicture(agentCursor())}>
            {at => (
              <div
                class={styles.remoteCursor}
                style={{ left: `${at().x}px`, top: `${at().y}px` }}
                data-testid="computer-ghost-cursor"
              >
                <span class={styles.cursorArrow}><Icon icon={MousePointer} size="sm" /></span>
                <Show when={agentCursor()?.label}>
                  {label => <span class={styles.ghostCursorLabel}>{label()}</span>}
                </Show>
              </div>
            )}
          </Show>

          <For each={ripples()}>
            {ripple => (
              <Show when={pointOnPicture(ripple)}>
                {at => (
                  <div
                    class={styles.clickRipple}
                    style={{ left: `${at().x}px`, top: `${at().y}px` }}
                    data-testid="computer-click-ripple"
                    aria-hidden="true"
                  />
                )}
              </Show>
            )}
          </For>

          <Show when={props.keycapHudEnabled && keycapLabel()}>
            {label => (
              <div class={styles.keycapHud} data-testid="computer-keycap-hud" aria-live="polite">
                {label()}
              </div>
            )}
          </Show>

          {/* A screen reader announces a message that appears in a region which exists already. */}
          <div role="status">
            <Show when={curtain()}>
              {shown => (
                <div class={styles.curtain} data-testid={shown().testId}>
                  <Show when={shown().message}>{message => <span>{message()}</span>}</Show>
                </div>
              )}
            </Show>
          </div>
        </div>
        <Show when={scrollSize()}>
          {size => (
            <div
              class={styles.scrollRange}
              style={{ width: `${size().width}px`, height: `${size().height}px` }}
              data-testid="computer-viewport-scroll-range"
            />
          )}
        </Show>
      </div>

      {/* Outside of the viewport, which sends each press and each key to the desktop. */}
      <Show when={props.captureShortcuts && props.inputEnabled && !props.cleared}>
        <div class={styles.shortcutGrabPill} data-testid="computer-shortcut-grab-pill">
          <span>{`LeapMux shortcuts go to the desktop · Release: ${isMac() ? '⌃⌥⇧Esc' : 'Ctrl+Alt+Shift+Esc'}`}</span>
          <button
            type="button"
            class="outline small"
            data-testid="computer-shortcut-grab-release"
            onClick={() => props.onReleaseShortcutCapture()}
          >
            Release
          </button>
        </div>
      </Show>
    </>
  )
}
