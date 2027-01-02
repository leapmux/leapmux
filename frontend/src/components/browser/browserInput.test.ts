// @vitest-environment jsdom
import type { TouchTap } from './browserInputEvents'
import type { BrowserInputBatch } from './browserInputQueue'
import type { BrowserInputEvent } from '~/generated/proto/leapmux/v1/browser_pb'
import { Code } from '@connectrpc/connect'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { BrowserKeyAction, BrowserMouseAction, BrowserMouseButton } from '~/generated/proto/leapmux/v1/browser_pb'
import { ChannelError } from '~/lib/channelError'
import { deferred, flush } from '~/test-support/async'
import {
  attachTextInput,
  CDP_MODIFIER,
  clickInputs,
  compositionInput,
  createClickCounter,
  createTouchGestures,
  insertTextInput,
  keyInput,
  modifiersOf,
  mouseButtonOf,
  mouseInput,
  pickerPointerLeaveInput,
  wheelDelta,
  wheelInput,
} from './browserInputEvents'
import { createBrowserInputQueue } from './browserInputQueue'

const NO_KEYS = {
  altKey: false,
  ctrlKey: false,
  metaKey: false,
  shiftKey: false,
}

function move(x: number, y = 0): BrowserInputEvent {
  return mouseInput(BrowserMouseAction.MOVE, { x, y }, { ...NO_KEYS, button: 0, buttons: 0 }, 0)
}

function press(x: number): BrowserInputEvent {
  return mouseInput(BrowserMouseAction.DOWN, { x, y: 0 }, { ...NO_KEYS, button: 0, buttons: 1 }, 1)
}

/** A short name for each event, so an order reads at a glance. */
function describeEvent(event: BrowserInputEvent): string {
  switch (event.event.case) {
    case 'mouse':
      return `${BrowserMouseAction[event.event.value.action]}@${event.event.value.x}`
    case 'wheel':
      return `WHEEL ${event.event.value.deltaX},${event.event.value.deltaY}`
    case 'key':
      return `${BrowserKeyAction[event.event.value.action]} ${event.event.value.key}`
    case 'composition':
      return `COMPOSE ${event.event.value.text}`
    case 'insertText':
      return `INSERT ${event.event.value}`
    case 'pickerPointerLeave':
      return `LEAVE ${event.event.value}`
    default:
      return 'NONE'
  }
}

/** A queue whose frames and sends the test runs by hand. */
function setupQueue(ids: string[] = ['viewer-1', 'viewer-2', 'viewer-3'], isStreamOpen?: () => boolean) {
  const frames: Array<() => void> = []
  const sends: Array<{ batch: BrowserInputBatch, result: ReturnType<typeof deferred<void>> }> = []
  const send = vi.fn((batch: BrowserInputBatch) => {
    const result = deferred<void>()
    sends.push({ batch, result })
    return result.promise
  })
  let next = 0
  const queue = createBrowserInputQueue(send, {
    ...(isStreamOpen && { isStreamOpen }),
    scheduleFrame: (cb) => {
      frames.push(cb)
      return () => {
        const index = frames.indexOf(cb)
        if (index >= 0)
          frames.splice(index, 1)
      }
    },
    newViewerId: () => ids[next++] ?? `viewer-${next}`,
  })
  const runFrame = () => {
    const due = frames.splice(0)
    for (const cb of due)
      cb()
  }
  const sentAt = (index: number) => {
    const found = sends[index]
    if (!found)
      throw new Error(`expected a send at index ${index}`)
    return found
  }
  return { queue, send, sends, runFrame, sentAt }
}

