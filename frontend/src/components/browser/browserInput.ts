import type { Point } from './browserGeometry'
import type { BrowserInputEvent } from '~/generated/proto/leapmux/v1/browser_pb'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { BrowserInputEventSchema, BrowserKeyAction, BrowserMouseAction, BrowserMouseButton } from '~/generated/proto/leapmux/v1/browser_pb'
import { scheduleDeferredFrame } from '~/lib/animationFrame'
import { ChannelError } from '~/lib/channelError'
import { createLogger } from '~/lib/logger'

/**
 * A Browser tab's input, from the DOM of the pane to the batches that
 * `SendBrowserInput` applies on the Worker.
 *
 * Two halves. The first maps DOM events to `BrowserInputEvent`s: pointer,
 * wheel, keyboard, composition (IME), paste, and touch. The second is the
 * queue that batches them per animation frame and keeps one batch in flight.
 */

const log = createLogger('browserInput')

// ---------------------------------------------------------------------------
// DOM events to BrowserInputEvent
// ---------------------------------------------------------------------------

/** The CDP `Input` modifier bits that every input event carries. */
export const CDP_MODIFIER = {
  alt: 1,
  ctrl: 2,
  meta: 4,
  shift: 8,
} as const

/** The modifier keys that a DOM event reports held. */
export interface ModifierState {
  altKey: boolean
  ctrlKey: boolean
  metaKey: boolean
  shiftKey: boolean
}

/** The CDP modifier mask of `e`. */
export function modifiersOf(e: ModifierState): number {
  return (e.altKey ? CDP_MODIFIER.alt : 0)
    | (e.ctrlKey ? CDP_MODIFIER.ctrl : 0)
    | (e.metaKey ? CDP_MODIFIER.meta : 0)
    | (e.shiftKey ? CDP_MODIFIER.shift : 0)
}

/**
 * The button of a DOM `MouseEvent.button`. The back and forward buttons map
 * to NONE: the protocol has no value for them, and a page that sees a left
 * click for one would act on it.
 */
export function mouseButtonOf(domButton: number): BrowserMouseButton {
  switch (domButton) {
    case 0:
      return BrowserMouseButton.LEFT
    case 1:
      return BrowserMouseButton.MIDDLE
    case 2:
      return BrowserMouseButton.RIGHT
    default:
      return BrowserMouseButton.NONE
  }
}

/** What a pointer event carries that a mouse event needs. */
export interface PointerState extends ModifierState {
  /** `MouseEvent.button` of a press or a release. */
  button: number
  /** `MouseEvent.buttons`: left=1, right=2, middle=4, which is CDP's own mask. */
  buttons: number
}

/**
 * A mouse event at `point` (page CSS px). A move names no button, and a press
 * or a release names its own; `buttons` always says which are held.
 */
export function mouseInput(action: BrowserMouseAction, point: Point, e: PointerState, clickCount: number): BrowserInputEvent {
  return create(BrowserInputEventSchema, {
    event: {
      case: 'mouse',
      value: {
        action,
        x: point.x,
        y: point.y,
        button: action === BrowserMouseAction.MOVE
          ? BrowserMouseButton.NONE
          : mouseButtonOf(e.button),
        buttons: e.buttons,
        clickCount: action === BrowserMouseAction.MOVE
          ? 0
          : clickCount,
        modifiers: modifiersOf(e),
      },
    },
  })
}

/** Clear the viewer's hover highlight in this picker activation. */
export function pickerPointerLeaveInput(activationId: string): BrowserInputEvent {
  return create(BrowserInputEventSchema, {
    event: { case: 'pickerPointerLeave', value: activationId },
  })
}

/** A wheel event at `point`, scrolling by `delta` (both in page CSS px). */
export function wheelInput(point: Point, delta: Point, modifiers: number): BrowserInputEvent {
  return create(BrowserInputEventSchema, {
    event: {
      case: 'wheel',
      value: {
        x: point.x,
        y: point.y,
        deltaX: delta.x,
        deltaY: delta.y,
        modifiers,
      },
    },
  })
}

/**
 * The pixels of one wheel "line", for a `WheelEvent` in line mode (Firefox's
 * mouse wheel). Chromium scrolls 40 px per line step.
 */
