import type { MessageInitShape } from '@bufbuild/protobuf'
import type { FatalCloseInfo } from './wsCloseCodes'
import type { WorkerPrivateEvent } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { create } from '@bufbuild/protobuf'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { TabType, WorktreeRemovalOutcome } from '~/generated/proto/leapmux/v1/common_pb'
import { TabStatusTone, WorkerPrivateEventSchema, WorkerPrivateService } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { TabTeardownState } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { deferred } from '~/test-support/async'
import { captureLoggerOutput } from '~/test-support/loggerCapture'
import { STREAM_HEALTHY_AFTER_MS } from './retry'

// Mock the E2EE channel transport so we can drive connect / message / error
// entirely from the test.
const fatalCloseListeners = vi.hoisted(() => new Set<(info: FatalCloseInfo) => void>())

vi.mock('~/api/workerRpc', () => ({
  channelManager: {
    fatalCloseInfo: vi.fn(() => null),
    onFatalClose: (listener: (info: FatalCloseInfo) => void) => {
      fatalCloseListeners.add(listener)
      return () => fatalCloseListeners.delete(listener)
    },
    getOrOpenChannel: vi.fn(),
    stream: vi.fn(),
    removeStreamListener: vi.fn(),
  },
}))

const { channelManager } = await import('~/api/workerRpc')
const { openWorkerPrivateEventStream } = await import('./workerPrivateEvents')

interface FakeStream {
  requestId: string
  cancel: ReturnType<typeof vi.fn>
  emitMessage: (event: WorkerPrivateEvent) => void
  emitError: (err: Error) => void
  emitEnd: () => void
}

let nextReq = 0

function makeFakeStream(): { handle: unknown, control: FakeStream } {
  let onMsg: ((event: WorkerPrivateEvent) => void) | undefined
  let onEnd: (() => void) | undefined
  let onErr: ((err: Error) => void) | undefined
  const requestId = `req-${nextReq++}`
  const cancel = vi.fn()
  const handle = {
    requestId,
    cancel,
    onMessage: (cb: (event: WorkerPrivateEvent) => void) => { onMsg = cb },
    onEnd: (cb: () => void) => { onEnd = cb },
    onError: (cb: (err: Error) => void) => { onErr = cb },
  }
  return {
    handle,
    control: {
      requestId,
      cancel,
      emitMessage: event => onMsg?.(event),
      emitError: e => onErr?.(e),
      emitEnd: () => onEnd?.(),
    },
  }
}

function tabRenamed(tabId: string): WorkerPrivateEvent {
  return create(WorkerPrivateEventSchema, {
    event: {
      case: 'tabRenamed',
      value: {
        tabId,
        tabType: TabType.UNSPECIFIED,
        title: 'T',
        originClientId: 'c',
      },
    },
  })
}