describe('createBrowserInputQueue', () => {
  it('keeps a picker departure between pointer moves in the same batch', () => {
    const { queue, runFrame, sentAt } = setupQueue()
    queue.push(move(10))
    queue.push(pickerPointerLeaveInput('activation-1'))
    queue.push(move(20))
    queue.push(move(30))
    runFrame()
    expect(sentAt(0).batch.events.map(describeEvent)).toEqual(['MOVE@10', 'LEAVE activation-1', 'MOVE@30'])
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  // The stream of the page runs on the media channel, and input on the control channel. The control
  // channel can fail alone, and then no reconnect of the stream follows.
  it('sends a failed batch again while the stream stays open, and then the events after it', async () => {
    const { queue, runFrame, sentAt, send } = setupQueue(undefined, () => true)
    queue.push(press(1))
    runFrame()
    sentAt(0).result.reject(new ChannelError('transport', 'channel disconnected'))
    await flush()
    expect(send).toHaveBeenCalledTimes(2)
    expect(sentAt(1).batch).toMatchObject({ viewerId: 'viewer-1', seq: 1n })

    // A second failure in a row waits for the next event of the user, so a broken channel gets no endless retry.
    sentAt(1).result.reject(new ChannelError('transport', 'channel disconnected'))
    await flush()
    expect(send).toHaveBeenCalledTimes(2)
    queue.push(press(2))
    runFrame()
    expect(send).toHaveBeenCalledTimes(3)
    expect(sentAt(2).batch).toMatchObject({ viewerId: 'viewer-1', seq: 1n })
    sentAt(2).result.resolve()
    await flush()
    expect(sentAt(3).batch.seq).toBe(2n)
    expect(sentAt(3).batch.events.map(describeEvent)).toEqual(['DOWN@2'])
  })

  it('keeps a failed batch for the reconnect while the stream is down', async () => {
    let open = false
    const { queue, runFrame, sentAt, send } = setupQueue(undefined, () => open)
    queue.push(press(1))
    runFrame()
    sentAt(0).result.reject(new ChannelError('transport', 'channel disconnected'))
    await flush()
    queue.push(press(2))
    runFrame()
    expect(send).toHaveBeenCalledOnce()
    open = true
    queue.streamReconnected()
    expect(sentAt(1).batch.seq).toBe(1n)
  })

  it('merges ten pointer moves in one frame into the newest one', () => {
    const { queue, runFrame, sentAt } = setupQueue()
    for (let x = 1; x <= 10; x++)
      queue.push(move(x))
    runFrame()
    expect(sentAt(0).batch.events.map(describeEvent)).toEqual(['MOVE@10'])
  })

  it('keeps a press between two moves, and both moves', () => {
    const { queue, runFrame, sentAt } = setupQueue()
    queue.push(move(1))
    queue.push(move(2))
    queue.push(press(2))
    queue.push(move(3))
    queue.push(move(4))
    runFrame()
    expect(sentAt(0).batch.events.map(describeEvent)).toEqual(['MOVE@2', 'DOWN@2', 'MOVE@4'])
  })

  it('keeps ordinary wheels, keys, compositions and text separate', () => {
    const { queue, runFrame, sentAt } = setupQueue()
    const key = {
      ...NO_KEYS,
      key: 'a',
      code: 'KeyA',
      location: 0,
      repeat: false,
    }
    queue.push(wheelInput({ x: 1, y: 1 }, { x: 0, y: 10 }, 0))
    queue.push(wheelInput({ x: 1, y: 1 }, { x: 0, y: 10 }, 0))
    queue.push(keyInput(BrowserKeyAction.DOWN, key))
    queue.push(keyInput(BrowserKeyAction.DOWN, key))
    queue.push(compositionInput('ㅎ'))
    queue.push(compositionInput('하'))
    queue.push(insertTextInput('x'))
    queue.push(insertTextInput('x'))
    runFrame()
    expect(sentAt(0).batch.events.map(describeEvent)).toEqual([
      'WHEEL 0,10',
      'WHEEL 0,10',
      'DOWN a',
      'DOWN a',
      'COMPOSE ㅎ',
      'COMPOSE 하',
      'INSERT x',
      'INSERT x',
    ])
  })

  // Only a move right after a move merges: a move after a wheel keeps both.
  it('keeps a move that follows another kind of event', () => {
    const { queue, runFrame, sentAt } = setupQueue()
    queue.push(move(1))
    queue.push(wheelInput({ x: 1, y: 0 }, { x: 0, y: 5 }, 0))
    queue.push(move(2))
    runFrame()
    expect(sentAt(0).batch.events.map(describeEvent)).toEqual(['MOVE@1', 'WHEEL 0,5', 'MOVE@2'])
  })

  it('sends nothing before the frame, and one batch at it', () => {
    const { queue, send, runFrame } = setupQueue()
    queue.push(move(1))
    queue.push(press(1))
    expect(send).not.toHaveBeenCalled()
    runFrame()
    expect(send).toHaveBeenCalledOnce()
  })

  it('numbers batches from 1 under one viewer id', async () => {
    const { queue, runFrame, sentAt } = setupQueue()
    queue.push(press(1))
    runFrame()
    expect(sentAt(0).batch).toMatchObject({ viewerId: 'viewer-1', seq: 1n })
    sentAt(0).result.resolve()
    await flush()
    queue.push(press(2))
    runFrame()
    expect(sentAt(1).batch).toMatchObject({ viewerId: 'viewer-1', seq: 2n })
  })

  it('holds a second batch until the first one lands', async () => {
    const { queue, sends, runFrame, sentAt } = setupQueue()
    queue.push(press(1))
    runFrame()
    queue.push(press(2))
    queue.push(press(3))
    runFrame()
    expect(sends).toHaveLength(1)

    sentAt(0).result.resolve()
    await flush()
    expect(sends).toHaveLength(2)
    expect(sentAt(1).batch.seq).toBe(2n)
    expect(sentAt(1).batch.events.map(describeEvent)).toEqual(['DOWN@2', 'DOWN@3'])
  })

  it('combines sustained wheel input while waiting for the previous batch', async () => {
    const { queue, runFrame, sends, sentAt } = setupQueue()
    queue.push(wheelInput({ x: 32, y: 40 }, { x: 0, y: 2 }, 0))
    runFrame()
    for (let index = 0; index < 524; index++)
      queue.push(wheelInput({ x: 32, y: 40 }, { x: 1, y: 2 }, 0))

    expect(sends).toHaveLength(1)
    expect(sentAt(0).batch.events.map(describeEvent)).toEqual(['WHEEL 0,2'])
    sentAt(0).result.resolve()
    await flush()

    expect(sentAt(1).batch.events).toHaveLength(1)
    expect(sentAt(1).batch.events[0]?.event.value).toMatchObject({
      x: 32,
      y: 40,
      deltaX: 524,
      deltaY: 1048,
      modifiers: 0,
    })
  })

  it('preserves wheel target, modifier and direction changes and discrete input', async () => {
    const { queue, runFrame, sentAt } = setupQueue()
    const scroll = (x: number, delta: number, modifiers = 0) => {
      queue.push(wheelInput({ x, y: 5 }, { x: 0, y: delta }, modifiers))
    }
    queue.push(press(1))
    runFrame()

    scroll(1, 10)
    scroll(1, 20)
    scroll(2, 40)
    scroll(2, -80)
    scroll(2, -160, CDP_MODIFIER.ctrl)
    queue.push(press(2))
    scroll(2, -320, CDP_MODIFIER.ctrl)
    queue.push(insertTextInput('keep'))

    sentAt(0).result.resolve()
    await flush()
    expect(sentAt(1).batch.events.map(describeEvent)).toEqual([
      'WHEEL 0,30',
      'WHEEL 0,40',
      'WHEEL 0,-80',
      'WHEEL 0,-160',
      'DOWN@2',
      'WHEEL 0,-320',
      'INSERT keep',
    ])
  })

  it('keeps wheel deltas separate when their sum would overflow', async () => {
    const { queue, runFrame, sentAt } = setupQueue()
    queue.push(press(1))
    runFrame()

    for (let index = 0; index < 2; index++)
      queue.push(wheelInput({ x: 1, y: 1 }, { x: 0, y: Number.MAX_VALUE }, 0))
    sentAt(0).result.resolve()
    await flush()

    expect(sentAt(1).batch.events.map(describeEvent)).toEqual([
      'WHEEL 0,1.7976931348623157e+308',
      'WHEEL 0,1.7976931348623157e+308',
    ])
  })

  it('sends a failed batch once more, with the same seq, when the stream reconnects', async () => {
    const { queue, sends, runFrame, sentAt } = setupQueue()
    queue.push(press(1))
    runFrame()
    sentAt(0).result.reject(new ChannelError('transport', 'The channel closed.'))
    await flush()
    expect(sends).toHaveLength(1)

    queue.streamReconnected()
    expect(sends).toHaveLength(2)
    expect(sentAt(1).batch).toEqual(sentAt(0).batch)

    // One resend per reconnect: a second failure waits for the next one.
    sentAt(1).result.reject(new ChannelError('transport', 'The channel closed.'))
    await flush()
    expect(sends).toHaveLength(2)
  })

  it('never sends a failed batch again on a timer', async () => {
    vi.useFakeTimers()
    const { queue, sends, runFrame, sentAt } = setupQueue()
    queue.push(press(1))
    runFrame()
    sentAt(0).result.reject(new ChannelError('transport', 'The channel closed.'))
    await vi.advanceTimersByTimeAsync(60_000)
    expect(sends).toHaveLength(1)
  })

  // A reconnect that lands while the batch is still on its way already
  // happened by the time the batch fails, so no later reconnect would come.
  it('sends a failed batch again at once when the stream reconnected while it was on its way', async () => {
    const { queue, sends, runFrame, sentAt } = setupQueue()
    queue.push(press(1))
    runFrame()
    queue.streamReconnected()
    sentAt(0).result.reject(new ChannelError('transport', 'The channel closed.'))
    await flush()
    expect(sends).toHaveLength(2)
    expect(sentAt(1).batch.seq).toBe(1n)
  })

  it('ignores a reconnect when no batch failed', async () => {
    const { queue, sends, runFrame, sentAt } = setupQueue()
    queue.push(press(1))
    runFrame()
    sentAt(0).result.resolve()
    await flush()
    queue.streamReconnected()
    expect(sends).toHaveLength(1)
  })

  it('holds new input behind a failed batch, then sends it after the resend lands', async () => {
    const { queue, sends, runFrame, sentAt } = setupQueue()
    queue.push(press(1))
    runFrame()
    sentAt(0).result.reject(new ChannelError('transport', 'The channel closed.'))
    await flush()
    queue.push(press(2))
    runFrame()
    expect(sends).toHaveLength(1)

    queue.streamReconnected()
    sentAt(1).result.resolve()
    await flush()
    expect(sends).toHaveLength(3)
    expect(sentAt(2).batch).toMatchObject({ seq: 2n })
    expect(sentAt(2).batch.events.map(describeEvent)).toEqual(['DOWN@2'])
  })

  // The Worker refused the batch ("take control first"), so it was not
  // applied, and the refused seq never arrives: the next batch starts a new
  // sequence rather than wait 2 s on the Worker for it.
  it('drops a refused batch and starts a new sequence under a new viewer id', async () => {
    const { queue, sends, runFrame, sentAt } = setupQueue()
    queue.push(press(1))
    runFrame()
    queue.push(press(2))
    sentAt(0).result.reject(new ChannelError('rpc', 'take control first', { code: Code.FailedPrecondition }))
    await flush()
    expect(sends).toHaveLength(2)
    expect(sentAt(1).batch).toMatchObject({ viewerId: 'viewer-2', seq: 1n })
    expect(sentAt(1).batch.events.map(describeEvent)).toEqual(['DOWN@2'])

    queue.streamReconnected()
    expect(sends, 'a refused batch is never sent again').toHaveLength(2)
  })

  // `callWorker` already retried an Unavailable answer; it is a failure of
  // the way there, not a refusal.
  it('treats an Unavailable answer as a failure to resend, not as a refusal', async () => {
    const { queue, sends, runFrame, sentAt } = setupQueue()
    queue.push(press(1))
    runFrame()
    sentAt(0).result.reject(new ChannelError('rpc', 'busy', { code: Code.Unavailable }))
    await flush()
    queue.streamReconnected()
    expect(sends).toHaveLength(2)
    expect(sentAt(1).batch).toMatchObject({ viewerId: 'viewer-1', seq: 1n })
  })

  // Only the Worker's own answer refuses a batch. Any other failure happened
  // on the way, and the batch may still apply when it arrives.
  for (const [label, error] of [
    [
      'an Error that is not a ChannelError',
      new Error('network down'),
    ],
    [
      'a stream error with a code of its own',
      new ChannelError('stream', 'stream failed', { code: Code.FailedPrecondition }),
    ],
    [
      'a client error',
      new ChannelError('client', 'The channel is not open.'),
    ],
  ] as const) {
    it(`treats ${label} as a failure to resend, not as a refusal`, async () => {
      const { queue, sends, runFrame, sentAt } = setupQueue()
      queue.push(press(1))
      runFrame()
      sentAt(0).result.reject(error)
      await flush()
      queue.streamReconnected()
      expect(sends).toHaveLength(2)
      expect(sentAt(1).batch).toMatchObject({ viewerId: 'viewer-1', seq: 1n })
    })
  }

  it('starts the next input under the new viewer id when a refused batch left nothing to send', async () => {
    const { queue, sends, runFrame, sentAt } = setupQueue()
    queue.push(press(1))
    runFrame()
    sentAt(0).result.reject(new ChannelError('rpc', 'take control first', { code: Code.FailedPrecondition }))
    await flush()
    expect(sends).toHaveLength(1)

    queue.push(press(2))
    runFrame()
    expect(sentAt(1).batch).toMatchObject({ viewerId: 'viewer-2', seq: 1n })
  })

  it('sends a batch that a reconnect resent, then the next batch with the next seq', async () => {
    const { queue, sends, runFrame, sentAt } = setupQueue()
    queue.push(press(1))
    runFrame()
    sentAt(0).result.reject(new ChannelError('transport', 'The channel closed.'))
    await flush()
    queue.streamReconnected()
    // A second reconnect while the resend is on its way sends nothing more.
    queue.streamReconnected()
    expect(sends).toHaveLength(2)
    sentAt(1).result.resolve()
    await flush()
    queue.push(press(2))
    runFrame()
    expect(sentAt(2).batch).toMatchObject({ viewerId: 'viewer-1', seq: 2n })
  })

  it('ignores the failure of a batch that it sent before dispose', async () => {
    const { queue, sends, runFrame, sentAt } = setupQueue()
    queue.push(press(1))
    runFrame()
    queue.dispose()
    sentAt(0).result.reject(new ChannelError('transport', 'The channel closed.'))
    await flush()
    queue.streamReconnected()
    expect(sends).toHaveLength(1)
  })

  it('takes no event after dispose, nor schedules a frame for one', () => {
    const scheduleFrame = vi.fn(() => () => {})
    const send = vi.fn(async () => {})
    const queue = createBrowserInputQueue(send, {
      scheduleFrame,
      newViewerId: () => 'v',
    })
    queue.dispose()
    queue.push(press(1))
    expect(scheduleFrame).not.toHaveBeenCalled()
    expect(send).not.toHaveBeenCalled()
  })

  // Without options, the queue flushes in the browser's animation frame and
  // identifies its viewer with a fresh UUID.
  it('flushes in the next animation frame under a random viewer id by default', () => {
    const frames: FrameRequestCallback[] = []
    let handles = 0
    vi.stubGlobal('requestAnimationFrame', vi.fn((cb: FrameRequestCallback) => {
      frames.push(cb)
      return ++handles
    }))
    const cancelAnimationFrame = vi.fn()
    vi.stubGlobal('cancelAnimationFrame', cancelAnimationFrame)
    try {
      const send = vi.fn(async (_batch: BrowserInputBatch) => {})
      const queue = createBrowserInputQueue(send)
      const second = createBrowserInputQueue(send)

      queue.push(press(1))
      expect(send).not.toHaveBeenCalled()
      frames.shift()!(0)
      expect(send).toHaveBeenCalledOnce()
      const firstViewerId = send.mock.calls[0]![0].viewerId
      expect(firstViewerId).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/)
      expect(send.mock.calls[0]![0].seq).toBe(1n)

      second.push(press(2))
      frames.shift()!(0)
      expect(send.mock.calls[1]![0].viewerId).not.toBe(firstViewerId)

      const disposed = createBrowserInputQueue(send)
      disposed.push(press(3))
      disposed.dispose()
      expect(cancelAnimationFrame).toHaveBeenCalledExactlyOnceWith(3)
    }
    finally {
      vi.unstubAllGlobals()
    }
  })

  it('mints a viewer id in non-secure contexts where crypto.randomUUID is absent', () => {
    const originalCrypto = globalThis.crypto
    vi.stubGlobal('crypto', {
      getRandomValues: originalCrypto.getRandomValues.bind(originalCrypto),
    })
    try {
      const send = vi.fn(async (_batch: BrowserInputBatch) => {})
      const queue = createBrowserInputQueue(send, {
        scheduleFrame: (flushNow) => {
          flushNow()
          return () => {}
        },
      })
      queue.push(press(1))
      expect(send).toHaveBeenCalledOnce()
      expect(send.mock.calls[0]![0].viewerId).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/)
    }
    finally {
      vi.unstubAllGlobals()
    }
  })

  it('sends nothing after dispose', async () => {
    const { queue, sends, runFrame, sentAt } = setupQueue()
    queue.push(press(1))
    runFrame()
    queue.push(press(2))
    queue.dispose()
    sentAt(0).result.resolve()
    await flush()
    queue.push(press(3))
    runFrame()
    queue.streamReconnected()
    expect(sends).toHaveLength(1)
  })

  it('cancels a scheduled flush on dispose', () => {
    const { queue, send, runFrame } = setupQueue()
    queue.push(press(1))
    queue.dispose()
    runFrame()
    expect(send).not.toHaveBeenCalled()
  })

  it('treats a sender that throws as a failed send', async () => {
    const send = vi.fn((_batch: BrowserInputBatch): Promise<unknown> => {
      throw new ChannelError('client', 'The channel is not open.')
    })
    const queue = createBrowserInputQueue(send, {
      scheduleFrame: (cb) => {
        cb()
        return () => {}
      },
      newViewerId: () => 'v',
    })
    expect(() => queue.push(press(1))).not.toThrow()
    await flush()
    send.mockImplementation(async () => {})
    queue.streamReconnected()
    expect(send).toHaveBeenCalledTimes(2)
    expect(send.mock.calls[1]?.[0].seq).toBe(1n)
  })

  // Some tests stub the frame as synchronous; the queue must keep flushing.
  it('keeps flushing with a scheduler that runs the flush at once', async () => {
    const sent: BrowserInputBatch[] = []
    const queue = createBrowserInputQueue(async (batch) => {
      sent.push(batch)
    }, {
      scheduleFrame: (cb) => {
        cb()
        return () => {}
      },
      newViewerId: () => 'v',
    })
    queue.push(press(1))
    await flush()
    queue.push(press(2))
    await flush()
    expect(sent.map(batch => batch.seq)).toEqual([1n, 2n])
  })
})