const WHEEL_LINE_PX = 40

/** What a DOM `WheelEvent` carries that a delta needs. */
export interface WheelState {
  deltaX: number
  deltaY: number
  /** `WheelEvent.deltaMode`: 0 pixels, 1 lines, 2 pages. */
  deltaMode: number
}

/**
 * A wheel event's delta in page CSS px.
 *
 * `pagePxPerPanePx` converts the pane's pixels to the page's, so the page
 * scrolls by what the pane shows it scrolling. A page step is the page
 * viewport's height, `pageHeight`.
 */
export function wheelDelta(e: WheelState, pagePxPerPanePx: number, pageHeight: number): Point {
  switch (e.deltaMode) {
    case 1:
      return { x: e.deltaX * WHEEL_LINE_PX, y: e.deltaY * WHEEL_LINE_PX }
    case 2:
      return { x: e.deltaX * pageHeight, y: e.deltaY * pageHeight }
    default:
      return { x: e.deltaX * pagePxPerPanePx, y: e.deltaY * pagePxPerPanePx }
  }
}

/** What a `KeyboardEvent` carries that a key event needs. */
export interface KeyState extends ModifierState {
  key: string
  code: string
  location: number
  repeat: boolean
}

/** A key press or release, as `KeyboardEvent` states it. */
export function keyInput(action: BrowserKeyAction, e: KeyState): BrowserInputEvent {
  return create(BrowserInputEventSchema, {
    event: {
      case: 'key',
      value: {
        action,
        key: e.key,
        code: e.code,
        modifiers: modifiersOf(e),
        repeat: e.repeat,
        location: e.location,
      },
    },
  })
}

/** The text that an input method composes, with the caret at its end. */
export function compositionInput(text: string): BrowserInputEvent {
  const end = text.length
  return create(BrowserInputEventSchema, {
    event: {
      case: 'composition',
      value: { text, selectionStart: end, selectionEnd: end },
    },
  })
}

/** Text to insert at the caret: a paste, or a committed composition. */
export function insertTextInput(text: string): BrowserInputEvent {
  return create(BrowserInputEventSchema, {
    event: { case: 'insertText', value: text },
  })
}

/** A second press within this time and distance of the first counts as one more click. */
const MULTI_CLICK_MS = 500
const MULTI_CLICK_SLOP_PX = 4

/** What a press carries that a click count needs. */
export interface PressState {
  button: number
  /** `UIEvent.detail`: the platform's click count, or 0 where it gives none. */
  detail: number
  timeStamp: number
  clientX: number
  clientY: number
}

/**
 * The click count of each press: `detail` when the platform states it, as a
 * mouse event does, and else a count of presses of the same button close in
 * time and place. A pointer event states no count in some engines.
 */
export function createClickCounter(): (e: PressState) => number {
  let last: { button: number, timeStamp: number, x: number, y: number, count: number } | undefined
  return (e) => {
    const near = last !== undefined
      && last.button === e.button
      && e.timeStamp - last.timeStamp <= MULTI_CLICK_MS
      && Math.abs(e.clientX - last.x) <= MULTI_CLICK_SLOP_PX
      && Math.abs(e.clientY - last.y) <= MULTI_CLICK_SLOP_PX
    const count = e.detail > 0
      ? e.detail
      : near
        ? last!.count + 1
        : 1
    last = {
      button: e.button,
      timeStamp: e.timeStamp,
      x: e.clientX,
      y: e.clientY,
      count,
    }
    return count
  }
}

/** A pointer with no button held and no modifier, as a finger moves it. */
const BARE_POINTER: PointerState = {
  button: 0,
  buttons: 0,
  altKey: false,
  ctrlKey: false,
  metaKey: false,
  shiftKey: false,
}

/** A pointer move to `point` (page CSS px) with no button held and no modifier. */
export function hoverInput(point: Point): BrowserInputEvent {
  return mouseInput(BrowserMouseAction.MOVE, point, BARE_POINTER, 0)
}

/**
 * A left click at `point` (page CSS px) with no modifier: a move, a press and
 * a release, so a page's hover state settles before its click.
 */
