import type { MessageInitShape } from '@bufbuild/protobuf'
import type { FatalCloseInfo } from './wsCloseCodes'
import type { WorkerLiveCommandSchema, WorkerPrivateEvent, WorkerStateUpdateSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { create } from '@bufbuild/protobuf'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { TabType, WorktreeRemovalOutcome } from '~/generated/proto/leapmux/v1/common_pb'
import { QuakePanelAction, TabAttentionKind, TabStatusTone, WorkerPrivateEventSchema, WorkerPrivateService } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { TabTeardownState } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { laneClientId, resetTabInstanceIdForTest } from '~/lib/sync/clientId'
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
const { createWorkerMetaSyncRegistry, openWorkerPrivateEventStream } = await import('./workerPrivateEvents')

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

function stateUpdateEvent(
  update: NonNullable<MessageInitShape<typeof WorkerStateUpdateSchema>['update']>,
  meta: { rev?: bigint, ackedClientSeq?: bigint } = {},
): WorkerPrivateEvent {
  return create(WorkerPrivateEventSchema, {
    rev: meta.rev ?? 0n,
    ackedClientSeq: meta.ackedClientSeq ?? 0n,
    payload: {
      case: 'stateUpdate',
      value: { update },
    },
  })
}

function liveCommandEvent(
  command: NonNullable<MessageInitShape<typeof WorkerLiveCommandSchema>['command']>,
  meta: { rev?: bigint, ackedClientSeq?: bigint } = {},
): WorkerPrivateEvent {
  return create(WorkerPrivateEventSchema, {
    rev: meta.rev ?? 0n,
    ackedClientSeq: meta.ackedClientSeq ?? 0n,
    payload: {
      case: 'command',
      value: { command },
    },
  })
}

function agentTitleEvent(agentId: string, title = 'T'): WorkerPrivateEvent {
  return stateUpdateEvent({
    case: 'agentState',
    value: { agentId, title },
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

  // The stream travels under the generated descriptor and sends the caller's
  // lane-scoped `worker-meta` client ID for `acked_client_seq` echoes.
  it('opens the stream on the worker\'s channel with laneClientId("worker-meta")', async () => {
    resetTabInstanceIdForTest('tab-inst-42')
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
    })
    await tick(0)

    expect(getOrOpenChannel).toHaveBeenCalledWith('w')
    expect(stream).toHaveBeenCalledOnce()
    expect(stream).toHaveBeenCalledWith('chan', WorkerPrivateService.method.watchWorkerPrivateEvents, {
      clientId: laneClientId('worker-meta'),
    })
    expect(laneClientId('worker-meta')).toBe('tab-inst-42:worker-meta')
    stop()
  })

  it('wakes one private wait and restarts the delay without retaining the old timer', async () => {
    const onRetryWaitChange = vi.fn()
    const subscription = openWorkerPrivateEventStream({
      workerId: 'w',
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
    const onConnectError = vi.fn()
    const sub = openWorkerPrivateEventStream({
      workerId: 'w',
      onRetryWaitChange: waiting,
      onConnectError,
    })
    sub.reconnectNow()
    opening.reject(new Error('lost'))
    await tick(249)
    expect(getOrOpenChannel).toHaveBeenCalledOnce()
    expect(waiting).toHaveBeenCalledExactlyOnceWith(true)
    expect(onConnectError).toHaveBeenCalledOnce()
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
    const seen: string[] = []
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onAgentState: e => seen.push(e.agentId),
    })
    await tick(0)
    streamAt(0).emitMessage(agentTitleEvent('tab-1'))
    streamAt(0).emitError(new Error('drop'))
    await tick(250)
    expect(stream).toHaveBeenCalledTimes(2)

    streamAt(1).emitMessage(agentTitleEvent('tab-2'))
    streamAt(1).emitError(new Error('drop'))
    await tick(499)
    expect(stream, 'the message did not restart the delay at 250ms').toHaveBeenCalledTimes(2)
    await tick(1)
    expect(stream).toHaveBeenCalledTimes(3)

    expect(seen).toEqual(['tab-1', 'tab-2'])
    stop()
  })

  it('teardown calls cancel on the stream handle (#337)', async () => {
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
    })
    await tick(0)
    expect(streamAt(0).cancel).toHaveBeenCalledTimes(0)
    stop()
    expect(streamAt(0).cancel).toHaveBeenCalledOnce()
  })

  it('teardown wakes a parked loop so it does not linger on a clean close with a live channel', async () => {
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
    })
    await tick(0)
    expect(stream).toHaveBeenCalledTimes(1)

    stop()
    await tick(10_000)
    expect(stream).toHaveBeenCalledTimes(1)
  })

  it('stops reconnecting after teardown', async () => {
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
    })
    await tick(0)
    expect(stream).toHaveBeenCalledTimes(1)

    streamAt(0).emitError(new Error('drop'))
    stop()
    await tick(10_000)
    expect(stream).toHaveBeenCalledTimes(1)
  })

  it('does not open a stream when torn down while the channel is still connecting', async () => {
    let resolveChannel: (id: string) => void = () => {}
    getOrOpenChannel.mockReset()
    getOrOpenChannel.mockReturnValue(new Promise<string>((res) => {
      resolveChannel = res
    }))

    const seen: string[] = []
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onAgentState: e => seen.push(e.agentId),
    })
    await tick(0)
    expect(stream).toHaveBeenCalledTimes(0)

    stop()
    resolveChannel('chan')
    await tick(0)

    expect(stream).toHaveBeenCalledTimes(0)
    expect(removeStreamListener).not.toHaveBeenCalled()
    expect(seen).toEqual([])
  })
})