describe('modifiersOf', () => {
  it('maps each modifier to its CDP bit', () => {
    expect(modifiersOf(NO_KEYS)).toBe(0)
    expect(modifiersOf({ ...NO_KEYS, altKey: true })).toBe(CDP_MODIFIER.alt)
    expect(modifiersOf({ ...NO_KEYS, ctrlKey: true })).toBe(CDP_MODIFIER.ctrl)
    expect(modifiersOf({ ...NO_KEYS, metaKey: true })).toBe(CDP_MODIFIER.meta)
    expect(modifiersOf({ ...NO_KEYS, shiftKey: true })).toBe(CDP_MODIFIER.shift)
    expect(modifiersOf({
      altKey: true,
      ctrlKey: true,
      metaKey: true,
      shiftKey: true,
    })).toBe(15)
  })
})

describe('mouseInput', () => {
  it('maps the DOM buttons, and back and forward to none', () => {
    expect(mouseButtonOf(0)).toBe(BrowserMouseButton.LEFT)
    expect(mouseButtonOf(1)).toBe(BrowserMouseButton.MIDDLE)
    expect(mouseButtonOf(2)).toBe(BrowserMouseButton.RIGHT)
    expect(mouseButtonOf(3)).toBe(BrowserMouseButton.NONE)
    expect(mouseButtonOf(4)).toBe(BrowserMouseButton.NONE)
    // A pointer event with no button change states -1.
    expect(mouseButtonOf(-1)).toBe(BrowserMouseButton.NONE)
  })

  it('names the pressed button of a press, the held buttons, the click count and the modifiers', () => {
    const event = mouseInput(BrowserMouseAction.DOWN, { x: 10, y: 20 }, {
      ...NO_KEYS,
      shiftKey: true,
      button: 2,
      buttons: 2,
    }, 2)
    expect(event.event).toMatchObject({
      case: 'mouse',
      value: {
        action: BrowserMouseAction.DOWN,
        x: 10,
        y: 20,
        button: BrowserMouseButton.RIGHT,
        buttons: 2,
        clickCount: 2,
        modifiers: CDP_MODIFIER.shift,
      },
    })
  })

  it('names no button and no click for a move, but keeps the held buttons of a drag', () => {
    const event = mouseInput(BrowserMouseAction.MOVE, { x: 1, y: 2 }, { ...NO_KEYS, button: 0, buttons: 1 }, 3)
    expect(event.event).toMatchObject({
      case: 'mouse',
      value: { button: BrowserMouseButton.NONE, buttons: 1, clickCount: 0 },
    })
  })
})