export function clickInputs(point: Point): BrowserInputEvent[] {
  return [
    hoverInput(point),
    mouseInput(BrowserMouseAction.DOWN, point, { ...BARE_POINTER, buttons: 1 }, 1),
    mouseInput(BrowserMouseAction.UP, point, BARE_POINTER, 1),
  ]
}

/** A finger that moves farther than this is a swipe, not a tap. */
const TAP_SLOP_PX = 8

/** One touch pointer, in pane CSS px. */
export interface TouchPoint {
  pointerId: number
  x: number
  y: number
}

/** Where a tap landed: in page CSS px, and in pane CSS px. */
export interface TouchTap {
  page: Point
  pane: Point
}

export interface TouchGestureOptions {
  push: (event: BrowserInputEvent) => void
  /** Map a pane point to page CSS px; null in the letterbox. */
  toPage: (point: Point) => Point | null
  /** Page CSS px per pane CSS px; see `pagePxPerPanePx` in browserGeometry. */
  pagePxPerPanePx: () => number
  /**
   * Take a tap instead of clicking it. Return true to take it: the gesture
   * then sends nothing for the tap. The element picker takes each tap, so the
   * first tap only shows which element a click would pick.
   */
  onTap?: (tap: TouchTap) => boolean
}

/**
 * Turn one finger on the pane into mouse and wheel input.
 *
 * - A tap is a mouse move, a press and a release at the finger's position,
 *   so the page's hover state settles before its click. If the release has
 *   no position, use the tap's start. `onTap` may take the tap instead.
 * - A one-finger swipe is wheel events at the point where it started, in the
 *   direction the content follows the finger.
 *
 * A second finger ends the gesture: the protocol has no pinch, and a tap at
 * one of two fingers would click where the user did not mean to.
 */
export function createTouchGestures(opts: TouchGestureOptions) {
  let active: { pointerId: number, start: Point, startPage: Point, last: Point, swiping: boolean } | undefined

  return {
    down(p: TouchPoint): void {
      if (active) {
        active = undefined
        return
      }
      const startPage = opts.toPage(p)
      if (!startPage)
        return
      active = {
        pointerId: p.pointerId,
        start: { x: p.x, y: p.y },
        startPage,
        last: { x: p.x, y: p.y },
        swiping: false,
      }
    },

    move(p: TouchPoint): void {
      if (!active || active.pointerId !== p.pointerId)
        return
      if (!active.swiping && Math.hypot(p.x - active.start.x, p.y - active.start.y) <= TAP_SLOP_PX)
        return
      active.swiping = true
      const scale = opts.pagePxPerPanePx()
      // The content follows the finger: a finger moving up scrolls down.
      const delta = { x: (active.last.x - p.x) * scale, y: (active.last.y - p.y) * scale }
      active.last = { x: p.x, y: p.y }
      if (delta.x !== 0 || delta.y !== 0)
        opts.push(wheelInput(active.startPage, delta, 0))
    },

    up(p: TouchPoint | Pick<TouchPoint, 'pointerId'>): void {
      const gesture = active
      if (!gesture || gesture.pointerId !== p.pointerId)
        return
      active = undefined
      const release = 'x' in p
        ? p
        : gesture.start
      if (gesture.swiping || Math.hypot(release.x - gesture.start.x, release.y - gesture.start.y) > TAP_SLOP_PX)
        return
      const lifted = opts.toPage(release)
      // A finger lifted in the letterbox taps where it went down.
      const at = lifted ?? gesture.startPage
      const tap = {
        page: at,
        pane: lifted
          ? { x: release.x, y: release.y }
          : gesture.start,
      }
      if (opts.onTap?.(tap))
        return
      for (const event of clickInputs(at))
        opts.push(event)
    },

    reset(): void {
      active = undefined
    },

    cancel(p: TouchPoint): void {
      if (active?.pointerId === p.pointerId)
        active = undefined
    },
  }
}

/** The `keyCode` that a browser reports for a keystroke an input method took. */
const KEY_CODE_IME_PROCESS = 229