describe('openWorkerPrivateEventStream Option 1b state updates and live commands', () => {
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

  it('surfaces a notification with the tab that sent it and handles notification clears', async () => {
    const onUserNotification = vi.fn()
    const onUserNotificationCleared = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onUserNotification,
      onUserNotificationCleared,
    })
    await tick(0)

    streams[0]!.emitMessage(liveCommandEvent({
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
    }, { rev: 5n, ackedClientSeq: 2n }))
    expect(onUserNotification).toHaveBeenCalledExactlyOnceWith(
      {
        id: 'notice',
        title: 'Tests passed',
        body: 'All 42',
        sourceTabId: 'a1',
        destination: expect.objectContaining({
          target: { case: 'workspaceId', value: 'workspace-1' },
        }),
      },
      { rev: 5n, ackedClientSeq: 2n },
    )
    streams[0]!.emitMessage(stateUpdateEvent({
      case: 'userNotificationCleared',
      value: { id: 'notice' },
    }, { rev: 6n, ackedClientSeq: 2n }))
    expect(onUserNotificationCleared).toHaveBeenCalledExactlyOnceWith('notice', { rev: 6n, ackedClientSeq: 2n })
    stop()
  })

  it('surfaces a reveal command', async () => {
    const onTabRevealCommand = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRevealCommand,
    })
    await tick(0)

    streams[0]!.emitMessage(liveCommandEvent({
      case: 'tabRevealCommand',
      value: { tabId: 'a1' },
    }, { rev: 3n, ackedClientSeq: 1n }))
    expect(onTabRevealCommand).toHaveBeenCalledExactlyOnceWith({ tabId: 'a1' }, { rev: 3n, ackedClientSeq: 1n })
    stop()
  })

  it('decodes a status, and reads an absent one as a clear', async () => {
    const onTabStatusChanged = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabStatusChanged,
    })
    await tick(0)

    streams[0]!.emitMessage(stateUpdateEvent({
      case: 'tabStatusChanged',
      value: {
        tabId: 'a1',
        status: { text: 'Migrating rows', progressPercent: 40, tone: TabStatusTone.ERROR },
      },
    }))
    streams[0]!.emitMessage(stateUpdateEvent({
      case: 'tabStatusChanged',
      value: { tabId: 'a1' },
    }))

    expect(onTabStatusChanged.mock.calls).toEqual([
      [
        {
          tabId: 'a1',
          status: { text: 'Migrating rows', progressPercent: 40, tone: 'error' },
        },
        { rev: 0n, ackedClientSeq: 0n },
      ],
      [
        { tabId: 'a1', status: undefined },
        { rev: 0n, ackedClientSeq: 0n },
      ],
    ])
    stop()
  })

  it('forwards the outcome of a tab close with its close id', async () => {
    const onTabCloseFinished = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabCloseFinished,
    })
    await tick(0)

    streams[0]!.emitMessage(stateUpdateEvent({
      case: 'tabCloseFinished',
      value: {
        tab: { tabType: TabType.AGENT, tabId: 'a1' },
        closeId: 'close-1',
        outcome: { teardownState: TabTeardownState.CONFIRMED, worktreeRemoval: WorktreeRemovalOutcome.REMOVED },
      },
    }))
    // An event without its tab or its outcome states no close.
    streams[0]!.emitMessage(stateUpdateEvent({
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
      onTabTunnelsChanged,
    })
    await tick(0)

    streams[0]!.emitMessage(stateUpdateEvent({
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

    expect(onTabTunnelsChanged).toHaveBeenCalledExactlyOnceWith(
      [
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
      { rev: 0n, ackedClientSeq: 0n },
    )
    stop()
  })

  it('forwards an empty tab tunnel list', async () => {
    const onTabTunnelsChanged = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabTunnelsChanged,
    })
    await tick(0)

    streams[0]!.emitMessage(stateUpdateEvent({ case: 'tabTunnelsChanged', value: {} }))

    expect(onTabTunnelsChanged).toHaveBeenCalledExactlyOnceWith([], { rev: 0n, ackedClientSeq: 0n })
    stop()
  })

  it('ignores a tab tunnel list without a callback', async () => {
    const capture = captureLoggerOutput()
    try {
      const onTabRevealCommand = vi.fn()
      const { close: stop } = openWorkerPrivateEventStream({
        workerId: 'w',
        onTabRevealCommand,
      })
      await tick(0)

      expect(() => streams[0]!.emitMessage(stateUpdateEvent({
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

      expect(capture.messages('warn', 'workerPrivateEvents')).toEqual([])

      streams[0]!.emitMessage(liveCommandEvent({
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

  it('reports each new stream before its first event', async () => {
    const order: string[] = []
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onSubscribed: () => order.push('subscribed'),
      onTabStatusChanged: evt => order.push(`status ${evt.tabId}`),
    })
    await tick(0)
    streams[0]!.emitMessage(stateUpdateEvent({
      case: 'tabStatusChanged',
      value: {
        tabId: 'a1',
        status: { text: 'x' },
      },
    }))

    streams[0]!.emitError(new Error('drop'))
    await tick(250)
    expect(streams).toHaveLength(2)
    streams[1]!.emitMessage(stateUpdateEvent({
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

  it('keeps the stream when the subscribe callback throws', async () => {
    const onTabRevealCommand = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onSubscribed: () => {
        throw new Error('boom')
      },
      onTabRevealCommand,
    })
    await tick(0)

    streams[0]!.emitMessage(liveCommandEvent({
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
      onSshHostsChanged,
    })
    await tick(0)

    streams[0]!.emitMessage(stateUpdateEvent({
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

    streams[0]!.emitMessage(stateUpdateEvent({
      case: 'sshHostsChanged',
      value: { hosts: [] },
    }))
    expect(onSshHostsChanged).toHaveBeenCalledTimes(2)
    expect(onSshHostsChanged.mock.calls[1]![0]).toEqual([])
    stop()
  })

  it('decodes all Option 1b WorkerStateUpdate and WorkerLiveCommand variants with rev and ackedClientSeq', async () => {
    const onBootstrapComplete = vi.fn()
    const onWorkerIdentity = vi.fn()
    const onAgentState = vi.fn()
    const onAgentRemoved = vi.fn()
    const onTerminalState = vi.fn()
    const onTerminalRemoved = vi.fn()
    const onAgentControls = vi.fn()
    const onTabAttention = vi.fn()
    const onGitRepo = vi.fn()
    const onAgentInputQueueRevision = vi.fn()
    const onArtifactHistoryChanged = vi.fn()
    const onQuakePanelCommand = vi.fn()
    const onAgentTurnEnd = vi.fn()
    const onAgentInputReplyChanged = vi.fn()
    const onTerminalSignal = vi.fn()
    const onEventMeta = vi.fn()

    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w-1',
      onBootstrapComplete,
      onWorkerIdentity,
      onAgentState,
      onAgentRemoved,
      onTerminalState,
      onTerminalRemoved,
      onAgentControls,
      onTabAttention,
      onGitRepo,
      onAgentInputQueueRevision,
      onArtifactHistoryChanged,
      onQuakePanelCommand,
      onAgentTurnEnd,
      onAgentInputReplyChanged,
      onTerminalSignal,
      onEventMeta,
    })
    await tick(0)

    const s = streams[0]!
    s.emitMessage(stateUpdateEvent({
      case: 'workerIdentity',
      value: { name: 'Build Box' },
    }, { rev: 1n, ackedClientSeq: 0n }))
    s.emitMessage(stateUpdateEvent({
      case: 'agentState',
      value: { agentId: 'a1', title: 'Agent 1', settleSeq: 3n },
    }, { rev: 2n, ackedClientSeq: 1n }))
    s.emitMessage(stateUpdateEvent({
      case: 'agentRemoved',
      value: { agentId: 'a1' },
    }, { rev: 3n, ackedClientSeq: 1n }))
    s.emitMessage(stateUpdateEvent({
      case: 'terminalState',
      value: { terminalId: 't1', title: 'Term 1' },
    }, { rev: 4n, ackedClientSeq: 2n }))
    s.emitMessage(stateUpdateEvent({
      case: 'terminalRemoved',
      value: { terminalId: 't1', isQuake: false },
    }, { rev: 5n, ackedClientSeq: 2n }))
    s.emitMessage(stateUpdateEvent({
      case: 'agentControls',
      value: { agentId: 'a2', requests: [] },
    }, { rev: 6n, ackedClientSeq: 2n }))
    s.emitMessage(stateUpdateEvent({
      case: 'tabAttention',
      value: {
        tab: { tabType: TabType.AGENT, tabId: 'a2' },
        attentionSeq: 4n,
        ackSeq: 1n,
        kind: TabAttentionKind.COMPLETED,
        occurredAtMs: 123456n,
      },
    }, { rev: 7n, ackedClientSeq: 2n }))
    s.emitMessage(stateUpdateEvent({
      case: 'gitRepo',
      value: {
        toplevel: '/repo',
        status: { toplevel: '/repo', branch: 'main' },
      },
    }, { rev: 8n, ackedClientSeq: 2n }))
    s.emitMessage(stateUpdateEvent({
      case: 'agentInputQueueRevision',
      value: { agentId: 'a2', revision: 9n },
    }, { rev: 9n, ackedClientSeq: 2n }))
    s.emitMessage(stateUpdateEvent({ case: 'artifactRevisionSubscriptionReady', value: {} }, { rev: 10n, ackedClientSeq: 2n }))
    s.emitMessage(stateUpdateEvent({
      case: 'bootstrapComplete',
      value: { workerBootId: 'boot-1' },
    }, { rev: 11n, ackedClientSeq: 3n }))

    s.emitMessage(liveCommandEvent({
      case: 'quakePanelCommand',
      value: { workingDir: '/repo', action: QuakePanelAction.TOGGLE },
    }, { rev: 12n, ackedClientSeq: 3n }))
    s.emitMessage(liveCommandEvent({
      case: 'artifactRevisionsChanged',
      value: { artifactId: 'art-1' },
    }, { rev: 13n, ackedClientSeq: 3n }))
    s.emitMessage(liveCommandEvent({
      case: 'agentTurnEnd',
      value: { agentId: 'a2' },
    }, { rev: 14n, ackedClientSeq: 3n }))
    s.emitMessage(liveCommandEvent({
      case: 'agentInputReplyChanged',
      value: { agentId: 'a2' },
    }, { rev: 15n, ackedClientSeq: 3n }))
    s.emitMessage(liveCommandEvent({
      case: 'terminalSignal',
      value: {
        terminalId: 't2',
        isQuake: false,
        signal: { case: 'bell', value: {} },
      },
    }, { rev: 16n, ackedClientSeq: 3n }))

    expect(onWorkerIdentity).toHaveBeenCalledWith(expect.objectContaining({ name: 'Build Box' }), { rev: 1n, ackedClientSeq: 0n })
    expect(onAgentState).toHaveBeenCalledWith(expect.objectContaining({ agentId: 'a1', title: 'Agent 1', settleSeq: 3n }), { rev: 2n, ackedClientSeq: 1n })
    expect(onAgentRemoved).toHaveBeenCalledWith(expect.objectContaining({ agentId: 'a1' }), { rev: 3n, ackedClientSeq: 1n })
    expect(onTerminalState).toHaveBeenCalledWith(expect.objectContaining({ terminalId: 't1', title: 'Term 1' }), { rev: 4n, ackedClientSeq: 2n })
    expect(onTerminalRemoved).toHaveBeenCalledWith(expect.objectContaining({ terminalId: 't1', isQuake: false }), { rev: 5n, ackedClientSeq: 2n })
    expect(onAgentControls).toHaveBeenCalledWith(expect.objectContaining({ agentId: 'a2', requests: [] }), { rev: 6n, ackedClientSeq: 2n })
    expect(onTabAttention).toHaveBeenCalledWith(expect.objectContaining({ attentionSeq: 4n, ackSeq: 1n, kind: TabAttentionKind.COMPLETED }), { rev: 7n, ackedClientSeq: 2n })
    expect(onGitRepo).toHaveBeenCalledWith(expect.objectContaining({ toplevel: '/repo' }), { rev: 8n, ackedClientSeq: 2n })
    expect(onAgentInputQueueRevision).toHaveBeenCalledWith(expect.objectContaining({ agentId: 'a2', revision: 9n }), { rev: 9n, ackedClientSeq: 2n })
    expect(onArtifactHistoryChanged.mock.calls).toEqual([
      [
        undefined,
        { rev: 10n, ackedClientSeq: 2n },
      ],
      [
        'art-1',
        { rev: 13n, ackedClientSeq: 3n },
      ],
    ])
    expect(onBootstrapComplete).toHaveBeenCalledWith(expect.objectContaining({ workerBootId: 'boot-1' }), { rev: 11n, ackedClientSeq: 3n })
    expect(onQuakePanelCommand).toHaveBeenCalledWith({ workingDir: '/repo', action: QuakePanelAction.TOGGLE }, { rev: 12n, ackedClientSeq: 3n })
    expect(onAgentTurnEnd).toHaveBeenCalledWith(expect.objectContaining({ agentId: 'a2' }), { rev: 14n, ackedClientSeq: 3n })
    expect(onAgentInputReplyChanged).toHaveBeenCalledWith(expect.objectContaining({ agentId: 'a2' }), { rev: 15n, ackedClientSeq: 3n })
    expect(onTerminalSignal).toHaveBeenCalledWith(expect.objectContaining({ terminalId: 't2', isQuake: false }), { rev: 16n, ackedClientSeq: 3n })
    expect(onEventMeta).toHaveBeenCalledTimes(16)
    stop()
  })
})

describe('createWorkerMetaSyncRegistry', () => {
  it('suppresses stale echo flicker during in-flight renames and requeues on workerBootId change', async () => {
    const sent: Array<{ workerId: string, clientSeq: number, cmd: unknown }> = []
    let releaseFirst!: () => void
    let callIndex = 0
    const registry = createWorkerMetaSyncRegistry({
      send: async (workerId, entries) => {
        for (const e of entries)
          sent.push({ workerId, clientSeq: e.clientSeq, cmd: e.cmd })
        callIndex++
        if (callIndex === 1) {
          await new Promise<void>((resolve) => {
            releaseFirst = resolve
          })
        }
        return entries.map(() => ({ kind: 'committed' as const, value: 'New Title' }))
      },
    })

    // Seed initial confirmed state + bootId.
    registry.applyAuthoritative('w1', {
      agentTitle: { agentId: 'a1', title: 'Old Title' },
    }, 0n, { bootId: 'boot-1' })

    // Queue optimistic rename (clientSeq 1).
    const commitPromise = registry.engineFor('w1').commit({ kind: 'renameAgent', agentId: 'a1', title: 'New Title' })
    expect(registry.speculativeAgentTitle('w1', 'a1')).toBe('New Title')

    // Stale server frame with ackedClientSeq 0 still keeps optimistic title.
    const specBeforeAck = registry.applyAuthoritative('w1', {
      agentTitle: { agentId: 'a1', title: 'Old Title' },
    }, 0n)
    expect(specBeforeAck.agentTitles.a1).toBe('New Title')

    // Worker restarts with a new bootId while command 1 is still unsettled -> re-queued with clientSeq 2.
    registry.applyAuthoritative('w1', {
      agentTitle: { agentId: 'a1', title: 'Old Title' },
    }, 0n, { bootId: 'boot-2' })
    expect(registry.speculativeAgentTitle('w1', 'a1')).toBe('New Title')
    await vi.waitFor(() => expect(sent).toHaveLength(2))
    expect(sent[1]!.clientSeq).toBe(2)

    // Confirmed echo with ackedClientSeq 2 settles the overlay.
    const specAfterAck = registry.applyAuthoritative('w1', {
      agentTitle: { agentId: 'a1', title: 'New Title' },
    }, 2n)
    expect(specAfterAck.agentTitles.a1).toBe('New Title')
    expect(registry.engineFor('w1').pendingCount()).toBe(0)

    releaseFirst()
    await commitPromise
    registry.resetAll()
  })
})