describe('createClickCounter', () => {
  it('takes the platform\'s count when the event states one', () => {
    const count = createClickCounter()
    expect(count({
      button: 0,
      detail: 2,
      timeStamp: 0,
      clientX: 0,
      clientY: 0,
    })).toBe(2)
  })

  it('counts close presses of one button when the event states no count', () => {
    const count = createClickCounter()
    expect(count({
      button: 0,
      detail: 0,
      timeStamp: 0,
      clientX: 10,
      clientY: 10,
    })).toBe(1)
    expect(count({
      button: 0,
      detail: 0,
      timeStamp: 200,
      clientX: 12,
      clientY: 11,
    })).toBe(2)
    expect(count({
      button: 0,
      detail: 0,
      timeStamp: 400,
      clientX: 12,
      clientY: 11,
    })).toBe(3)
  })

  it('starts over after a pause, a move, or another button', () => {
    const count = createClickCounter()
    count({
      button: 0,
      detail: 0,
      timeStamp: 0,
      clientX: 0,
      clientY: 0,
    })
    expect(count({
      button: 0,
      detail: 0,
      timeStamp: 900,
      clientX: 0,
      clientY: 0,
    })).toBe(1)
    expect(count({
      button: 0,
      detail: 0,
      timeStamp: 1000,
      clientX: 50,
      clientY: 0,
    })).toBe(1)
    expect(count({
      button: 2,
      detail: 0,
      timeStamp: 1100,
      clientX: 50,
      clientY: 0,
    })).toBe(1)
  })

  const at = (timeStamp: number, clientX = 0, detail = 0) => ({
    button: 0,
    detail,
    timeStamp,
    clientX,
    clientY: 0,
  })

  it('counts a press exactly 500 ms after the last one, and not one 501 ms after', () => {
    const count = createClickCounter()
    count(at(0))
    expect(count(at(500))).toBe(2)
    expect(count(at(1001))).toBe(1)
  })

  it('counts a press exactly 4 px from the last one, and not one 5 px away', () => {
    const count = createClickCounter()
    count(at(0, 10))
    expect(count(at(100, 14))).toBe(2)
    expect(count(at(200, 19))).toBe(1)
    expect(count(at(300, 15))).toBe(2)
  })

  // The platform's count wins, and the next press with no count goes on from it.
  it('counts on from the platform\'s count', () => {
    const count = createClickCounter()
    expect(count(at(0, 0, 1))).toBe(1)
    expect(count(at(100, 0, 0))).toBe(2)
    expect(count(at(200, 0, 5))).toBe(5)
    expect(count(at(300, 0, 0))).toBe(6)
  })
})