export interface TextInputOptions {
  push: (event: BrowserInputEvent) => void
  /**
   * The copy chord (Cmd+C on macOS, Ctrl+C elsewhere). The pane reads the
   * page's selection; the chord does not reach the page, whose clipboard is
   * the Worker's, not the user's.
   */
  onCopy: () => void
  /** Whether Cmd, not Ctrl, is the platform's command modifier. */
  isMac: () => boolean
}

/**
 * Translate the keyboard of a hidden `<textarea>` that holds the pane's focus.
 *
 * The textarea exists so that an input method and a paste have a target; the
 * text that it collects goes to the page and never stays in it.
 *
 * - A key that no input method takes goes to the page as a key press, and
 *   its default is prevented, so the textarea collects nothing and the host
 *   browser acts on nothing (Tab, Backspace, Space scrolling).
 * - A composition (`compositionupdate`, `compositionend`) goes as the
 *   composed text, then as the committed text.
 * - WKWebView drives an input method with `input` events and no composition
 *   at all, replacing what it inserted a moment before (`terminalIme.ts`
 *   records the trace). Every such edit is sent as the difference from the
 *   textarea's previous value: one Backspace per removed character, then the
 *   inserted text. The value stays until the next key press that no input
 *   method took, so a replacement still finds what it replaces.
 * - A paste goes as `insert_text`. The paste chord itself is not sent, so the
 *   page never pastes the Worker's clipboard.
 *
 * Returns a function that detaches every listener.
 */
export function attachTextInput(textarea: HTMLTextAreaElement, opts: TextInputOptions): () => void {
  let composing = false
  // The textarea's value as last sent; the difference from it is what an
  // `input` event added or removed.
  let sent = ''
  // The codes whose key-down the page did not receive, so their key-up is
  // not sent either.
  const withheld = new Set<string>()

  const clear = () => {
    textarea.value = ''
    sent = ''
  }

  const commandHeld = (e: KeyboardEvent) => (opts.isMac()
    ? e.metaKey
    : e.ctrlKey) && !e.altKey && !e.shiftKey
  const imeTook = (e: KeyboardEvent) => e.isComposing || e.keyCode === KEY_CODE_IME_PROCESS || e.key === 'Process'

  const onKeyDown = (e: KeyboardEvent) => {
    if (imeTook(e) || e.key === 'Dead')
      return
    const lower = e.key.toLowerCase()
    if (commandHeld(e) && lower === 'c') {
      e.preventDefault()
      withheld.add(e.code)
      opts.onCopy()
      return
    }
    if (commandHeld(e) && lower === 'v') {
      // The paste event that follows carries the user's clipboard.
      withheld.add(e.code)
      return
    }
    e.preventDefault()
    clear()
    opts.push(keyInput(BrowserKeyAction.DOWN, e))
  }

  const onKeyUp = (e: KeyboardEvent) => {
    if (withheld.delete(e.code) || imeTook(e) || e.key === 'Dead')
      return
    opts.push(keyInput(BrowserKeyAction.UP, e))
  }

  const onCompositionStart = () => {
    composing = true
  }

  const onCompositionUpdate = (e: CompositionEvent) => {
    opts.push(compositionInput(e.data))
  }

  const onCompositionEnd = (e: CompositionEvent) => {
    composing = false
    // An empty commit cancels the composition: an empty composition clears
    // the text that the page shows as composing, and inserts nothing.
    opts.push(e.data
      ? insertTextInput(e.data)
      : compositionInput(''))
    clear()
  }

  const onInput = (e: Event) => {
    if (composing || (e as InputEvent).isComposing)
      return
    const value = textarea.value
    const before = Array.from(sent)
    const after = Array.from(value)
    let common = 0
    while (common < before.length && common < after.length && before[common] === after[common])
      common++
    const noModifier = {
      altKey: false,
      ctrlKey: false,
      metaKey: false,
      shiftKey: false,
      location: 0,
      repeat: false,
    }
    for (let i = common; i < before.length; i++) {
      const backspace = { ...noModifier, key: 'Backspace', code: 'Backspace' }
      opts.push(keyInput(BrowserKeyAction.DOWN, backspace))
      opts.push(keyInput(BrowserKeyAction.UP, backspace))
    }
    const inserted = after.slice(common).join('')
    if (inserted)
      opts.push(insertTextInput(inserted))
    sent = value
  }

  const onPaste = (e: ClipboardEvent) => {
    e.preventDefault()
    const text = e.clipboardData?.getData('text/plain') ?? ''
    if (text)
      opts.push(insertTextInput(text))
  }

  const onBlur = () => {
    composing = false
    withheld.clear()
    clear()
  }

  textarea.addEventListener('keydown', onKeyDown)
  textarea.addEventListener('keyup', onKeyUp)
  textarea.addEventListener('compositionstart', onCompositionStart)
  textarea.addEventListener('compositionupdate', onCompositionUpdate)
  textarea.addEventListener('compositionend', onCompositionEnd)
  textarea.addEventListener('input', onInput)
  textarea.addEventListener('paste', onPaste)
  textarea.addEventListener('blur', onBlur)
  return () => {
    textarea.removeEventListener('keydown', onKeyDown)
    textarea.removeEventListener('keyup', onKeyUp)
    textarea.removeEventListener('compositionstart', onCompositionStart)
    textarea.removeEventListener('compositionupdate', onCompositionUpdate)
    textarea.removeEventListener('compositionend', onCompositionEnd)
    textarea.removeEventListener('input', onInput)
    textarea.removeEventListener('paste', onPaste)
    textarea.removeEventListener('blur', onBlur)
  }
}

