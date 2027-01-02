import type { ComputerInputEvent, PointerButton } from './computerInputEvents'
import type { Point } from '~/components/browser/browserGeometry'
import { scheduleDeferredFrame } from '~/lib/animationFrame'
import { createLogger } from '~/lib/logger'
import { buttonInput, moveInput } from './computerInputEvents'

const log = createLogger('computerInputQueue')

/** The least time between two moves of `wake`. The companion acts on one in each second. */
const WAKE_INTERVAL_MS = 1000

export interface ComputerInputBatch {
  viewerId: string
  sessionGeneration: bigint
  events: ComputerInputEvent[]
}

export interface ComputerInputQueue {
  push: (event: ComputerInputEvent) => void
  /**
   * Send one move to `point` during an interruption, while `canSend` is false. The
   * companion refuses the move, but turns on a display that sleeps. It sends nothing
   * without the control, beside another batch, and within a second after the last one.
   */
  wake: (point: Point) => void
  /**
   * Drop the input that waits, and release each mouse button that the desktop can
   * still hold. The batch on its way stays, so no second batch overtakes it.
   */
  clear: () => void
  /**
   * Drop the input that waits, and send nothing. For a session that the Worker
   * paused or gave a new generation: it released every held button itself.
   */
  abandon: () => void
  /** `clear`, and then refuse all later input. */
  dispose: () => void
}

export interface ComputerInputQueueOptions {
  /** The ID of the viewer that owns this pane. */
  viewerId: string
  /** The generation of the session now; `0n` blocks every batch. */
  getSessionGeneration: () => bigint
  /** Whether new input can go to the desktop. */
  canSend: () => boolean
  /**
   * Whether this viewer still holds the control. It can hold while `canSend` does
   * not, such as for a hidden pane, and the queue can then still release a button.
   */
  holdsControl: () => boolean
  /** A batch failed. The queue never sends it again. */
  onRefused?: (err: unknown) => void
  /** The desktop took a batch. */
  onAccepted?: () => void
  scheduleFrame?: (flush: () => void) => () => void
}

/** The mouse buttons that are down, each with the last point of the pointer. */
type HeldButtons = Map<PointerButton, Point>

interface Flight {
  /** The buttons that can be down when the batch stopped at an unknown event. */
  possiblyHeld: HeldButtons
  /** The batch holds only the releases of `clear`. */
  isRelease: boolean
  epoch: number
}

/** Apply one event to `held`, as the desktop does. */
function trackButtons(held: HeldButtons, event: ComputerInputEvent): void {
  switch (event.case) {
    case 'mouseDown':
      held.set(event.value.button, event.value.target.target.value)
      break
    case 'mouseUp':
      held.delete(event.value.button)
      break
    case 'move':
      for (const button of held.keys())
        held.set(button, event.value.target.value)
      break
    case 'scroll':
    case 'press':
    case 'type':
      break
  }
}

/** One scroll in place of two that follow each other, or undefined when the desktop would act in another way. */
function mergeScrollInput(previous: ComputerInputEvent | undefined, next: ComputerInputEvent): ComputerInputEvent | undefined {
  if (previous?.case !== 'scroll' || next.case !== 'scroll')
    return undefined
  const [a, b] = [previous.value, next.value]
  const [from, to] = [a.target.target.value, b.target.target.value]
  if (
    from.x !== to.x
    || from.y !== to.y
    || a.modifiers.join(',') !== b.modifiers.join(',')
    || Math.sign(a.deltaX) !== Math.sign(b.deltaX)
    || Math.sign(a.deltaY) !== Math.sign(b.deltaY)
  ) {
    return undefined
  }
  const deltaX = a.deltaX + b.deltaX
  const deltaY = a.deltaY + b.deltaY
  return Number.isFinite(deltaX) && Number.isFinite(deltaY)
    ? { case: 'scroll', value: { ...b, deltaX, deltaY } }
    : undefined
}

/**
 * Batch viewer pointer and keyboard events for `SendComputerInput`.
 *
 * - One batch is on its way at a time, so the desktop receives the input in order.
 * - Each event keeps the `session_generation` of its arrival. The queue drops the
 *   events when the generation or the control changes before it sends them, and
 *   never gives a newer generation to older input.
 * - It never sends a failed batch again, because a lost reply can follow a partial
 *   or a full execution. It drops the input behind the failed batch also.
 * - A dropped release must not leave a button down. The queue therefore tracks
 *   the buttons that it pressed, and releases them when it drops input while this
 *   viewer still holds the control. A release can repeat, because it does nothing
 *   to a button that is up.
 * - It merges consecutive `move` events, and `scroll` events that wait behind a
 *   batch.
 * - During an interruption, `wake` sends one move and nothing else.
 */