describe('openWorkerPrivateEventStream reconnect backoff', () => {
  const getOrOpenChannel = vi.mocked(channelManager.getOrOpenChannel)
  const stream = vi.mocked(channelManager.stream)
  const removeStreamListener = vi.mocked(channelManager.removeStreamListener)
  let streams: FakeStream[]

  beforeEach(() => {
    vi.useFakeTimers()
    // Math.random == 0.5 makes the symmetric jitter offset exactly zero, so
    // the scheduled delay equals the un-jittered base and we can assert an
    // exact 250 / 500 / 1000 sequence.
    vi.spyOn(Math, 'random').mockReturnValue(0.5)
    streams = []
    getOrOpenChannel.mockReset()
    stream.mockReset()
    removeStreamListener.mockReset()
    getOrOpenChannel.mockResolvedValue('chan')
    stream.mockImplementation(() => {
      const s = makeFakeStream()
      streams.push(s.control)
      return s.handle as ReturnType<typeof channelManager.stream>
    })
  })

  afterEach(() => {
    vi.mocked(channelManager.fatalCloseInfo).mockReturnValue(null)
    fatalCloseListeners.clear()
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  // Advance fake time and flush the async connect chain (getOrOpenChannel +
  // stream()).
  async function tick(ms: number) {
    await vi.advanceTimersByTimeAsync(ms)
    await vi.advanceTimersByTimeAsync(0)
  }

  // Stream lookup: each test opens exactly the streams it expects, so a
  // missing entry is a harness failure, not a case to guard.
  function streamAt(index: number): FakeStream {
    const s = streams[index]
    if (s === undefined)
      throw new Error(`expected a fake stream at index ${index}`)
    return s
  }

  // The stream travels under the generated descriptor, so the procedure on
  // the wire matches the handler the worker registers.
  it('opens the stream on the worker\'s channel under the WatchWorkerPrivateEvents descriptor', async () => {
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: () => {},
    })
    await tick(0)

    expect(getOrOpenChannel).toHaveBeenCalledWith('w')
    expect(stream).toHaveBeenCalledOnce()
    expect(stream).toHaveBeenCalledWith('chan', WorkerPrivateService.method.watchWorkerPrivateEvents, {})
    stop()
  })

  it('wakes one private wait and restarts the delay without retaining the old timer', async () => {
    const onRetryWaitChange = vi.fn()
    const subscription = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: vi.fn(),
      onRetryWaitChange,
    })
    await tick(0)
    streamAt(0).emitEnd()
    await tick(250)
    streamAt(1).emitError(new Error('lost'))
    await tick(0)
    subscription.reconnectNow()
    subscription.reconnectNow()
    await tick(0)
    expect(streams).toHaveLength(3)
    expect(onRetryWaitChange.mock.calls.flat()).toEqual([true, false, true, false])
    subscription.reconnectNow()
    expect(streamAt(2).cancel).not.toHaveBeenCalled()
    streamAt(2).emitEnd()
    await tick(249)
    expect(streams).toHaveLength(3)
    await tick(1)
    expect(streams).toHaveLength(4)
    await tick(500)
    expect(streams).toHaveLength(4)
    subscription.close()
    subscription.close()
    subscription.reconnectNow()
    expect(streamAt(3).cancel).toHaveBeenCalledOnce()
  })

  it('ignores wake before an open rejects and stops immediately after consuming a wait', async () => {
    const opening = deferred<string>()
    getOrOpenChannel.mockReturnValueOnce(opening.promise)
    const waiting = vi.fn()
    const sub = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: vi.fn(),
      onRetryWaitChange: waiting,
    })
    sub.reconnectNow()
    opening.reject(new Error('lost'))
    await tick(249)
    expect(getOrOpenChannel).toHaveBeenCalledOnce()
    expect(waiting).toHaveBeenCalledExactlyOnceWith(true)
    sub.reconnectNow()
    sub.close()
    await tick(250)
    expect(stream).not.toHaveBeenCalled()
    expect(waiting.mock.calls.flat()).toEqual([true, false])
  })

  it('reopens immediately when an open rejects before the wake', async () => {
    const opening = deferred<string>()
    getOrOpenChannel.mockReturnValueOnce(opening.promise)
    const waiting = vi.fn()
    const sub = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: vi.fn(),
      onRetryWaitChange: waiting,
    })
    try {
      opening.reject(new Error('lost'))
      await tick(0)
      expect(waiting).toHaveBeenCalledExactlyOnceWith(true)
      expect(getOrOpenChannel).toHaveBeenCalledOnce()
      sub.reconnectNow()
      await tick(0)
      expect(getOrOpenChannel).toHaveBeenCalledTimes(2)
      expect(stream).toHaveBeenCalledOnce()
      expect(waiting.mock.calls.flat()).toEqual([true, false])
    }
    finally {
      sub.close()
    }
  })

  it('withdraws a pending manual retry on relay refusal and cancels its timer', async () => {
    const waiting = vi.fn()
    const sub = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: vi.fn(),
      onRetryWaitChange: waiting,
    })
    try {
      await tick(0)
      streamAt(0).emitEnd()
      await tick(0)
      expect(waiting).toHaveBeenCalledExactlyOnceWith(true)

      const refusal = { code: 1008, reason: 'too_many_connections' }
      vi.mocked(channelManager.fatalCloseInfo).mockReturnValue(refusal)
      for (const listener of fatalCloseListeners)
        listener(refusal)
      expect(waiting.mock.calls.flat()).toEqual([true, false])

      sub.reconnectNow()
      await tick(249)
      expect(getOrOpenChannel).toHaveBeenCalledOnce()
      await tick(1)
      expect(getOrOpenChannel).toHaveBeenCalledTimes(1)
      expect(waiting.mock.calls.flat()).toEqual([true, false])
    }
    finally {
      sub.close()
    }
    expect(fatalCloseListeners.size).toBe(0)
  })

  it('stops automatic retries on fatal refusal', async () => {
    const waiting = vi.fn()
    const onDisconnected = vi.fn()
    const sub = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: vi.fn(),
      onRetryWaitChange: waiting,
      onDisconnected,
    })
    await tick(0)
    vi.mocked(channelManager.fatalCloseInfo).mockReturnValue({} as never)
    try {
      streamAt(0).emitEnd()
      await tick(0)
      sub.reconnectNow()
      await tick(249)
      expect(streams).toHaveLength(1)
      expect(onDisconnected).toHaveBeenCalledOnce()
      expect(waiting).not.toHaveBeenCalled()
      await tick(1)
      expect(streams).toHaveLength(1)
    }
    finally {
      sub.close()
      vi.mocked(channelManager.fatalCloseInfo).mockReturnValue(null)
    }
  })

  it.each(['end', 'error'])('notifies the caller of a stream %s before reconnecting', async (failure) => {
    const lifecycle: string[] = []
    const callbacks = {
      workerId: 'w',
      onTabRenamed: () => {},
      onSubscribed: () => lifecycle.push('subscribed'),
      onDisconnected: () => lifecycle.push('disconnected'),
    }
    const { close: stop } = openWorkerPrivateEventStream(callbacks)
    try {
      await tick(0)
      if (failure === 'error')
        streamAt(0).emitError(new Error('dropped'))
      else
        streamAt(0).emitEnd()
      await tick(249)
      expect(lifecycle).toEqual(['subscribed', 'disconnected'])
      expect(stream).toHaveBeenCalledOnce()
      await tick(1)
      expect(lifecycle).toEqual(['subscribed', 'disconnected', 'subscribed'])
    }
    finally {
      stop()
    }
    await tick(0)
    expect(lifecycle).toEqual(['subscribed', 'disconnected', 'subscribed'])
  })

  it('backs off exponentially on repeated failures and resets after the healthy window', async () => {
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: () => {},
    })
    await tick(0)
    expect(stream).toHaveBeenCalledTimes(1)

    // First drop schedules a reconnect at 250ms.
    streamAt(0).emitError(new Error('drop'))
    await tick(249)
    expect(stream).toHaveBeenCalledTimes(1)
    await tick(1)
    expect(stream).toHaveBeenCalledTimes(2)

    // Second consecutive drop doubles the delay to 500ms.
    streamAt(1).emitError(new Error('drop'))
    await tick(499)
    expect(stream).toHaveBeenCalledTimes(2)
    await tick(1)
    expect(stream).toHaveBeenCalledTimes(3)

    // A stream that stays open for the healthy window ends the streak, so the
    // next reconnect is 250ms again (not 1000ms). It delivered no message: a
    // quiet stream is as healthy as a busy one.
    await tick(STREAM_HEALTHY_AFTER_MS)
    streamAt(2).emitError(new Error('drop'))
    await tick(249)
    expect(stream).toHaveBeenCalledTimes(3)
    await tick(1)
    expect(stream).toHaveBeenCalledTimes(4)

    stop()
  })

  // Only `streamProvedHealthy` ends a streak, so a stream that delivers a message
  // and then drops at once keeps backing off.
  it('keeps the streak of a stream that drops soon after a message', async () => {
    const renamed: string[] = []
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: (e: { tabId: string }) => renamed.push(e.tabId),
    })
    await tick(0)
    streamAt(0).emitMessage(tabRenamed('tab-1'))
    streamAt(0).emitError(new Error('drop'))
    await tick(250)
    expect(stream).toHaveBeenCalledTimes(2)

    streamAt(1).emitMessage(tabRenamed('tab-2'))
    streamAt(1).emitError(new Error('drop'))
    await tick(499)
    expect(stream, 'the message did not restart the delay at 250ms').toHaveBeenCalledTimes(2)
    await tick(1)
    expect(stream).toHaveBeenCalledTimes(3)

    expect(renamed).toEqual(['tab-1', 'tab-2'])
    stop()
  })

  it('teardown calls cancel on the stream handle (#337)', async () => {
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: () => {},
    })
    await tick(0)
    expect(streamAt(0).cancel).toHaveBeenCalledTimes(0)
    stop()
    expect(streamAt(0).cancel).toHaveBeenCalledOnce()
  })

  it('teardown wakes a parked loop so it does not linger on a clean close with a live channel', async () => {
    // Regression: handle.cancel() detaches the stream listener synchronously,
    // so onEnd/onError never fire and the loop's first `await new Promise`
    // never resolved — the closure stayed alive until a transport error
    // eventually fired. teardown must wake the parked loop directly.
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: () => {},
    })
    await tick(0)
    expect(stream).toHaveBeenCalledTimes(1)

    // Clean teardown: cancel the handle without emitting end/error. The loop
    // is parked in the stream-wait Promise.
    stop()
    // Advance timers: with the fix, the loop observed the wake and exited
    // (stopped=true short-circuits). Without the fix, the loop would still be
    // parked and a reconnect could fire after the backoff window.
    await tick(10_000)
    // No new stream should be opened: teardown set stopped=true and woke the
    // parked loop, so the reconnect backoff branch never runs.
    expect(stream).toHaveBeenCalledTimes(1)
  })

  it('stops reconnecting after teardown', async () => {
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: () => {},
    })
    await tick(0)
    expect(stream).toHaveBeenCalledTimes(1)

    // Drop the stream so a reconnect timer is armed, then tear down before it
    // fires. cancelAll() must cancel the pending retry.
    streamAt(0).emitError(new Error('drop'))
    stop()
    await tick(10_000)
    expect(stream).toHaveBeenCalledTimes(1)
  })

  it('does not open a stream when torn down while the channel is still connecting', async () => {
    // Hold getOrOpenChannel pending so teardown can race the in-flight connect,
    // exactly when currentClose is still null and the returned cleanup has
    // nothing to close.
    let resolveChannel: (id: string) => void = () => {}
    getOrOpenChannel.mockReset()
    getOrOpenChannel.mockReturnValue(new Promise<string>((res) => {
      resolveChannel = res
    }))

    const renamed: string[] = []
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: (e: { tabId: string }) => renamed.push(e.tabId),
    })
    await tick(0)
    // Still awaiting the channel open: no stream registered yet.
    expect(stream).toHaveBeenCalledTimes(0)

    // Tear down mid-connect, then let the channel finish opening.
    stop()
    resolveChannel('chan')
    await tick(0)

    // The disposed guard must bail before registering the stream listener --
    // otherwise the subscription would linger and keep firing callbacks into a
    // torn-down caller until the stream errored on its own.
    expect(stream).toHaveBeenCalledTimes(0)
    expect(removeStreamListener).not.toHaveBeenCalled()
    expect(renamed).toEqual([])
  })
})