describe('keyInput', () => {
  it('carries the key, its code, its location, its repeat and the modifiers', () => {
    const event = keyInput(BrowserKeyAction.DOWN, {
      ...NO_KEYS,
      ctrlKey: true,
      altKey: true,
      key: 'Shift',
      code: 'ShiftRight',
      location: 2,
      repeat: true,
    })
    expect(event.event).toEqual({
      case: 'key',
      value: expect.objectContaining({
        action: BrowserKeyAction.DOWN,
        key: 'Shift',
        code: 'ShiftRight',
        location: 2,
        repeat: true,
        modifiers: CDP_MODIFIER.ctrl | CDP_MODIFIER.alt,
      }),
    })
  })
})

describe('compositionInput', () => {
  it('puts the caret at the end of the composed text', () => {
    expect(compositionInput('한글').event).toEqual({
      case: 'composition',
      value: expect.objectContaining({ text: '한글', selectionStart: 2, selectionEnd: 2 }),
    })
  })

  it('puts the caret at 0 for an empty composition', () => {
    expect(compositionInput('').event).toEqual({
      case: 'composition',
      value: expect.objectContaining({ text: '', selectionStart: 0, selectionEnd: 0 }),
    })
  })
})

describe('wheelInput', () => {
  it('carries the point, the delta and the modifiers', () => {
    expect(wheelInput({ x: 3, y: 4 }, { x: -5, y: 6 }, CDP_MODIFIER.shift).event).toEqual({
      case: 'wheel',
      value: expect.objectContaining({
        x: 3,
        y: 4,
        deltaX: -5,
        deltaY: 6,
        modifiers: CDP_MODIFIER.shift,
      }),
    })
  })
})

describe('wheelDelta', () => {
  it('scales a pixel delta to page px', () => {
    expect(wheelDelta({ deltaX: 10, deltaY: -20, deltaMode: 0 }, 2, 800)).toEqual({ x: 20, y: -40 })
  })

  it('turns a line delta into 40 px per line', () => {
    expect(wheelDelta({ deltaX: 0, deltaY: 3, deltaMode: 1 }, 2, 800)).toEqual({ x: 0, y: 120 })
  })

  it('turns a page delta into the page height', () => {
    expect(wheelDelta({ deltaX: 0, deltaY: 1, deltaMode: 2 }, 2, 800)).toEqual({ x: 0, y: 800 })
  })

  it('turns a sideways line and page delta by the same unit as a vertical one', () => {
    expect(wheelDelta({ deltaX: -2, deltaY: 0, deltaMode: 1 }, 2, 800)).toEqual({ x: -80, y: 0 })
    expect(wheelDelta({ deltaX: 1, deltaY: -1, deltaMode: 2 }, 2, 800)).toEqual({ x: 800, y: -800 })
  })

  it('reads a delta mode that it does not know as pixels', () => {
    expect(wheelDelta({ deltaX: 3, deltaY: 4, deltaMode: 7 }, 2, 800)).toEqual({ x: 6, y: 8 })
  })
})

describe('clickInputs', () => {
  it('clicks the left button once at the point, with no modifier', () => {
    const events = clickInputs({ x: 12, y: 34 })
    expect(events.map(describeEvent)).toEqual(['MOVE@12', 'DOWN@12', 'UP@12'])
    expect(events.map(event => event.event.value)).toMatchObject([
      {
        y: 34,
        button: BrowserMouseButton.NONE,
        buttons: 0,
        clickCount: 0,
        modifiers: 0,
      },
      {
        y: 34,
        button: BrowserMouseButton.LEFT,
        buttons: 1,
        clickCount: 1,
        modifiers: 0,
      },
      {
        y: 34,
        button: BrowserMouseButton.LEFT,
        buttons: 0,
        clickCount: 1,
        modifiers: 0,
      },
    ])
  })
})

