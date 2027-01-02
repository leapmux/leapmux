import type { ComputerInputEvent } from './computerInputEvents'
import type { ComputerInputBatch } from './computerInputQueue'
import { Code } from '@connectrpc/connect'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ComputerModifier, ComputerMouseButton } from '~/generated/proto/leapmux/v1/computer_pb'
import { ChannelError } from '~/lib/channelError'
import { deferred, settle } from '~/test-support/async'
import { buttonInput, moveInput, scrollInput } from './computerInputEvents'
import { createComputerInputQueue } from './computerInputQueue'

const { LEFT, RIGHT } = ComputerMouseButton
const { CONTROL } = ComputerModifier
const ENTER = { case: 'press', value: { key: 'Enter', modifiers: [] } } satisfies ComputerInputEvent

function createManualScheduler() {
  let pendingFlush: (() => void) | undefined
  const scheduleFrame = (fn: () => void) => {
    pendingFlush = fn
    return () => {
      if (pendingFlush === fn)
        pendingFlush = undefined
    }
  }
  const runFrame = () => {
    const fn = pendingFlush
    pendingFlush = undefined
    fn?.()
  }
  return { scheduleFrame, runFrame }
}

describe('createComputerInputQueue', () => {
  describe('wake, during an interruption', () => {
    function interruptedQueue() {
      vi.useFakeTimers({ toFake: ['performance'] })
      const state = { canSend: false, holdsControl: true, generation: 7n }
      const { scheduleFrame, runFrame } = createManualScheduler()
      const send = vi.fn(async (_batch: ComputerInputBatch): Promise<unknown> => ({}))
      const onRefused = vi.fn()
      const queue = createComputerInputQueue(send, {
        viewerId: 'viewer-1',
        getSessionGeneration: () => state.generation,
        canSend: () => state.canSend,
        holdsControl: () => state.holdsControl,
        onRefused,
        scheduleFrame,
      })
      return { queue, runFrame, send, state, onRefused }
    }

    afterEach(() => {
      vi.useRealTimers()
    })

    it('sends one move at once, and the next one after a second', async () => {
      const { queue, send } = interruptedQueue()
      queue.wake({ x: 10, y: 20 })
      expect(send.mock.calls).toEqual([[{ viewerId: 'viewer-1', sessionGeneration: 7n, events: [moveInput({ x: 10, y: 20 })] }]])
      await settle()
      vi.advanceTimersByTime(999)
      queue.wake({ x: 30, y: 40 })
      expect(send).toHaveBeenCalledOnce()
      vi.advanceTimersByTime(1)
      queue.wake({ x: 50, y: 60 })
      expect(send.mock.lastCall![0].events).toEqual([moveInput({ x: 50, y: 60 })])
    })

    it.each([
      ['without the control', { holdsControl: false }],
      ['before the session has a generation', { generation: 0n }],
    ])('sends nothing %s, and the next press after that sends at once', (_name, overrides) => {
      const { queue, send, state } = interruptedQueue()
      Object.assign(state, overrides)
      queue.wake({ x: 10, y: 20 })
      expect(send).not.toHaveBeenCalled()
      Object.assign(state, { holdsControl: true, generation: 7n })
      queue.wake({ x: 10, y: 20 })
      expect(send).toHaveBeenCalledOnce()
    })

    it('sends nothing beside another batch, and then counts no second', async () => {
      const { queue, runFrame, send, state } = interruptedQueue()
      const reply = deferred<unknown>()
      send.mockReturnValueOnce(reply.promise)
      state.canSend = true
      queue.push(buttonInput('mouseDown', { x: 1, y: 2 }, LEFT, []))
      runFrame()
      state.canSend = false
      queue.clear()
      queue.wake({ x: 10, y: 20 })
      expect(send).toHaveBeenCalledOnce()
      reply.resolve({})
      await settle()
      expect(send.mock.lastCall![0].events).toEqual([buttonInput('mouseUp', { x: 1, y: 2 }, LEFT, [])])
      queue.wake({ x: 10, y: 20 })
      expect(send.mock.lastCall![0].events).toEqual([moveInput({ x: 10, y: 20 })])
    })

    it('reports a refused move, and sends the input after the interruption as before', async () => {
      const { onRefused, queue, runFrame, send, state } = interruptedQueue()
      const refusal = new ChannelError('rpc', 'sleeps', { code: Code.FailedPrecondition })
      send.mockRejectedValueOnce(refusal)
      queue.wake({ x: 10, y: 20 })
      await settle()
      expect(onRefused).toHaveBeenCalledExactlyOnceWith(refusal)
      state.canSend = true
      queue.push(ENTER)
      runFrame()
      expect(send.mock.lastCall![0].events).toEqual([ENTER])
      expect(send).toHaveBeenCalledTimes(2)
    })

    it('sends nothing after the pane closed', () => {
      const { queue, send } = interruptedQueue()
      queue.dispose()
      queue.wake({ x: 10, y: 20 })
      expect(send).not.toHaveBeenCalled()
    })
  })

  it('captures sessionGeneration at enqueue time and drops stale queued input instead of stamping a newer generation', async () => {
    const sent: ComputerInputBatch[] = []
    let generation = 2n
    const { scheduleFrame, runFrame } = createManualScheduler()

    const queue = createComputerInputQueue(
      async (batch) => { sent.push(batch) },
      {
        viewerId: 'viewer-1',
        getSessionGeneration: () => generation,
        canSend: () => true,
        holdsControl: () => true,
        scheduleFrame,
      },
    )

    // Enqueue a key under generation 2n
    queue.push(ENTER)
    // Generation advances to 3n before flush runs
    generation = 3n
    runFrame()
    await Promise.resolve()

    // The stale key of generation 2n must NEVER be stamped with generation 3n and sent.
    expect(sent).toHaveLength(0)

    // A fresh action pushed under generation 3n sends cleanly with generation 3n.
    queue.push(ENTER)
    runFrame()
    await Promise.resolve()
    expect(sent).toHaveLength(1)
    expect(sent[0]?.sessionGeneration).toBe(3n)
    expect(sent[0]?.events).toEqual([ENTER])
    queue.dispose()
  })

  it('never resends an uncertain non-idempotent batch after transport failure and does not stall later usable input', async () => {
    const sent: ComputerInputBatch[] = []
    let failNext = true
    const { scheduleFrame, runFrame } = createManualScheduler()

    const queue = createComputerInputQueue(
      async (batch) => {
        sent.push(batch)
        if (failNext) {
          failNext = false
          throw new ChannelError('transport', 'reply lost', { code: Code.Unavailable })
        }
      },
      {
        viewerId: 'viewer-1',
        getSessionGeneration: () => 5n,
        canSend: () => true,
        holdsControl: () => true,
        scheduleFrame,
      },
    )

    queue.push({ case: 'type', value: 'submit' })
    runFrame()
    await Promise.resolve()
    await Promise.resolve()
    expect(sent).toHaveLength(1)

    // The stream ends after the lost reply: the uncertain batch MUST NOT be replayed.
    queue.clear()
    await Promise.resolve()
    expect(sent).toHaveLength(1)

    // Subsequent usable input must NOT be stalled by the earlier failed batch.
    queue.push(ENTER)
    runFrame()
    await Promise.resolve()
    expect(sent).toHaveLength(2)
    expect(sent[1]?.events).toEqual([ENTER])
    queue.dispose()
  })

  it('drops queued work across clear/transition and rejects sends when canSend becomes false', async () => {
    const sent: ComputerInputBatch[] = []
    let allowed = true
    const { scheduleFrame, runFrame } = createManualScheduler()

    const queue = createComputerInputQueue(
      async (batch) => { sent.push(batch) },
      {
        viewerId: 'viewer-1',
        getSessionGeneration: () => 7n,
        canSend: () => allowed,
        holdsControl: () => allowed,
        scheduleFrame,
      },
    )

    // Queue while allowed, then lose ownership before flush -> must drop
    queue.push(ENTER)
    allowed = false
    runFrame()
    await Promise.resolve()
    expect(sent).toHaveLength(0)

    // Queue while allowed, then explicitly clear (e.g. Private Entry or handback) -> must drop
    allowed = true
    queue.push({ case: 'type', value: 'secret' })
    queue.clear()
    runFrame()
    await Promise.resolve()
    expect(sent).toHaveLength(0)

    // Still usable after clear
    queue.push(ENTER)
    runFrame()
    await Promise.resolve()
    expect(sent).toHaveLength(1)
    expect(sent[0]?.events).toEqual([ENTER])
    queue.dispose()
  })

  /** A queue whose batches the test completes one by one. */
  function heldQueue() {
    const session = { generation: 5n, canSend: true, holdsControl: true }
    const batches: Array<ComputerInputBatch & { done: ReturnType<typeof deferred<void>> }> = []
    const { scheduleFrame, runFrame } = createManualScheduler()
    const onRefused = vi.fn()
    const onAccepted = vi.fn()
    const queue = createComputerInputQueue(
      (batch) => {
        const done = deferred<void>()
        batches.push({ ...batch, done })
        return done.promise
      },
      {
        viewerId: 'viewer-1',
        getSessionGeneration: () => session.generation,
        canSend: () => session.canSend,
        holdsControl: () => session.holdsControl,
        onRefused,
        onAccepted,
        scheduleFrame,
      },
    )
    return {
      batches,
      onAccepted,
      onRefused,
      queue,
      runFrame,
      session,
      kinds: () => batches.map(batch => batch.events.map(event => event.case)),
      accept: async (index: number) => {
        batches[index]!.done.resolve()
        await settle()
      },
      refuse: async (index: number, err: unknown = new ChannelError('rpc', 'refused')) => {
        batches[index]!.done.reject(err)
        await settle()
      },
    }
  }

  const press = buttonInput('mouseDown', { x: 10, y: 20 }, LEFT, [])
  const lift = buttonInput('mouseUp', { x: 30, y: 40 }, LEFT, [])

  it('sends no second batch beside the one on its way after a clear', async () => {
    const { accept, batches, kinds, queue, runFrame } = heldQueue()
    queue.push({ case: 'type', value: 'a' })
    runFrame()
    queue.push({ case: 'type', value: 'dropped' })
    queue.clear()
    queue.push({ case: 'type', value: 'b' })
    runFrame()
    expect(kinds()).toEqual([['type']])
    await accept(0)
    expect(batches[1]?.events).toEqual([{ case: 'type', value: 'b' }])
  })

  it('releases a button that it pressed when a clear drops the release', async () => {
    const { accept, batches, kinds, queue, runFrame } = heldQueue()
    queue.push(press)
    runFrame()
    await accept(0)
    queue.push(moveInput({ x: 25, y: 35 }))
    runFrame()
    await accept(1)
    queue.push(lift)
    queue.clear()
    expect(kinds()).toEqual([['mouseDown'], ['move'], ['mouseUp']])
    // The release happens where the desktop last saw the pointer.
    expect(batches[2]?.events).toEqual([buttonInput('mouseUp', { x: 25, y: 35 }, LEFT, [])])
    await accept(2)
    // The finger that lifts later releases nothing a second time.
    queue.push(lift)
    runFrame()
    expect(batches).toHaveLength(3)
  })

  it('releases each of two held buttons, where the last move went', async () => {
    const { accept, batches, queue, runFrame } = heldQueue()
    queue.push(press)
    queue.push(buttonInput('mouseDown', { x: 11, y: 21 }, RIGHT, []))
    queue.push(moveInput({ x: 25, y: 35 }))
    runFrame()
    await accept(0)
    queue.clear()
    expect(batches[1]?.events).toEqual(([LEFT, RIGHT] as const).map(button => buttonInput('mouseUp', { x: 25, y: 35 }, button, [])))
  })

  it('releases a button while the pane can send no new input, also behind a batch on its way', async () => {
    const { accept, kinds, queue, runFrame, session } = heldQueue()
    queue.push(press)
    runFrame()
    session.canSend = false
    queue.clear()
    expect(kinds()).toEqual([['mouseDown']])
    await accept(0)
    expect(kinds()).toEqual([['mouseDown'], ['mouseUp']])
  })

  it('releases a button when the pane disposes of the queue', async () => {
    const { accept, kinds, onAccepted, queue, runFrame } = heldQueue()
    queue.push(press)
    runFrame()
    queue.dispose()
    await accept(0)
    expect(kinds()).toEqual([['mouseDown'], ['mouseUp']])
    await accept(1)
    queue.push({ case: 'type', value: 'late' })
    runFrame()
    expect(kinds()).toHaveLength(2)
    expect(onAccepted).not.toHaveBeenCalled()
  })

  it.each([
    ['the generation changes', (session: { generation: bigint }) => { session.generation = 6n }],
    ['the viewer loses the control', (session: { holdsControl: boolean, canSend: boolean }) => { session.holdsControl = session.canSend = false }],
  ])('leaves a held button to the Worker when %s', async (_name, change) => {
    const { accept, kinds, queue, runFrame, session } = heldQueue()
    queue.push(press)
    runFrame()
    await accept(0)
    change(session)
    queue.clear()
    runFrame()
    expect(kinds()).toEqual([['mouseDown']])
  })

  it('sends nothing for a held button after the Worker released it', async () => {
    const { kinds, onRefused, queue, refuse, runFrame } = heldQueue()
    queue.push(press)
    runFrame()
    queue.push(lift)
    queue.abandon()
    await refuse(0)
    runFrame()
    expect(kinds()).toEqual([['mouseDown']])
    expect(onRefused).not.toHaveBeenCalled()
  })

  it('tries one time to release a button after a failed batch', async () => {
    const { kinds, onRefused, queue, refuse, runFrame } = heldQueue()
    queue.push(press)
    queue.push(lift)
    runFrame()
    queue.push({ case: 'type', value: 'behind the failure' })
    await refuse(0)
    expect(kinds()).toEqual([['mouseDown', 'mouseUp'], ['mouseUp']])
    await refuse(1)
    runFrame()
    expect(kinds()).toHaveLength(2)
    expect(onRefused).toHaveBeenCalledTimes(2)
  })

  it('keeps input that the user adds behind a waiting release', async () => {
    const { accept, kinds, queue, runFrame } = heldQueue()
    queue.push(press)
    runFrame()
    queue.clear()
    queue.push({ case: 'type', value: 'a' })
    await accept(0)
    expect(kinds()).toEqual([['mouseDown'], ['mouseUp', 'type']])
  })

  it('merges a scroll only with a scroll that has the same modifiers, place and direction', async () => {
    const { accept, batches, queue, runFrame } = heldQueue()
    const scroll = (deltaY: number, modifiers: ComputerModifier[], x = 1) => scrollInput({ x, y: 1 }, { x: 0, y: deltaY }, modifiers)
    queue.push({ case: 'type', value: 'a' })
    runFrame()
    for (const event of [scroll(100, [CONTROL]), scroll(40, [CONTROL]), scroll(40, []), scroll(40, [], 2), scroll(-40, [], 2)])
      queue.push(event)
    await accept(0)
    expect(batches[1]?.events).toEqual([
      scroll(140, [CONTROL]),
      scroll(40, []),
      scroll(40, [], 2),
      scroll(-40, [], 2),
    ])
  })
})