// ---------------------------------------------------------------------------
// The batch queue
// ---------------------------------------------------------------------------

/** One `SendBrowserInput` request, without its tab. */
export interface BrowserInputBatch {
  viewerId: string
  seq: bigint
  events: BrowserInputEvent[]
}

export interface BrowserInputQueue {
  /** The viewer id of the next batch. A refused batch starts a new one; see `push`. */
  viewerId: () => string
  /**
   * Queue one event for the next batch.
   *
   * A pointer move right after another pointer move replaces it, so a fast
   * drag sends the newest point. While a batch is in flight, consecutive
   * wheels at the same point and in the same direction combine their deltas.
   * A press, release, key, composition, and text insert each reach the page in
   * order.
   */
  push: (event: BrowserInputEvent) => void
  /**
   * The pane's stream answered again after a failure. A batch whose send
   * failed on the way is sent again, once, with its own seq.
   */
  streamReconnected: () => void
  /** Stop: nothing is sent after this. */
  dispose: () => void
}

export interface BrowserInputQueueOptions {
  /** Run `flush` in the next animation frame; returns a canceller. */
  scheduleFrame?: (flush: () => void) => () => void
  /** A new viewer id. */
  newViewerId?: () => string
}

/**
 * Whether the Worker refused a batch outright: it answered with a status of
 * its own, other than Unavailable. Such a batch was not applied, and sending
 * it again earns the same answer -- "take control first" while an agent
 * controls the tab. `callWorker` already retried an Unavailable answer.
 */
function isRefusal(err: unknown): boolean {
  return err instanceof ChannelError && err.source === 'rpc' && err.code !== Code.Unavailable
}

function isPointerMove(event: BrowserInputEvent | undefined): boolean {
  return event?.event.case === 'mouse' && event.event.value.action === BrowserMouseAction.MOVE
}

/** Combine wheel deltas only while the point, modifiers, and direction stay the same. */
function mergeWheelInput(previous: BrowserInputEvent | undefined, next: BrowserInputEvent): BrowserInputEvent | undefined {
  if (previous?.event.case !== 'wheel' || next.event.case !== 'wheel')
    return undefined
  const previousWheel = previous.event.value
  const nextWheel = next.event.value
  if (previousWheel.x !== nextWheel.x || previousWheel.y !== nextWheel.y || previousWheel.modifiers !== nextWheel.modifiers
    || Math.sign(previousWheel.deltaX) !== Math.sign(nextWheel.deltaX) || Math.sign(previousWheel.deltaY) !== Math.sign(nextWheel.deltaY)) {
    return undefined
  }
  const delta = { x: previousWheel.deltaX + nextWheel.deltaX, y: previousWheel.deltaY + nextWheel.deltaY }
  return Number.isFinite(delta.x) && Number.isFinite(delta.y)
    ? wheelInput({ x: nextWheel.x, y: nextWheel.y }, delta, nextWheel.modifiers)
    : undefined
}