describe('createTouchGestures', () => {
  function setupTouch(scale = 1, onTap?: (tap: TouchTap) => boolean) {
    const pushed: BrowserInputEvent[] = []
    const gestures = createTouchGestures({
      push: event => pushed.push(event),
      // The pane's left half is the letterbox in this setup.
      toPage: point => point.x < 100
        ? null
        : { x: (point.x - 100) * scale, y: point.y * scale },
      pagePxPerPanePx: () => scale,
      ...(onTap
        ? { onTap }
        : {}),
    })
    return { gestures, pushed }
  }

  it('turns a tap into a move, a press and a release at the finger', () => {
    const { gestures, pushed } = setupTouch()
    gestures.down({ pointerId: 1, x: 150, y: 40 })
    gestures.move({ pointerId: 1, x: 152, y: 41 })
    gestures.up({ pointerId: 1, x: 152, y: 41 })
    expect(pushed.map(describeEvent)).toEqual(['MOVE@52', 'DOWN@52', 'UP@52'])
    expect(pushed[1]?.event).toMatchObject({
      case: 'mouse',
      value: { button: BrowserMouseButton.LEFT, buttons: 1, clickCount: 1 },
    })
    expect(pushed[2]?.event).toMatchObject({
      case: 'mouse',
      value: { button: BrowserMouseButton.LEFT, buttons: 0, clickCount: 1 },
    })
  })

  it('turns a one-finger swipe into wheel events that follow the finger', () => {
    const { gestures, pushed } = setupTouch(2)
    gestures.down({ pointerId: 1, x: 150, y: 300 })
    gestures.move({ pointerId: 1, x: 150, y: 280 })
    gestures.move({ pointerId: 1, x: 150, y: 250 })
    gestures.up({ pointerId: 1, x: 150, y: 250 })
    // The finger moved up 20, then 30 pane px: the page scrolls down by twice that.
    expect(pushed.map(describeEvent)).toEqual(['WHEEL 0,40', 'WHEEL 0,60'])
    expect(pushed[0]?.event).toMatchObject({
      case: 'wheel',
      value: { x: 100, y: 600 },
    })
  })

  it('sends nothing for a tap in the letterbox', () => {
    const { gestures, pushed } = setupTouch()
    gestures.down({ pointerId: 1, x: 50, y: 40 })
    gestures.up({ pointerId: 1, x: 50, y: 40 })
    expect(pushed).toEqual([])
  })

  it('ends the gesture when a second finger lands', () => {
    const { gestures, pushed } = setupTouch()
    gestures.down({ pointerId: 1, x: 150, y: 40 })
    gestures.down({ pointerId: 2, x: 200, y: 40 })
    gestures.up({ pointerId: 2, x: 200, y: 40 })
    gestures.up({ pointerId: 1, x: 150, y: 40 })
    expect(pushed).toEqual([])
  })

  it('sends nothing after a cancel', () => {
    const { gestures, pushed } = setupTouch()
    gestures.down({ pointerId: 1, x: 150, y: 40 })
    gestures.cancel({ pointerId: 1, x: 150, y: 40 })
    gestures.up({ pointerId: 1, x: 150, y: 40 })
    expect(pushed).toEqual([])
  })

  it('hands a tap to onTap, and sends nothing when onTap takes it', () => {
    const taps: TouchTap[] = []
    const { gestures, pushed } = setupTouch(2, (tap) => {
      taps.push(tap)
      return true
    })
    gestures.down({ pointerId: 1, x: 150, y: 40 })
    gestures.up({ pointerId: 1, x: 152, y: 41 })
    expect(taps).toEqual([
      {
        page: { x: 104, y: 82 },
        pane: { x: 152, y: 41 },
      },
    ])
    expect(pushed).toEqual([])
  })

  it('clicks a tap that onTap leaves', () => {
    const onTap = vi.fn(() => false)
    const { gestures, pushed } = setupTouch(1, onTap)
    gestures.down({ pointerId: 1, x: 150, y: 40 })
    gestures.up({ pointerId: 1, x: 150, y: 40 })
    expect(onTap).toHaveBeenCalledOnce()
    expect(pushed.map(describeEvent)).toEqual(['MOVE@50', 'DOWN@50', 'UP@50'])
  })

  it('hands onTap the point where the finger went down when it lifts in the letterbox', () => {
    const taps: TouchTap[] = []
    const { gestures } = setupTouch(1, (tap) => {
      taps.push(tap)
      return true
    })
    gestures.down({ pointerId: 1, x: 104, y: 40 })
    gestures.up({ pointerId: 1, x: 99, y: 40 })
    expect(taps).toEqual([
      {
        page: { x: 4, y: 40 },
        pane: { x: 104, y: 40 },
      },
    ])
  })

  it('hands no swipe to onTap', () => {
    const onTap = vi.fn(() => true)
    const { gestures, pushed } = setupTouch(1, onTap)
    gestures.down({ pointerId: 1, x: 150, y: 300 })
    gestures.move({ pointerId: 1, x: 150, y: 250 })
    gestures.up({ pointerId: 1, x: 150, y: 250 })
    expect(onTap).not.toHaveBeenCalled()
    expect(pushed.map(describeEvent)).toEqual(['WHEEL 0,50'])
  })

  it('keeps a finger that moves 8 px a tap, and turns one that moves 9 px into a swipe', () => {
    const { gestures, pushed } = setupTouch()
    gestures.down({ pointerId: 1, x: 150, y: 40 })
    gestures.move({ pointerId: 1, x: 158, y: 40 })
    gestures.up({ pointerId: 1, x: 158, y: 40 })
    expect(pushed.map(describeEvent)).toEqual(['MOVE@58', 'DOWN@58', 'UP@58'])

    pushed.length = 0
    gestures.down({ pointerId: 1, x: 150, y: 40 })
    gestures.move({ pointerId: 1, x: 159, y: 40 })
    gestures.up({ pointerId: 1, x: 159, y: 40 })
    expect(pushed.map(describeEvent)).toEqual(['WHEEL -9,0'])
  })

  // Once a swipe, always a swipe: a finger that comes back to where it went
  // down scrolls back, and lifts with no click.
  it('keeps a swipe a swipe when the finger comes back to its start', () => {
    const { gestures, pushed } = setupTouch()
    gestures.down({ pointerId: 1, x: 150, y: 300 })
    gestures.move({ pointerId: 1, x: 150, y: 270 })
    gestures.move({ pointerId: 1, x: 150, y: 300 })
    gestures.move({ pointerId: 1, x: 150, y: 300 })
    gestures.up({ pointerId: 1, x: 150, y: 300 })
    expect(pushed.map(describeEvent)).toEqual(['WHEEL 0,30', 'WHEEL 0,-30'])
  })

  it('leaves the gesture to a move, a lift or a cancel of another pointer', () => {
    const { gestures, pushed } = setupTouch()
    gestures.down({ pointerId: 1, x: 150, y: 40 })
    gestures.move({ pointerId: 2, x: 300, y: 300 })
    gestures.up({ pointerId: 2, x: 300, y: 300 })
    gestures.cancel({ pointerId: 2, x: 300, y: 300 })
    expect(pushed).toEqual([])
    gestures.up({ pointerId: 1, x: 150, y: 40 })
    expect(pushed.map(describeEvent)).toEqual(['MOVE@50', 'DOWN@50', 'UP@50'])
  })

  // A finger that went down in the letterbox holds no gesture, so it does not
  // count as a first finger.
  it('starts a gesture for the next finger after one that went down in the letterbox', () => {
    const { gestures, pushed } = setupTouch()
    gestures.down({ pointerId: 1, x: 50, y: 40 })
    gestures.down({ pointerId: 2, x: 150, y: 40 })
    gestures.up({ pointerId: 2, x: 150, y: 40 })
    expect(pushed.map(describeEvent)).toEqual(['MOVE@50', 'DOWN@50', 'UP@50'])
  })

  it('starts a new gesture after one ends', () => {
    const { gestures, pushed } = setupTouch()
    gestures.down({ pointerId: 1, x: 150, y: 40 })
    gestures.up({ pointerId: 1, x: 150, y: 40 })
    gestures.down({ pointerId: 2, x: 160, y: 40 })
    gestures.up({ pointerId: 2, x: 160, y: 40 })
    expect(pushed.map(describeEvent)).toEqual([
      'MOVE@50',
      'DOWN@50',
      'UP@50',
      'MOVE@60',
      'DOWN@60',
      'UP@60',
    ])
  })

  // The letterbox-lift tap clicks where the finger went down when no picker
  // takes it.
  it('clicks where the finger went down when it lifts in the letterbox', () => {
    const { gestures, pushed } = setupTouch()
    gestures.down({ pointerId: 1, x: 104, y: 40 })
    gestures.up({ pointerId: 1, x: 99, y: 40 })
    expect(pushed.map(describeEvent)).toEqual(['MOVE@4', 'DOWN@4', 'UP@4'])
  })
})

