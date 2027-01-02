import type { BrowserInputEvent } from '~/generated/proto/leapmux/v1/browser_pb'
import { Code } from '@connectrpc/connect'
import { BrowserMouseAction } from '~/generated/proto/leapmux/v1/browser_pb'
import { scheduleDeferredFrame } from '~/lib/animationFrame'
import { ChannelError } from '~/lib/channelError'
import { randomUUID } from '~/lib/idGenerator'
import { createLogger } from '~/lib/logger'
import { wheelInput } from './browserInputEvents'

const log = createLogger('browserInputQueue')

/** One `SendBrowserInput` request, without its tab. */
export interface BrowserInputBatch {
  viewerId: string
  seq: bigint
  events: BrowserInputEvent[]
}

export interface BrowserInputQueue {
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
   *
   * The stream runs on the media channel, and input on the control channel. When
   * only the control channel fails, the stream stays open and this call never comes
   * (see `isStreamOpen`).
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
  /** Whether the pane's stream is open. A failed batch then waits for no reconnect. */
  isStreamOpen?: () => boolean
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
 * - While the stream stays open, no reconnect comes. The failed batch goes again
 *   once at once, and then with each later event of the user. The Worker applies
 *   each seq once, so a batch that arrived before its answer got lost is safe.
 * - A batch that the Worker refused is dropped, and the queue starts a new
 *   sequence under a new viewer id: the Worker holds a later seq for up to 2 s
 *   while it waits for an earlier one, and the refused seq never comes.
 */
export function createBrowserInputQueue(
  send: (batch: BrowserInputBatch) => Promise<unknown>,
  opts: BrowserInputQueueOptions = {},
): BrowserInputQueue {
  const scheduleFrame = opts.scheduleFrame ?? scheduleDeferredFrame
  const newViewerId = opts.newViewerId ?? randomUUID
  const isStreamOpen = opts.isStreamOpen ?? (() => false)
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
  let inFlight: { batch: BrowserInputBatch, sentAt: number, failed: boolean, resent: boolean } | undefined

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
        if (flight.sentAt !== reconnects) {
          sendInFlight()
        }
        else if (isStreamOpen() && !flight.resent) {
          flight.resent = true
          sendInFlight()
        }
      },
    )
  }

  function flush() {
    frameScheduled = false
    cancelFrame = undefined
    if (disposed)
      return
    if (inFlight?.failed && isStreamOpen()) {
      sendInFlight()
      return
    }
    if (inFlight || pending.length === 0)
      return
    inFlight = {
      batch: { viewerId, seq: nextSeq, events: pending },
      sentAt: reconnects,
      failed: false,
      resent: false,
    }
    nextSeq += 1n
    pending = []
    sendInFlight()
  }

  return {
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
      if (frameScheduled || (inFlight && !inFlight.failed))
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
