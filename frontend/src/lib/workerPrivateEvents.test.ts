import type { MessageInitShape } from '@bufbuild/protobuf'
import type { FatalCloseInfo } from './wsCloseCodes'
import type { WorkerLiveCommandSchema, WorkerPrivateEvent, WorkerStateBatchSchema, WorkerStateUpdateSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { create, toBinary } from '@bufbuild/protobuf'
import { createMemo, createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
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
    call: vi.fn(),
    closeChannel: vi.fn(),
    removeStreamListener: vi.fn(),
  },
}))

const { channelManager } = await import('~/api/workerRpc')
const { openWorkerPrivateEventStream } = await import('./workerPrivateEvents')

interface FakeStream {
  requestId: string
  cancel: ReturnType<typeof vi.fn>
  emitMessage: (event: WorkerPrivateEvent, bytes?: number) => void
  emitError: (err: Error) => void
  emitEnd: () => void
}

let nextReq = 0

function makeFakeStream(): { handle: unknown, control: FakeStream } {
  let onMsg: ((event: WorkerPrivateEvent, bytes: number) => void) | undefined
  let onEnd: (() => void) | undefined
  let onErr: ((err: Error) => void) | undefined
  const requestId = `req-${nextReq++}`
  const cancel = vi.fn()
  const handle = {
    requestId,
    cancel,
    onMessage: (cb: (event: WorkerPrivateEvent, bytes: number) => void) => { onMsg = cb },
    onEnd: (cb: () => void) => { onEnd = cb },
    onError: (cb: (err: Error) => void) => { onErr = cb },
  }
  return {
    handle,
    control: {
      requestId,
      cancel,
      emitMessage: (event, bytes) => onMsg?.(event, bytes ?? toBinary(WorkerPrivateEventSchema, event).length),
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

function snapshotBatch(value: MessageInitShape<typeof WorkerStateBatchSchema> = { baseCheckpointId: '' }, rev = 0n) {
  return create(WorkerPrivateEventSchema, { rev, payload: { case: 'stateBatch', value } })
}

function titleBatch(ids: string[], first = true) {
  return snapshotBatch({
    ...(first ? { baseCheckpointId: '', catalogs: [{ provider: 1 }] } : {}),
    updates: ids.map(agentId => ({ update: { case: 'agentState', value: { agentId, title: agentId, provider: 1 } } })),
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
  const call = vi.mocked(channelManager.call)
  const closeChannel = vi.mocked(channelManager.closeChannel)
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
    call.mockReset()
    closeChannel.mockReset()
    removeStreamListener.mockReset()
    getOrOpenChannel.mockResolvedValue('chan')
    call.mockResolvedValue(new Uint8Array())
    closeChannel.mockResolvedValue(undefined)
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

  it('updates reactive consumers once per bootstrap burst and delivers live changes immediately', async () => {
    const [title, setTitle] = createSignal('old')
    const observed: string[] = []
    const dispose = createRoot((dispose) => {
      createMemo(() => observed.push(title()))
      return dispose
    })
    const onEventMeta = vi.fn()
    const delivered: string[] = []
    const subscription = openWorkerPrivateEventStream({
      workerId: 'w',
      onEventMeta,
      onSnapshotStart: () => setTitle(''),
      onAgentState: (evt) => {
        delivered.push(evt.agentId)
        setTitle(evt.title)
      },
      onBootstrapComplete: () => delivered.push('complete'),
    })
    try {
      await tick(0)
      const stream = streamAt(0)
      for (let i = 0; i < 1000; i += 128)
        stream.emitMessage(titleBatch(Array.from({ length: Math.min(128, 1000 - i) }, (_, j) => String(i + j)), i === 0))
      expect(onEventMeta).toHaveBeenCalledTimes(8)
      stream.emitMessage(stateUpdateEvent({ case: 'bootstrapComplete', value: {} }))
      expect(delivered).toEqual([...Array.from({ length: 1000 }, (_, i) => String(i)), 'complete'])
      expect(observed).toEqual(['old', '127', '255', '383', '511', '639', '767', '895', '999'])
      stream.emitMessage(agentTitleEvent('1', 'live'))
      expect(observed.at(-1)).toBe('live')
    }
    finally {
      subscription.close()
      dispose()
    }
  })

  it.each(['resume', 'close', 'overflow', 'end', 'error'])('orders queued batches before commands on %s', async (mode) => {
    const seen: string[] = []
    const held = deferred<void>()
    vi.stubGlobal('scheduler', { yield: () => held.promise })
    const subscription = openWorkerPrivateEventStream({
      workerId: 'w',
      onAgentState: evt => seen.push(evt.agentId),
      onBootstrapComplete: () => seen.push('complete'),
      onTabRevealCommand: evt => seen.push(`reveal ${evt.tabId}`),
    })
    try {
      await tick(10)
      const stream = streamAt(0)
      stream.emitMessage(titleBatch(['one']))
      stream.emitMessage(titleBatch(['two'], false), mode === 'overflow' ? 70_000_000 : 50)
      stream.emitMessage(stateUpdateEvent({ case: 'bootstrapComplete', value: {} }))
      stream.emitMessage(liveCommandEvent({ case: 'tabRevealCommand', value: { tabId: 'two' } }))
      expect(seen).toEqual(['one'])
      if (mode === 'error')
        stream.emitError(new Error('transport lost'))
      if (mode === 'end')
        stream.emitEnd()
      if (mode === 'close')
        subscription.close()
      if (mode === 'overflow')
        expect(stream.cancel).toHaveBeenCalledOnce()
      await tick(15_001)
      held.resolve()
      await tick(0)
      expect(seen).toEqual((mode === 'resume' || mode === 'end' || mode === 'error') ? ['one', 'two', 'complete', 'reveal two'] : ['one'])
    }
    finally {
      vi.unstubAllGlobals()
      subscription.close()
    }
  })

  it.each(['owner', 'overflow'])('discards partial controls on %s mismatch', async (reason) => {
    const onAgentControls = vi.fn()
    const sub = openWorkerPrivateEventStream({ workerId: 'w', onAgentControls })
    try {
      await tick(0)
      const stream = streamAt(0)
      stream.emitMessage(snapshotBatch())
      const part = (agentId: string, moreRequests: boolean) => snapshotBatch({
        updates: [{ update: { case: 'agentControls', value: { agentId, requests: [{ requestId: agentId }], moreRequests } } }],
      })
      stream.emitMessage(part('a', true), 40_000_000)
      expect(stream.cancel).not.toHaveBeenCalled()
      if (reason === 'owner')
        stream.emitMessage(part('b', false))
      else
        stream.emitMessage(part('a', false), 40_000_000)
      expect(onAgentControls).not.toHaveBeenCalled()
      expect(stream.cancel).toHaveBeenCalledOnce()
    }
    finally {
      sub.close()
    }
  })

  it('applies split controls once after the final request', async () => {
    const onAgentControls = vi.fn()
    const sub = openWorkerPrivateEventStream({ workerId: 'w', onAgentControls })
    await tick(0)
    streamAt(0).emitMessage(snapshotBatch())
    for (const requestId of ['first', 'second', 'last']) {
      expect(onAgentControls).not.toHaveBeenCalled()
      streamAt(0).emitMessage(snapshotBatch({ updates: [{ update: {
        case: 'agentControls',
        value: { agentId: 'a', requests: [{ requestId }], moreRequests: requestId !== 'last' },
      } }] }))
    }
    expect(onAgentControls).toHaveBeenCalledOnce()
    expect(onAgentControls.mock.calls[0]![0]).toMatchObject({
      agentId: 'a',
      requests: [{ requestId: 'first' }, { requestId: 'second' }, { requestId: 'last' }],
      moreRequests: false,
    })
    sub.close()
  })

  it.each([
    ['incomplete controls', [snapshotBatch({ baseCheckpointId: '', updates: [{ update: { case: 'agentControls', value: { agentId: 'a', requests: [{}], moreRequests: true } } }] }), stateUpdateEvent({ case: 'bootstrapComplete', value: {} })]],
    ['empty controls part', [snapshotBatch({ baseCheckpointId: '', updates: [{ update: { case: 'agentControls', value: { agentId: 'a', moreRequests: true } } }] })]],
    ['invalid registration', [snapshotBatch({ baseCheckpointId: '', updates: [{ update: { case: 'tabPayloadRegistered', value: { tabId: 'x' } } }] })]],
    ['missing first marker', [snapshotBatch({})]],
    ['wrong base', [snapshotBatch({ baseCheckpointId: 'unknown' })]],
    ['repeated first marker', [snapshotBatch(), snapshotBatch()]],
    ['missing batch', [stateUpdateEvent({ case: 'bootstrapComplete', value: {} })]],
    ['missing catalog', [snapshotBatch(), titleBatch(['x'], false)]],
    ['duplicate catalog', [titleBatch(['x']), snapshotBatch({ catalogs: [{ provider: 1 }] })]],
    ['unknown update', [snapshotBatch({ baseCheckpointId: '', updates: [{}] })]],
    ['nested completion', [snapshotBatch({ baseCheckpointId: '', updates: [{ update: { case: 'bootstrapComplete', value: {} } }] })]],
    ['different revision', [snapshotBatch(), snapshotBatch({}, 1n)]],
    ['different ack', [snapshotBatch(), stateUpdateEvent({ case: 'bootstrapComplete', value: {} }, { ackedClientSeq: 1n })]],
    ['early command', [liveCommandEvent({ case: 'tabRevealCommand', value: {} })]],
    ['callback failure', [titleBatch(['first', 'throw', 'last'])]],
  ] as const)('restarts an invalid snapshot after %s', async (_, frames) => {
    const ready = vi.fn()
    const seen: string[] = []
    const subscription = openWorkerPrivateEventStream({
      workerId: 'w',
      onBootstrapComplete: ready,
      onAgentState: (level) => {
        if (level.agentId === 'throw')
          throw new Error('failed to apply')
        seen.push(level.agentId)
      },
    })
    await tick(0)
    for (const frame of frames)
      streamAt(0).emitMessage(frame)
    expect(streamAt(0).cancel).toHaveBeenCalledOnce()
    expect(ready).not.toHaveBeenCalled()
    expect(seen).not.toContain('last')
    await tick(250)
    expect(stream).toHaveBeenCalledTimes(2)
    subscription.close()
  })

  it.each(['subscription', 'catalog', 'apply', 'overflow', 'timeout'])('requires a full snapshot after a resumed %s failure', async (failure) => {
    const ready = vi.fn()
    const subscription = openWorkerPrivateEventStream({
      workerId: 'w',
      bootstrapTimeoutMs: 1000,
      onSubscribed: () => {
        if (failure === 'subscription' && streams.length === 2)
          throw new Error('cannot reset subscription')
      },
      onAgentState: () => {
        if (failure === 'apply')
          throw new Error('cannot apply state')
      },
      onBootstrapComplete: ready,
    })
    try {
      await tick(0)
      const checkpointId = 'T'.repeat(48)
      const workerBootId = 'B'.repeat(48)
      const barrier = stateUpdateEvent({ case: 'bootstrapComplete', value: { workerBootId, checkpointId } })
      streamAt(0).emitMessage(snapshotBatch())
      streamAt(0).emitMessage(barrier)
      streamAt(0).emitEnd()
      await tick(250)
      expect(stream.mock.calls[1]?.[2]).toMatchObject({ checkpointId, workerBootId })
      const resume = streamAt(1)
      resume.emitMessage(snapshotBatch({ baseCheckpointId: checkpointId, catalogs: failure === 'catalog' ? [] : [{ provider: 1 }] }))
      resume.emitMessage(titleBatch(['agent'], false), failure === 'overflow' ? 70_000_000 : 50)
      if (failure === 'timeout')
        await tick(1000)
      resume.emitMessage(barrier)
      expect(ready).toHaveBeenCalledOnce()
      expect(resume.cancel).toHaveBeenCalledOnce()
      await tick(500)
      expect(stream).toHaveBeenCalledTimes(3)
      const request = stream.mock.calls[2]![2]
      expect(request).not.toHaveProperty('checkpointId')
      expect(request).not.toHaveProperty('workerBootId')
    }
    finally {
      subscription.close()
    }
  })

  it('sends the retained checkpoint once and discards it after a partial response', async () => {
    const subscription = openWorkerPrivateEventStream({ workerId: 'w' })
    await tick(0)
    const checkpointId = 'T'.repeat(48)
    const workerBootId = 'B'.repeat(48)
    streamAt(0).emitMessage(snapshotBatch())
    streamAt(0).emitMessage(stateUpdateEvent({ case: 'bootstrapComplete', value: { workerBootId, checkpointId } }))
    streamAt(0).emitEnd()
    await tick(250)
    expect(stream.mock.calls[1]?.[2]).toMatchObject({ checkpointId, workerBootId })
    streamAt(1).emitMessage(snapshotBatch({ baseCheckpointId: checkpointId }))
    streamAt(1).emitEnd()
    streamAt(1).emitMessage(stateUpdateEvent({ case: 'bootstrapComplete', value: { workerBootId, checkpointId } }))
    await tick(500)
    expect(stream.mock.calls[2]?.[2]).not.toHaveProperty('checkpointId')
    subscription.close()
  })

  it('rejects a batch after completion', async () => {
    const sub = openWorkerPrivateEventStream({ workerId: 'w' })
    await tick(0)
    streamAt(0).emitMessage(snapshotBatch())
    streamAt(0).emitMessage(stateUpdateEvent({ case: 'bootstrapComplete', value: {} }))
    streamAt(0).emitMessage(snapshotBatch())
    expect(streamAt(0).cancel).toHaveBeenCalledOnce()
    sub.close()
  })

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
      batchSnapshot: true,
      priorityTabId: '',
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
    streamAt(0).emitMessage(titleBatch(['tab-1']))
    streamAt(0).emitError(new Error('drop'))
    await tick(250)
    expect(stream).toHaveBeenCalledTimes(2)

    streamAt(1).emitMessage(titleBatch(['tab-2']))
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

  it('times out and backs off when bootstrapComplete never arrives', async () => {
    const onBootstrapTimeout = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      bootstrapTimeoutMs: 15_000,
      onBootstrapTimeout,
    })
    try {
      await tick(0)
      expect(stream).toHaveBeenCalledTimes(1)

      await tick(14_999)
      expect(onBootstrapTimeout).not.toHaveBeenCalled()
      expect(streamAt(0).cancel).not.toHaveBeenCalled()

      await tick(1)
      expect(onBootstrapTimeout).toHaveBeenCalledTimes(1)
      expect(streamAt(0).cancel).toHaveBeenCalledOnce()

      // First retry waits 250ms.
      await tick(249)
      expect(stream).toHaveBeenCalledTimes(1)
      await tick(1)
      expect(stream).toHaveBeenCalledTimes(2)

      // A second bootstrap timeout must NOT reset backoff (15s > STREAM_HEALTHY_AFTER_MS):
      // the next retry must back off to 500ms instead of 250ms.
      await tick(15_000)
      expect(onBootstrapTimeout).toHaveBeenCalledTimes(2)
      await tick(499)
      expect(stream).toHaveBeenCalledTimes(2)
      await tick(1)
      expect(stream).toHaveBeenCalledTimes(3)
    }
    finally {
      stop()
    }
  })

  it('attaches stream listeners before invoking onSubscribed so a synchronous error resolves', async () => {
    const onDisconnected = vi.fn()
    let firedSync = false
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onSubscribed: () => {
        if (!firedSync) {
          firedSync = true
          streamAt(0).emitError(new Error('immediate failure'))
        }
      },
      onDisconnected,
    })
    try {
      await tick(0)
      expect(onDisconnected).toHaveBeenCalledTimes(1)
      await tick(250)
      expect(stream).toHaveBeenCalledTimes(2)
    }
    finally {
      stop()
    }
  })

  it('invokes onFatalExit when the loop stops due to fatalCloseInfo', async () => {
    const onFatalExit = vi.fn()
    const sub = openWorkerPrivateEventStream({
      workerId: 'w',
      onFatalExit,
    })
    try {
      await tick(0)
      vi.mocked(channelManager.fatalCloseInfo).mockReturnValue({ code: 1008, reason: 'too_many_connections' })
      streamAt(0).emitEnd()
      await tick(0)
      expect(onFatalExit).toHaveBeenCalledOnce()
    }
    finally {
      sub.close()
    }
  })
})