describe('attachTextInput', () => {
  function setupText(mac = false) {
    const textarea = document.createElement('textarea')
    const viewport = document.createElement('div')
    viewport.appendChild(textarea)
    document.body.appendChild(viewport)
    const pushed: BrowserInputEvent[] = []
    const onCopy = vi.fn()
    const detach = attachTextInput(textarea, {
      viewport,
      push: event => pushed.push(event),
      onCopy,
      isMac: () => mac,
    })
    const key = (type: 'keydown' | 'keyup', init: KeyboardEventInit) => {
      const event = new KeyboardEvent(type, { bubbles: true, cancelable: true, ...init })
      textarea.dispatchEvent(event)
      return event
    }
    const typeInto = (value: string, inputType = 'insertText') => {
      textarea.value = value
      textarea.dispatchEvent(new InputEvent('input', { bubbles: true, inputType }))
    }
    return {
      textarea,
      pushed,
      onCopy,
      key,
      typeInto,
      cleanup: () => {
        detach()
        viewport.remove()
      },
    }
  }

  it('sends a key press and release, and keeps its default from the textarea', () => {
    const t = setupText()
    const down = t.key('keydown', { key: 'a', code: 'KeyA', shiftKey: true })
    t.key('keyup', { key: 'a', code: 'KeyA' })
    expect(down.defaultPrevented).toBe(true)
    expect(t.pushed.map(describeEvent)).toEqual(['DOWN a', 'UP a'])
    expect(t.pushed[0]?.event).toMatchObject({
      case: 'key',
      value: { code: 'KeyA', modifiers: CDP_MODIFIER.shift },
    })
    t.cleanup()
  })

  it('leaves a keystroke that an input method took to the input method', () => {
    const t = setupText()
    const down = t.key('keydown', { key: 'Process', code: 'KeyG', keyCode: 229 })
    t.key('keyup', { key: 'Process', code: 'KeyG', keyCode: 229 })
    expect(down.defaultPrevented).toBe(false)
    expect(t.pushed).toEqual([])
    t.cleanup()
  })

  it('sends a composition as the composed text, then the committed text', () => {
    const t = setupText()
    t.textarea.dispatchEvent(new CompositionEvent('compositionstart', { data: '' }))
    t.textarea.dispatchEvent(new CompositionEvent('compositionupdate', { data: 'ㅎ' }))
    t.textarea.dispatchEvent(new CompositionEvent('compositionupdate', { data: '한' }))
    // The textarea's own input events during the composition say nothing new.
    t.typeInto('한', 'insertCompositionText')
    t.textarea.dispatchEvent(new CompositionEvent('compositionend', { data: '한' }))
    expect(t.pushed.map(describeEvent)).toEqual(['COMPOSE ㅎ', 'COMPOSE 한', 'INSERT 한'])
    expect(t.textarea.value).toBe('')
    t.cleanup()
  })

  it('sends an empty composition when the commit is empty, which cancels it', () => {
    const t = setupText()
    t.textarea.dispatchEvent(new CompositionEvent('compositionstart', { data: '' }))
    t.textarea.dispatchEvent(new CompositionEvent('compositionupdate', { data: 'ㅎ' }))
    t.textarea.dispatchEvent(new CompositionEvent('compositionend', { data: '' }))
    expect(t.pushed.map(describeEvent)).toEqual(['COMPOSE ㅎ', 'COMPOSE '])
    t.cleanup()
  })

  // WKWebView refines a syllable by replacing the text it inserted, with no
  // composition events; terminalIme.ts records the trace.
  it('sends an input method\'s replacements as backspaces and the new text', () => {
    const t = setupText()
    t.typeInto('ㅇ')
    t.typeInto('아', 'insertReplacementText')
    t.typeInto('안', 'insertReplacementText')
    t.typeInto('안ㄴ')
    expect(t.pushed.map(describeEvent)).toEqual([
      'INSERT ㅇ',
      'DOWN Backspace',
      'UP Backspace',
      'INSERT 아',
      'DOWN Backspace',
      'UP Backspace',
      'INSERT 안',
      'INSERT ㄴ',
    ])
    t.cleanup()
  })

  it('sends a paste as text and keeps it out of the textarea', () => {
    const t = setupText()
    const paste = new Event('paste', { bubbles: true, cancelable: true }) as ClipboardEvent
    Object.defineProperty(paste, 'clipboardData', {
      value: {
        getData: (type: string) => type === 'text/plain'
          ? 'hello'
          : '',
      },
    })
    t.textarea.dispatchEvent(paste)
    expect(paste.defaultPrevented).toBe(true)
    expect(t.pushed.map(describeEvent)).toEqual(['INSERT hello'])
    t.cleanup()
  })

  it('withholds the paste chord, whose paste event carries the text', () => {
    const t = setupText()
    const down = t.key('keydown', { key: 'v', code: 'KeyV', ctrlKey: true })
    t.key('keyup', { key: 'v', code: 'KeyV', ctrlKey: true })
    expect(down.defaultPrevented, 'the paste event must still fire').toBe(false)
    expect(t.pushed).toEqual([])
    t.cleanup()
  })

  it('hands the copy chord to the pane and withholds it from the page', () => {
    const t = setupText(true)
    const down = t.key('keydown', { key: 'c', code: 'KeyC', metaKey: true })
    t.key('keyup', { key: 'c', code: 'KeyC', metaKey: true })
    expect(down.defaultPrevented).toBe(true)
    expect(t.onCopy).toHaveBeenCalledOnce()
    expect(t.pushed).toEqual([])
    t.cleanup()
  })

  // Ctrl is no command key on macOS: Ctrl+C there belongs to the page.
  it('sends Ctrl+C to the page on macOS', () => {
    const t = setupText(true)
    t.key('keydown', { key: 'c', code: 'KeyC', ctrlKey: true })
    expect(t.onCopy).not.toHaveBeenCalled()
    expect(t.pushed.map(describeEvent)).toEqual(['DOWN c'])
    t.cleanup()
  })

  it('stops listening once detached', () => {
    const t = setupText()
    t.cleanup()
    t.key('keydown', { key: 'a', code: 'KeyA' })
    expect(t.pushed).toEqual([])
  })

  // A dead key starts an accent that an `input` event later carries.
  it('leaves a dead key to the textarea', () => {
    const t = setupText()
    const down = t.key('keydown', { key: 'Dead', code: 'Quote' })
    t.key('keyup', { key: 'Dead', code: 'Quote' })
    expect(down.defaultPrevented).toBe(false)
    expect(t.pushed).toEqual([])
    t.cleanup()
  })

  it('leaves a key press that arrives during a composition to the input method', () => {
    const t = setupText()
    const down = t.key('keydown', { key: 'a', code: 'KeyA', isComposing: true })
    t.key('keyup', { key: 'a', code: 'KeyA', isComposing: true })
    expect(down.defaultPrevented).toBe(false)
    expect(t.pushed).toEqual([])
    t.cleanup()
  })

  it('hands Ctrl+C to the pane outside macOS, and sends Cmd+C there to the page', () => {
    const t = setupText(false)
    t.key('keydown', { key: 'c', code: 'KeyC', ctrlKey: true })
    t.key('keyup', { key: 'c', code: 'KeyC', ctrlKey: true })
    expect(t.onCopy).toHaveBeenCalledOnce()
    expect(t.pushed).toEqual([])

    t.key('keydown', { key: 'c', code: 'KeyC', metaKey: true })
    expect(t.onCopy).toHaveBeenCalledOnce()
    expect(t.pushed.map(describeEvent)).toEqual(['DOWN c'])
    t.cleanup()
  })

  // Caps Lock turns the key into a capital with no Shift held.
  it('hands the copy chord to the pane with Caps Lock on', () => {
    const t = setupText(false)
    t.key('keydown', { key: 'C', code: 'KeyC', ctrlKey: true })
    expect(t.onCopy).toHaveBeenCalledOnce()
    expect(t.pushed).toEqual([])
    t.cleanup()
  })

  // Ctrl+Shift+C opens the page's own developer tools in some apps; a chord
  // with another modifier is the page's.
  it('sends the copy and paste keys with Shift or Alt held to the page', () => {
    const t = setupText(false)
    t.key('keydown', {
      key: 'C',
      code: 'KeyC',
      ctrlKey: true,
      shiftKey: true,
    })
    t.key('keydown', {
      key: 'v',
      code: 'KeyV',
      ctrlKey: true,
      altKey: true,
    })
    expect(t.onCopy).not.toHaveBeenCalled()
    expect(t.pushed.map(describeEvent)).toEqual(['DOWN C', 'DOWN v'])
    t.cleanup()
  })

  it('withholds the release of a withheld chord once, and sends the next release of that key', () => {
    const t = setupText(false)
    t.key('keydown', { key: 'c', code: 'KeyC', ctrlKey: true })
    t.key('keyup', { key: 'c', code: 'KeyC', ctrlKey: true })
    t.key('keydown', { key: 'c', code: 'KeyC' })
    t.key('keyup', { key: 'c', code: 'KeyC' })
    expect(t.pushed.map(describeEvent)).toEqual(['DOWN c', 'UP c'])
    t.cleanup()
  })

  // A key press empties the textarea, so the text that an input method
  // inserts next is new text, not a replacement of the earlier one.
  it('starts the next input from an empty value after a key press', () => {
    const t = setupText()
    t.typeInto('ab')
    t.key('keydown', { key: 'Enter', code: 'Enter' })
    expect(t.textarea.value).toBe('')
    t.typeInto('c')
    expect(t.pushed.map(describeEvent)).toEqual(['INSERT ab', 'DOWN Enter', 'INSERT c'])
    t.cleanup()
  })

  it('sends a deletion as backspaces and no text', () => {
    const t = setupText()
    t.typeInto('abc')
    t.typeInto('a', 'deleteContentBackward')
    expect(t.pushed.map(describeEvent)).toEqual([
      'INSERT abc',
      'DOWN Backspace',
      'UP Backspace',
      'DOWN Backspace',
      'UP Backspace',
    ])
    t.cleanup()
  })

  // An emoji is two UTF-16 units and one character: one Backspace removes it.
  it('counts the characters of a replacement by code point, not by UTF-16 unit', () => {
    const t = setupText()
    t.typeInto('😀')
    t.typeInto('', 'deleteContentBackward')
    t.typeInto('😀a')
    t.typeInto('😀b', 'insertReplacementText')
    expect(t.pushed.map(describeEvent)).toEqual([
      'INSERT 😀',
      'DOWN Backspace',
      'UP Backspace',
      'INSERT 😀a',
      'DOWN Backspace',
      'UP Backspace',
      'INSERT b',
    ])
    t.cleanup()
  })

  it('sends nothing for an input that is part of a composition', () => {
    const t = setupText()
    t.textarea.value = 'ㅎ'
    t.textarea.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertCompositionText', isComposing: true }))
    expect(t.pushed).toEqual([])
    t.cleanup()
  })

  it('sends nothing for a paste with no text, and still keeps it out of the textarea', () => {
    const t = setupText()
    const empty = new Event('paste', { bubbles: true, cancelable: true }) as ClipboardEvent
    Object.defineProperty(empty, 'clipboardData', {
      value: {
        getData: () => '',
      },
    })
    t.textarea.dispatchEvent(empty)
    const none = new Event('paste', { bubbles: true, cancelable: true }) as ClipboardEvent
    Object.defineProperty(none, 'clipboardData', { value: null })
    t.textarea.dispatchEvent(none)
    expect(empty.defaultPrevented).toBe(true)
    expect(none.defaultPrevented).toBe(true)
    expect(t.pushed).toEqual([])
    t.cleanup()
  })

  // Focus that leaves mid-composition never sees its compositionend; the
  // next input must still reach the page.
  it('forgets a composition, the text and the withheld keys when it loses focus', () => {
    const t = setupText()
    t.typeInto('ab')
    t.key('keydown', { key: 'v', code: 'KeyV', ctrlKey: true })
    t.textarea.dispatchEvent(new CompositionEvent('compositionstart', { data: '' }))
    t.textarea.dispatchEvent(new FocusEvent('blur'))
    expect(t.textarea.value).toBe('')

    t.typeInto('c')
    t.key('keydown', { key: 'v', code: 'KeyV' })
    t.key('keyup', { key: 'v', code: 'KeyV' })
    expect(t.pushed.map(describeEvent)).toEqual([
      'INSERT ab',
      'INSERT c',
      'DOWN v',
      'UP v',
    ])
    t.cleanup()
  })

  it('clears the WKWebView IME buffer on paste so later input sends no spurious backspaces', () => {
    const t = setupText()
    t.typeInto('abc')
    t.key('keydown', { key: 'v', code: 'KeyV', ctrlKey: true })
    const paste = new Event('paste', { bubbles: true, cancelable: true }) as ClipboardEvent
    Object.defineProperty(paste, 'clipboardData', {
      value: {
        getData: () => 'pasted',
      },
    })
    t.textarea.dispatchEvent(paste)
    expect(t.textarea.value).toBe('')

    t.typeInto('x')
    expect(t.pushed.map(describeEvent)).toEqual([
      'INSERT abc',
      'INSERT pasted',
      'INSERT x',
    ])
    t.cleanup()
  })

  it('sends no unmatched key-up when a capture-phase shortcut swallowed key-down', () => {
    const t = setupText()
    const swallow = (e: KeyboardEvent) => {
      if (e.code === 'KeyE') {
        e.preventDefault()
        e.stopPropagation()
      }
    }
    window.addEventListener('keydown', swallow, true)
    try {
      t.key('keydown', { key: 'Shift', code: 'ShiftLeft', shiftKey: true })
      t.key('keydown', {
        key: 'E',
        code: 'KeyE',
        ctrlKey: true,
        shiftKey: true,
      })
      t.key('keyup', {
        key: 'E',
        code: 'KeyE',
        ctrlKey: true,
        shiftKey: true,
      })
      t.key('keyup', { key: 'Shift', code: 'ShiftLeft' })
      expect(t.pushed.map(describeEvent)).toEqual(['DOWN Shift', 'UP Shift'])
    }
    finally {
      window.removeEventListener('keydown', swallow, true)
      t.cleanup()
    }
  })
})