describe('openWorkerPrivateEventStream commands and statuses', () => {
  const getOrOpenChannel = vi.mocked(channelManager.getOrOpenChannel)
  const stream = vi.mocked(channelManager.stream)
  let streams: FakeStream[]

  beforeEach(() => {
    vi.useFakeTimers()
    vi.spyOn(Math, 'random').mockReturnValue(0.5)
    streams = []
    getOrOpenChannel.mockReset()
    stream.mockReset()
    getOrOpenChannel.mockResolvedValue('chan')
    stream.mockImplementation(() => {
      const s = makeFakeStream()
      streams.push(s.control)
      return s.handle as ReturnType<typeof channelManager.stream>
    })
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  async function tick(ms: number) {
    await vi.advanceTimersByTimeAsync(ms)
    await vi.advanceTimersByTimeAsync(0)
  }

  function event(value: NonNullable<MessageInitShape<typeof WorkerPrivateEventSchema>['event']>): WorkerPrivateEvent {
    return create(WorkerPrivateEventSchema, { event: value })
  }

  it('surfaces a notification with the tab that sent it', async () => {
    const onUserNotification = vi.fn()
    const onUserNotificationCleared = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: () => {},
      onUserNotification,
      onUserNotificationCleared,
    })
    await tick(0)

    streams[0]!.emitMessage(event({
      case: 'userNotification',
      value: {
        id: 'notice',
        title: 'Tests passed',
        body: 'All 42',
        sourceTabId: 'a1',
        destination: {
          target: { case: 'workspaceId', value: 'workspace-1' },
        },
      },
    }))
    expect(onUserNotification).toHaveBeenCalledExactlyOnceWith({
      id: 'notice',
      title: 'Tests passed',
      body: 'All 42',
      sourceTabId: 'a1',
      destination: expect.objectContaining({
        target: { case: 'workspaceId', value: 'workspace-1' },
      }),
    })
    streams[0]!.emitMessage(event({
      case: 'userNotificationCleared',
      value: { id: 'notice' },
    }))
    expect(onUserNotificationCleared).toHaveBeenCalledExactlyOnceWith('notice')
    stop()
  })

  it('surfaces a reveal', async () => {
    const onTabRevealCommand = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: () => {},
      onTabRevealCommand,
    })
    await tick(0)

    streams[0]!.emitMessage(event({
      case: 'tabRevealCommand',
      value: { tabId: 'a1' },
    }))
    expect(onTabRevealCommand).toHaveBeenCalledExactlyOnceWith({ tabId: 'a1' })
    stop()
  })

  it('decodes a status, and reads an absent one as a clear', async () => {
    const onTabStatusChanged = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: () => {},
      onTabStatusChanged,
    })
    await tick(0)

    streams[0]!.emitMessage(event({
      case: 'tabStatusChanged',
      value: {
        tabId: 'a1',
        status: { text: 'Migrating rows', progressPercent: 40, tone: TabStatusTone.ERROR },
      },
    }))
    streams[0]!.emitMessage(event({
      case: 'tabStatusChanged',
      value: { tabId: 'a1' },
    }))

    expect(onTabStatusChanged.mock.calls).toEqual([
      [
        {
          tabId: 'a1',
          status: { text: 'Migrating rows', progressPercent: 40, tone: 'error' },
        },
      ],
      [
        { tabId: 'a1', status: undefined },
      ],
    ])
    stop()
  })

  it('forwards the outcome of a tab close with its close id', async () => {
    const onTabCloseFinished = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: () => {},
      onTabCloseFinished,
    })
    await tick(0)

    streams[0]!.emitMessage(event({
      case: 'tabCloseFinished',
      value: {
        tab: { tabType: TabType.AGENT, tabId: 'a1' },
        closeId: 'close-1',
        outcome: { teardownState: TabTeardownState.CONFIRMED, worktreeRemoval: WorktreeRemovalOutcome.REMOVED },
      },
    }))
    // An event without its tab or its outcome states no close.
    streams[0]!.emitMessage(event({
      case: 'tabCloseFinished',
      value: {
        closeId: 'close-2',
        outcome: { teardownState: TabTeardownState.CONFIRMED },
      },
    }))

    expect(onTabCloseFinished).toHaveBeenCalledOnce()
    const [finished] = onTabCloseFinished.mock.calls[0]!
    expect(finished.tabId).toBe('a1')
    expect(finished.tabType).toBe(TabType.AGENT)
    expect(finished.closeId).toBe('close-1')
    expect(finished.outcome.teardownState).toBe(TabTeardownState.CONFIRMED)
    expect(finished.outcome.worktreeRemoval).toBe(WorktreeRemovalOutcome.REMOVED)
    stop()
  })

  it('forwards a tab tunnel list', async () => {
    const onTabTunnelsChanged = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: () => {},
      onTabTunnelsChanged,
    })
    await tick(0)

    streams[0]!.emitMessage(event({
      case: 'tabTunnelsChanged',
      value: {
        sessions: [
          {
            sessionId: 's1',
            tabId: 'a1',
            tabType: TabType.AGENT,
            targetWorkerId: 'w2',
            targetAddr: '10.0.0.5',
            targetPort: 5432,
          },
          {
            sessionId: 's2',
            tabId: '',
            tabType: TabType.TERMINAL,
            targetWorkerId: 'w',
            targetAddr: 'localhost',
            targetPort: 8080,
          },
        ],
      },
    }))

    expect(onTabTunnelsChanged).toHaveBeenCalledExactlyOnceWith([
      {
        sessionId: 's1',
        tabId: 'a1',
        tabType: TabType.AGENT,
        targetWorkerId: 'w2',
        targetAddr: '10.0.0.5',
        targetPort: 5432,
      },
      {
        sessionId: 's2',
        tabId: '',
        tabType: TabType.TERMINAL,
        targetWorkerId: 'w',
        targetAddr: 'localhost',
        targetPort: 8080,
      },
    ])
    stop()
  })

  it('forwards an empty tab tunnel list', async () => {
    const onTabTunnelsChanged = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: () => {},
      onTabTunnelsChanged,
    })
    await tick(0)

    streams[0]!.emitMessage(event({ case: 'tabTunnelsChanged', value: {} }))

    // The last session ended: the caller must learn that, and drop its rows.
    expect(onTabTunnelsChanged).toHaveBeenCalledExactlyOnceWith([])
    stop()
  })

  it('ignores a tab tunnel list without a callback', async () => {
    const capture = captureLoggerOutput()
    try {
      const onTabRevealCommand = vi.fn()
      const { close: stop } = openWorkerPrivateEventStream({
        workerId: 'w',
        onTabRenamed: () => {},
        onTabRevealCommand,
      })
      await tick(0)

      expect(() => streams[0]!.emitMessage(event({
        case: 'tabTunnelsChanged',
        value: {
          sessions: [
            {
              sessionId: 's1',
              targetWorkerId: 'w2',
              targetAddr: '10.0.0.5',
              targetPort: 5432,
            },
          ],
        },
      }))).not.toThrow()

      // The stream catches a throw from a callback and only logs a warning, so
      // a call of the absent callback would not surface as a throw. No warning
      // is the proof that nothing was called.
      expect(capture.messages('warn', 'workerPrivateEvents')).toEqual([])

      // The stream stays open: the next event arrives on the same stream.
      streams[0]!.emitMessage(event({
        case: 'tabRevealCommand',
        value: { tabId: 'a1' },
      }))
      expect(onTabRevealCommand).toHaveBeenCalledOnce()
      expect(stream).toHaveBeenCalledOnce()
      stop()
    }
    finally {
      capture.restore()
    }
  })

  // The bootstrap of each new stream replays every status that is set, so the
  // caller resets before the first frame of EACH stream, reconnects included.
  it('reports each new stream before its first event', async () => {
    const order: string[] = []
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: () => {},
      onSubscribed: () => order.push('subscribed'),
      onTabStatusChanged: evt => order.push(`status ${evt.tabId}`),
    })
    await tick(0)
    streams[0]!.emitMessage(event({
      case: 'tabStatusChanged',
      value: {
        tabId: 'a1',
        status: { text: 'x' },
      },
    }))

    streams[0]!.emitError(new Error('drop'))
    await tick(250)
    expect(streams).toHaveLength(2)
    streams[1]!.emitMessage(event({
      case: 'tabStatusChanged',
      value: {
        tabId: 'a2',
        status: { text: 'y' },
      },
    }))

    expect(order).toEqual([
      'subscribed',
      'status a1',
      'subscribed',
      'status a2',
    ])
    stop()
  })

  // A throwing callback must not cost the stream: the events after it still
  // arrive on the same stream.
  it('keeps the stream when the subscribe callback throws', async () => {
    const onTabRevealCommand = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRenamed: () => {},
      onSubscribed: () => {
        throw new Error('boom')
      },
      onTabRevealCommand,
    })
    await tick(0)

    streams[0]!.emitMessage(event({
      case: 'tabRevealCommand',
      value: { tabId: 'a1' },
    }))
    expect(onTabRevealCommand).toHaveBeenCalledOnce()
    expect(stream).toHaveBeenCalledOnce()
    stop()
  })

  it('decodes sshHostsChanged snapshots including empty lists', async () => {
    const onSshHostsChanged = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'gw-1',
      onTabRenamed: () => {},
      onSshHostsChanged,
    })
    await tick(0)

    streams[0]!.emitMessage(event({
      case: 'sshHostsChanged',
      value: {
        hosts: [
          {
            id: 'h1',
            workerId: 'wrk-remote',
            config: { target: 'gpu-box' },
          },
        ],
      },
    }))
    expect(onSshHostsChanged).toHaveBeenCalledTimes(1)
    expect(onSshHostsChanged.mock.calls[0]![0]).toHaveLength(1)
    expect(onSshHostsChanged.mock.calls[0]![0][0].id).toBe('h1')

    streams[0]!.emitMessage(event({
      case: 'sshHostsChanged',
      value: { hosts: [] },
    }))
    expect(onSshHostsChanged).toHaveBeenCalledTimes(2)
    expect(onSshHostsChanged.mock.calls[1]![0]).toEqual([])
    stop()
  })

  it('decodes workerRenamed events', async () => {
    const onWorkerRenamed = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w-1',
      onTabRenamed: () => {},
      onWorkerRenamed,
    })
    await tick(0)

    streams[0]!.emitMessage(event({
      case: 'workerRenamed',
      value: { name: 'Build Box' },
    }))
    expect(onWorkerRenamed).toHaveBeenCalledOnce()
    expect(onWorkerRenamed).toHaveBeenCalledWith({ name: 'Build Box' })
    stop()
  })
})