describe('openWorkerPrivateEventStream Option 1b state updates and live commands', () => {
  const getOrOpenChannel = vi.mocked(channelManager.getOrOpenChannel)
  const stream = vi.mocked(channelManager.stream)
  const call = vi.mocked(channelManager.call)
  const closeChannel = vi.mocked(channelManager.closeChannel)
  let streams: FakeStream[]

  beforeEach(() => {
    vi.useFakeTimers()
    vi.spyOn(Math, 'random').mockReturnValue(0.5)
    streams = []
    getOrOpenChannel.mockReset()
    stream.mockReset()
    call.mockReset()
    closeChannel.mockReset()
    getOrOpenChannel.mockResolvedValue('chan')
    call.mockResolvedValue(new Uint8Array())
    closeChannel.mockResolvedValue(undefined)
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

  async function completeBootstrap() {
    await tick(0)
    streams[0]!.emitMessage(snapshotBatch())
    streams[0]!.emitMessage(stateUpdateEvent({ case: 'bootstrapComplete', value: {} }))
  }

  it('surfaces a notification with the tab that sent it and handles notification clears', async () => {
    const onUserNotification = vi.fn()
    const onUserNotificationCleared = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onUserNotification,
      onUserNotificationCleared,
    })
    await completeBootstrap()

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

  it('routes browserProfilesChanged and notificationChannelsChanged invalidations', async () => {
    const onBrowserProfilesChanged = vi.fn()
    const onNotificationChannelsChanged = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onBrowserProfilesChanged,
      onNotificationChannelsChanged,
    })
    await completeBootstrap()

    streams[0]!.emitMessage(stateUpdateEvent({
      case: 'browserProfilesChanged',
      value: {},
    }, { rev: 7n, ackedClientSeq: 3n }))
    streams[0]!.emitMessage(stateUpdateEvent({
      case: 'notificationChannelsChanged',
      value: {},
    }, { rev: 8n, ackedClientSeq: 3n }))

    expect(onBrowserProfilesChanged).toHaveBeenCalledExactlyOnceWith({ rev: 7n, ackedClientSeq: 3n })
    expect(onNotificationChannelsChanged).toHaveBeenCalledExactlyOnceWith({ rev: 8n, ackedClientSeq: 3n })
    stop()
  })

  it('hands over an artifact payload with the details that the Worker sent beside it', async () => {
    const onTabPayloadRegistered = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({ workerId: 'w', onTabPayloadRegistered })
    await completeBootstrap()
    const artifact = {
      ref: { artifactId: 'a1', revisionId: 'r1' },
      source: {
        reference: { case: 'tabId' as const, value: 'viewer' },
      },
    }
    streams[0]!.emitMessage(stateUpdateEvent({
      case: 'tabPayloadRegistered',
      value: {
        tabId: 'viewer',
        payload: {
          kind: { case: 'artifact', value: artifact },
        },
        artifactDetails: { title: 'Rollout plan', ordinal: 2n, originAgentId: 'agent-1' },
      },
    }))
    expect(onTabPayloadRegistered).toHaveBeenCalledOnce()
    expect(onTabPayloadRegistered.mock.calls[0]![0]).toMatchObject({
      tabId: 'viewer',
      payload: {
        kind: 'artifact',
        address: artifact,
        details: { title: 'Rollout plan', ordinal: 2n, originAgentId: 'agent-1' },
      },
    })
    stop()
  })

  it('hands over an artifact group payload with its own details', async () => {
    const onTabPayloadRegistered = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({ workerId: 'w', onTabPayloadRegistered })
    await completeBootstrap()
    const group = {
      ref: { groupId: 'g1' },
      source: { reference: { case: 'tabId' as const, value: 'viewer' } },
    }
    streams[0]!.emitMessage(stateUpdateEvent({
      case: 'tabPayloadRegistered',
      value: {
        tabId: 'viewer',
        payload: { kind: { case: 'artifactGroup', value: group } },
        artifactGroupDetails: { title: 'Checkout', itemCount: 6, originAgentId: 'agent-1' },
      },
    }))
    expect(onTabPayloadRegistered.mock.calls[0]![0]).toMatchObject({
      tabId: 'viewer',
      payload: { kind: 'artifactGroup', address: group, details: { title: 'Checkout', itemCount: 6 } },
    })
    stop()
  })

  it('surfaces a reveal command', async () => {
    const onTabRevealCommand = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabRevealCommand,
    })
    await completeBootstrap()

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
    await completeBootstrap()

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
    await completeBootstrap()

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
    await completeBootstrap()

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

  it('forwards where the account store stands', async () => {
    const onAccountStore = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({ workerId: 'w', onAccountStore })
    await completeBootstrap()

    streams[0]!.emitMessage(stateUpdateEvent({ case: 'accountStore', value: { status: AccountStoreStatus.READY, position: 7n } }))

    expect(onAccountStore).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ status: AccountStoreStatus.READY, position: 7n }),
      { rev: 0n, ackedClientSeq: 0n },
    )
    stop()
  })

  it('forwards each Automation, its end, and the signal about its runs', async () => {
    const [onAutomation, onAutomationRemoved, onAutomationRunsChanged] = [vi.fn(), vi.fn(), vi.fn()]
    const { close: stop } = openWorkerPrivateEventStream({ workerId: 'w', onAutomation, onAutomationRemoved, onAutomationRunsChanged })
    await completeBootstrap()

    const meta = { rev: 0n, ackedClientSeq: 0n }
    streams[0]!.emitMessage(stateUpdateEvent({ case: 'automation', value: { automationId: 'a-1', name: 'Disk space' } }))
    expect(onAutomation).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ automationId: 'a-1', name: 'Disk space' }), meta)
    streams[0]!.emitMessage(stateUpdateEvent({ case: 'automationRunsChanged', value: { automationId: 'a-1' } }))
    expect(onAutomationRunsChanged).toHaveBeenCalledExactlyOnceWith('a-1', meta)
    streams[0]!.emitMessage(stateUpdateEvent({ case: 'automationRemoved', value: { automationId: 'a-1' } }))
    expect(onAutomationRemoved).toHaveBeenCalledExactlyOnceWith('a-1', meta)
    stop()
  })

  it('forwards an empty tab tunnel list', async () => {
    const onTabTunnelsChanged = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onTabTunnelsChanged,
    })
    await completeBootstrap()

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
      await completeBootstrap()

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
    await completeBootstrap()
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
    streams[1]!.emitMessage(snapshotBatch())
    streams[1]!.emitMessage(stateUpdateEvent({ case: 'bootstrapComplete', value: {} }))
    streams[1]!.emitMessage(stateUpdateEvent({
      case: 'tabStatusChanged',
      value: {
        tabId: 'a2',
        status: { text: 'y' },
      },
    }))

    await tick(50)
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
    await completeBootstrap()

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
    await completeBootstrap()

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
    const onReviewChanged = vi.fn()
    const onSideChatChanged = vi.fn()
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
      onReviewChanged,
      onSideChatChanged,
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
    s.emitMessage(snapshotBatch())
    s.emitMessage(stateUpdateEvent({ case: 'bootstrapComplete', value: { workerBootId: 'boot-1' } }))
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

    s.emitMessage(liveCommandEvent({
      case: 'quakePanelCommand',
      value: { workingDir: '/repo', action: QuakePanelAction.TOGGLE },
    }, { rev: 12n, ackedClientSeq: 3n }))
    s.emitMessage(liveCommandEvent({
      case: 'artifactRevisionsChanged',
      value: { artifactIds: ['art-1'], groupId: 'group-1' },
    }, { rev: 13n, ackedClientSeq: 3n }))
    s.emitMessage(liveCommandEvent({
      case: 'artifactRevisionsChanged',
      value: { groupId: 'group-1' },
    }, { rev: 13n, ackedClientSeq: 3n }))
    s.emitMessage(liveCommandEvent({
      case: 'artifactRevisionsChanged',
      value: {},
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

    s.emitMessage(stateUpdateEvent({
      case: 'reviewChanged',
      value: { repoRoot: '/repo', branch: 'feat' },
    }, { rev: 17n, ackedClientSeq: 3n }))

    s.emitMessage(stateUpdateEvent({
      case: 'sideChatChanged',
      value: { chatId: 'chat-1', workspaceId: 'ws-1', deleted: true },
    }, { rev: 18n, ackedClientSeq: 3n }))

    expect(onSideChatChanged).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ chatId: 'chat-1', deleted: true }), { rev: 18n, ackedClientSeq: 3n })
    expect(onReviewChanged).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ repoRoot: '/repo', branch: 'feat' }), { rev: 17n, ackedClientSeq: 3n })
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
        { artifactIds: ['art-1'], groupId: 'group-1' },
        { rev: 13n, ackedClientSeq: 3n },
      ],
      [
        { artifactIds: [], groupId: 'group-1' },
        { rev: 13n, ackedClientSeq: 3n },
      ],
    ])
    expect(onBootstrapComplete).toHaveBeenCalledWith(expect.objectContaining({ workerBootId: 'boot-1' }), { rev: 0n, ackedClientSeq: 0n })
    expect(onQuakePanelCommand).toHaveBeenCalledWith({ workingDir: '/repo', action: QuakePanelAction.TOGGLE }, { rev: 12n, ackedClientSeq: 3n })
    expect(onAgentTurnEnd).toHaveBeenCalledWith(expect.objectContaining({ agentId: 'a2' }), { rev: 14n, ackedClientSeq: 3n })
    expect(onAgentInputReplyChanged).toHaveBeenCalledWith(expect.objectContaining({ agentId: 'a2' }), { rev: 15n, ackedClientSeq: 3n })
    expect(onTerminalSignal).toHaveBeenCalledWith(expect.objectContaining({ terminalId: 't2', isQuake: false }), { rev: 16n, ackedClientSeq: 3n })
    expect(onEventMeta).toHaveBeenCalledTimes(21)
    stop()
  })

  it('cancels an active stalled retry attempt when reconnectNow is called during the stall window', async () => {
    const onBootstrapTimeout = vi.fn()
    const sub = openWorkerPrivateEventStream({
      workerId: 'w',
      bootstrapTimeoutMs: 5_000,
      onBootstrapTimeout,
    })
    await tick(0)
    expect(streams).toHaveLength(1)

    // First attempt stalls at bootstrapTimeoutMs -> enters stalled state and schedules backoff (~250ms).
    await vi.advanceTimersByTimeAsync(5_000)
    expect(onBootstrapTimeout).toHaveBeenCalledOnce()

    // Backoff finishes and opens attempt #2, which is now hanging inside its 5_000ms stall window.
    await vi.advanceTimersByTimeAsync(1_000)
    expect(streams).toHaveLength(2)
    expect(streams[1]!.cancel).not.toHaveBeenCalled()

    // Clicking Retry while attempt #2 is hanging in its 5_000ms stall window must
    // immediately cancel attempt #2 and open attempt #3 without waiting for timeout/backoff.
    sub.reconnectNow()
    await tick(0)
    expect(streams[1]!.cancel).toHaveBeenCalledOnce()
    expect(streams).toHaveLength(3)
    sub.close()
  })

  it('keeps the E2EE channel open when the post-timeout Ping probe succeeds, and closes it when Ping fails', async () => {
    // 1. Healthy ping -> channel stays open so sibling streams are undisturbed.
    call.mockResolvedValueOnce(new Uint8Array())
    const subHealthy = openWorkerPrivateEventStream({
      workerId: 'w-healthy',
      bootstrapTimeoutMs: 5_000,
      bootstrapPingTimeoutMs: 1_000,
    })
    await tick(0)
    await vi.advanceTimersByTimeAsync(5_000)
    expect(call).toHaveBeenCalledWith(
      'chan',
      '/leapmux.v1.WorkerSystemService/Ping',
      expect.any(Uint8Array),
      undefined,
      expect.any(AbortSignal),
    )
    expect(closeChannel).not.toHaveBeenCalled()
    subHealthy.close()

    // 2. Failing ping -> channel is closed before reconnecting so a wedged channel recovers.
    call.mockRejectedValueOnce(new Error('channel dead'))
    const subWedged = openWorkerPrivateEventStream({
      workerId: 'w-wedged',
      bootstrapTimeoutMs: 5_000,
      bootstrapPingTimeoutMs: 1_000,
    })
    await tick(0)
    await vi.advanceTimersByTimeAsync(5_000)
    expect(closeChannel).toHaveBeenCalledExactlyOnceWith('chan')
    subWedged.close()

    // 3. Hung ping exceeding bootstrapPingTimeoutMs -> aborts probe and closes channel.
    closeChannel.mockClear()
    call.mockImplementationOnce((_ch, _method, _payload, _wait, signal) => new Promise((_resolve, reject) => {
      signal?.addEventListener('abort', () => reject(new Error('aborted')))
    }))
    const subTimeout = openWorkerPrivateEventStream({
      workerId: 'w-ping-timeout',
      bootstrapTimeoutMs: 5_000,
      bootstrapPingTimeoutMs: 1_000,
    })
    await tick(0)
    await vi.advanceTimersByTimeAsync(5_000)
    expect(closeChannel).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1_000)
    expect(closeChannel).toHaveBeenCalledExactlyOnceWith('chan')
    subTimeout.close()

    // 4. Closing the subscription while ping is in flight aborts the probe without closing the channel.
    closeChannel.mockClear()
    call.mockImplementationOnce((_ch, _method, _payload, _wait, signal) => new Promise((_resolve, reject) => {
      signal?.addEventListener('abort', () => reject(new Error('aborted')))
    }))
    const subStopped = openWorkerPrivateEventStream({
      workerId: 'w-stopped',
      bootstrapTimeoutMs: 5_000,
      bootstrapPingTimeoutMs: 1_000,
    })
    await tick(0)
    await vi.advanceTimersByTimeAsync(5_000)
    subStopped.close()
    await tick(0)
    expect(closeChannel).not.toHaveBeenCalled()
  })

  it('dispatches agentCommandsRevision for agent-scoped and worker-wide pulses', async () => {
    const onAgentCommandsRevision = vi.fn()
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w',
      onAgentCommandsRevision,
    })
    await completeBootstrap()

    streams[0]!.emitMessage(stateUpdateEvent({
      case: 'agentCommandsRevision',
      value: { agentId: 'a1', revision: 4n },
    }, { rev: 10n, ackedClientSeq: 1n }))
    streams[0]!.emitMessage(stateUpdateEvent({
      case: 'agentCommandsRevision',
      value: { agentId: '', revision: 5n },
    }, { rev: 11n, ackedClientSeq: 1n }))

    expect(onAgentCommandsRevision).toHaveBeenCalledTimes(2)
    expect(onAgentCommandsRevision.mock.calls[0]![0]).toMatchObject({ agentId: 'a1', revision: 4n })
    expect(onAgentCommandsRevision.mock.calls[1]![0]).toMatchObject({ agentId: '', revision: 5n })
    stop()
  })
})