/**
 * Batch a viewer's input for `SendBrowserInput`.
 *
 * - Events collect until the next animation frame, then go as one batch.
 * - One batch is in flight at a time, so two batches never race through
 *   `DispatchAsync` on the Worker. The next batch waits for the first.
 * - Each batch carries `viewer_id` and a `seq` from 1. The Worker applies each
 *   (viewer_id, seq) once, in order.
 * - A batch that failed on the way stays in flight and is sent again, with
 *   the same seq, when the stream reconnects -- never on a timer: `callWorker`
 *   already retries an Unavailable answer by itself, and a second retry here
 *   would only add load to a link that is down. If the stream reconnected
 *   while the batch was still on its way, the batch goes again at once.
 * - A batch that the Worker refused is dropped, and the queue starts a new
 *   sequence under a new viewer id: the Worker holds a later seq for up to 2 s
 *   while it waits for an earlier one, and the refused seq never comes.
 */
export function createBrowserInputQueue(
  send: (batch: BrowserInputBatch) => Promise<unknown>,
  opts: BrowserInputQueueOptions = {},
): BrowserInputQueue {
  const scheduleFrame = opts.scheduleFrame ?? scheduleDeferredFrame
  const newViewerId = opts.newViewerId ?? (() => crypto.randomUUID())
  let viewerId = newViewerId()
  let nextSeq = 1n
  let pending: BrowserInputEvent[] = []
  // A flush is scheduled. Kept apart from the canceller, because a scheduler
  // may run `flush` before it returns, and its canceller is stale by then.
  let frameScheduled = false
  let cancelFrame: (() => void) | undefined
  let disposed = false
  // The reconnects seen so far. A batch records the count at its send, so a
  // failure can tell whether the stream came back while the batch was away.
  let reconnects = 0
  let inFlight: { batch: BrowserInputBatch, sentAt: number, failed: boolean } | undefined

  function sendInFlight() {
    const flight = inFlight
    if (!flight)
      return
    flight.failed = false
    flight.sentAt = reconnects
    // A sender that throws is a failed send, never an exception in the DOM
    // handler that pushed the event.
    let sending: Promise<unknown>
    try {
      sending = send(flight.batch)
    }
    catch (err) {
      sending = Promise.reject(err)
    }
    void sending.then(
      () => {
        if (disposed || inFlight !== flight)
          return
        inFlight = undefined
        flush()
      },
      (err: unknown) => {
        if (disposed || inFlight !== flight)
          return
        if (isRefusal(err)) {
          log.debug('the Worker refused an input batch', { seq: flight.batch.seq, err })
          inFlight = undefined
          viewerId = newViewerId()
          nextSeq = 1n
          flush()
          return
        }
        flight.failed = true
        // The stream came back while this batch was on its way, so the
        // reconnect that would resend it already happened.
        if (flight.sentAt !== reconnects)
          sendInFlight()
      },
    )
  }

  function flush() {
    frameScheduled = false
    cancelFrame = undefined
    if (disposed || inFlight || pending.length === 0)
      return
    inFlight = {
      batch: { viewerId, seq: nextSeq, events: pending },
      sentAt: reconnects,
      failed: false,
    }
    nextSeq += 1n
    pending = []
    sendInFlight()
  }

  return {
    viewerId: () => viewerId,
    push(event) {
      if (disposed)
        return
      const previous = pending.at(-1)
      const replacement = isPointerMove(event) && isPointerMove(previous)
        ? event
        : inFlight && mergeWheelInput(previous, event)
      if (replacement)
        pending[pending.length - 1] = replacement
      else
        pending.push(event)
      if (frameScheduled || inFlight)
        return
      frameScheduled = true
      const cancel = scheduleFrame(flush)
      if (frameScheduled)
        cancelFrame = cancel
    },
    streamReconnected() {
      reconnects++
      if (!disposed && inFlight?.failed)
        sendInFlight()
    },
    dispose() {
      disposed = true
      cancelFrame?.()
      cancelFrame = undefined
      frameScheduled = false
      pending = []
      inFlight = undefined
    },
  }
}