export function createComputerInputQueue(
  send: (batch: ComputerInputBatch) => Promise<unknown>,
  opts: ComputerInputQueueOptions,
): ComputerInputQueue {
  const scheduleFrame = opts.scheduleFrame ?? scheduleDeferredFrame
  let pending: ComputerInputEvent[] = []
  let pendingGeneration = 0n
  // New input needs `canSend`. The releases of `clear` and the move of `wake` need only the control.
  let pendingKind: 'input' | 'release' | 'wake' = 'input'
  let wokeAt = Number.NEGATIVE_INFINITY
  let cancelFrame: (() => void) | undefined
  let frameScheduled = false
  let disposed = false
  let flight: Flight | undefined
  // `abandon` starts a new epoch. The result of an older batch then says nothing
  // about the buttons and needs no message.
  let epoch = 0

  let held: HeldButtons = new Map()
  let heldGeneration = 0n

  function cancelScheduledFlush() {
    cancelFrame?.()
    cancelFrame = undefined
    frameScheduled = false
  }

  function dropPending() {
    cancelScheduledFlush()
    pending = []
    pendingKind = 'input'
  }

  function abandon() {
    epoch++
    dropPending()
    held.clear()
  }

  function clear() {
    dropPending()
    if (held.size === 0)
      return
    if (heldGeneration !== opts.getSessionGeneration() || !opts.holdsControl()) {
      // The Worker releases every button when the generation or the control changes.
      held.clear()
      return
    }
    pending = Array.from(held, ([button, point]) => buttonInput('mouseUp', point, button, []))
    pendingGeneration = heldGeneration
    pendingKind = 'release'
    flush()
  }

  function settle(done: Flight, failure?: { err: unknown }) {
    flight = undefined
    if (done.epoch === epoch) {
      if (failure) {
        log.debug('computer input batch failed; dropping without replay', { err: failure.err })
        if (!disposed)
          opts.onRefused?.(failure.err)
        // One attempt to release is the limit. The Worker releases the buttons when
        // the control of this viewer ends.
        held = done.isRelease
          ? new Map()
          : done.possiblyHeld
        clear()
        return
      }
      if (!disposed)
        opts.onAccepted?.()
    }
    flush()
  }

  function flush() {
    cancelScheduledFlush()
    if (flight || pending.length === 0)
      return
    const generation = opts.getSessionGeneration()
    const permitted = generation !== 0n && generation === pendingGeneration
      && (pendingKind === 'input' ? opts.canSend() : opts.holdsControl())
    if (!permitted) {
      clear()
      return
    }
    const events = pending
    const isRelease = pendingKind === 'release'
    pending = []
    pendingKind = 'input'
    if (heldGeneration !== generation) {
      held.clear()
      heldGeneration = generation
    }
    const possiblyHeld: HeldButtons = new Map(held)
    for (const event of events) {
      if (event.case !== 'mouseUp')
        trackButtons(possiblyHeld, event)
      trackButtons(held, event)
    }
    const current: Flight = { possiblyHeld, isRelease, epoch }
    flight = current
    let sending: Promise<unknown>
    try {
      sending = send({ viewerId: opts.viewerId, sessionGeneration: generation, events })
    }
    catch (err) {
      sending = Promise.reject(err)
    }
    void sending.then(() => settle(current), (err: unknown) => settle(current, { err }))
  }

  /** Whether `button` is down after the desktop runs every event that waits. */
  function isDown(button: PointerButton): boolean {
    const down: HeldButtons = new Map(held)
    for (const event of pending)
      trackButtons(down, event)
    return down.has(button)
  }

  return {
    push(event) {
      const generation = opts.getSessionGeneration()
      if (disposed || generation === 0n || !opts.canSend())
        return
      if (pending.length > 0 && pendingGeneration !== generation)
        clear()
      // `clear` released this button already, although the finger still holds it.
      if (event.case === 'mouseUp' && !isDown(event.value.button))
        return
      pendingGeneration = generation
      pendingKind = 'input'
      const previous = pending.at(-1)
      const replacement = event.case === 'move' && previous?.case === 'move'
        ? event
        : flight && mergeScrollInput(previous, event)
      if (replacement)
        pending[pending.length - 1] = replacement
      else
        pending.push(event)
      if (frameScheduled || flight)
        return
      frameScheduled = true
      const cancel = scheduleFrame(flush)
      if (frameScheduled)
        cancelFrame = cancel
    },
    wake(point) {
      const generation = opts.getSessionGeneration()
      const now = performance.now()
      if (disposed || generation === 0n || !opts.holdsControl() || flight || pending.length > 0 || now - wokeAt < WAKE_INTERVAL_MS)
        return
      wokeAt = now
      pending = [moveInput(point)]
      pendingGeneration = generation
      pendingKind = 'wake'
      flush()
    },
    clear,
    abandon,
    dispose() {
      clear()
      disposed = true
    },
  }
}
