import type { ChannelManager } from './channel'
import { create, toBinary } from '@bufbuild/protobuf'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WorkerPrivateEventSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { useTestStorage } from '~/test-support/persistentStorage'
import { channelInternals, ChannelManagerTestHarness, sessionHostOf } from './channel.test-support'
import { ChannelInbound } from './channelInbound'
import { STREAM_HEALTHY_AFTER_MS } from './retry'

// These tests run the subscriber on a real ChannelManager, because the decision
// that they pin spans both: the manager decodes each frame, and the subscriber
// owns the reconnect that a decode failure must reach.
const real = vi.hoisted(() => ({ manager: undefined as ChannelManager | undefined }))

function manager(): ChannelManager {
  if (!real.manager)
    throw new Error('The test must open its channel manager first.')
  return real.manager
}

vi.mock('~/api/workerRpc', () => ({
  channelManager: {
    fatalCloseInfo: () => manager().fatalCloseInfo(),
    onFatalClose: (listener: Parameters<ChannelManager['onFatalClose']>[0]) => manager().onFatalClose(listener),
    getOrOpenChannel: (workerId: string) => manager().getOrOpenChannel(workerId),
    stream: (...args: Parameters<ChannelManager['stream']>) => manager().stream(...args),
  },
}))

const { openWorkerPrivateEventStream } = await import('./workerPrivateEvents')

function firstBatch(agentId?: string, baseCheckpointId = ''): Uint8Array {
  return toBinary(WorkerPrivateEventSchema, create(WorkerPrivateEventSchema, {
    rev: 1n,
    ackedClientSeq: 2n,
    payload: { case: 'stateBatch', value: {
      baseCheckpointId,
      catalogs: agentId ? [{ provider: 1 }] : [],
      updates: agentId ? [{ update: { case: 'agentState', value: { agentId, provider: 1, title: 'Renamed' } } }] : [],
    } },
  }))
}

function agentStateFrame(agentId: string): Uint8Array {
  return toBinary(WorkerPrivateEventSchema, create(WorkerPrivateEventSchema, {
    rev: 1n,
    ackedClientSeq: 2n,
    payload: {
      case: 'stateUpdate',
      value: {
        update: {
          case: 'agentState',
          value: {
            agentId,
            title: 'Renamed',
          },
        },
      },
    },
  }))
}

// The pin decisions these opens make commit through the pin gateway, which
// needs somewhere to persist them.
useTestStorage()

describe('openWorkerPrivateEventStream on a real channel', () => {
  const h = new ChannelManagerTestHarness()
  let channelId: string

  beforeEach(async () => {
    h.setup()
    real.manager = h.mgr
    channelId = await h.openTestChannel('w1')
    vi.useFakeTimers()
    // Math.random == 0.5 makes the jitter offset zero, so the first reconnect
    // comes after exactly the initial 250ms.
    vi.spyOn(Math, 'random').mockReturnValue(0.5)
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.useRealTimers()
    h.teardown()
    real.manager = undefined
  })

  function liveStreamIds(): number[] {
    return [
      ...channelInternals(h.mgr, channelId).streamListeners.keys(),
    ]
  }

  async function completeBootstrap(streamId: number, checkpointId = '') {
    const barrier = create(WorkerPrivateEventSchema, {
      rev: 1n,
      ackedClientSeq: 2n,
      payload: { case: 'stateUpdate', value: { update: { case: 'bootstrapComplete', value: { workerBootId: 'boot', checkpointId } } } },
    })
    await h.sendStreamMessageFromWorker(channelId, streamId, toBinary(WorkerPrivateEventSchema, barrier))
  }

  /**
   * Run the fake clock forward by `ms`, then let the channel sessions take every
   * message. A reconnect that the clock starts asks the session worker whether
   * the pooled channel is ready before it opens its stream, and the fake clock
   * does not hold the worker's port.
   */
  async function advance(ms: number): Promise<void> {
    await vi.advanceTimersByTimeAsync(ms)
    await h.settle()
  }

  it('sends one session delivery for a private batch with two levels', async () => {
    const onSnapshotStart = vi.fn()
    const onAgentState = vi.fn()
    const onEventMeta = vi.fn()
    const subscription = openWorkerPrivateEventStream({ workerId: 'w1', onSnapshotStart, onAgentState, onEventMeta })
    try {
      await advance(0)
      const [streamId] = liveStreamIds()
      expect(streamId).toBeDefined()
      const payload = toBinary(WorkerPrivateEventSchema, create(WorkerPrivateEventSchema, {
        rev: 1n,
        ackedClientSeq: 2n,
        payload: { case: 'stateBatch', value: {
          baseCheckpointId: '',
          catalogs: [{ provider: 1 }],
          updates: ['first-agent', 'second-agent'].map(agentId => ({
            update: { case: 'agentState' as const, value: { agentId, provider: 1 as const } },
          })),
        } },
      }))

      // Count the messages where the session worker and client consume them.
      using command = vi.spyOn(sessionHostOf(h.mgr).endpoint()!, 'handleCommand')
      using delivery = vi.spyOn(ChannelInbound.prototype, 'deliver')
      await h.sendStreamMessageFromWorker(channelId, streamId!, payload)
      expect(command).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ type: 'inbound', channelId }))
      expect(delivery).toHaveBeenCalledExactlyOnceWith(channelId, streamId, expect.objectContaining({ case: 'stream' }))
      expect(onSnapshotStart.mock.calls).toEqual([[false]])
      expect(onAgentState.mock.calls.map(([agent]) => agent.agentId)).toEqual(['first-agent', 'second-agent'])
      expect(onEventMeta.mock.calls).toEqual([[{ rev: 1n, ackedClientSeq: 2n }]])
    }
    finally {
      subscription.close()
    }
  })

  it('accepts the matching resume marker once and discards a partial resume', async () => {
    const onSnapshotStart = vi.fn()
    const subscription = openWorkerPrivateEventStream({ workerId: 'w1', onSnapshotStart })
    await advance(0)
    const first = liveStreamIds()[0]!
    const token = 'T'.repeat(48)
    await h.sendStreamMessageFromWorker(channelId, first, firstBatch('agent'))
    await completeBootstrap(first, token)
    await h.sendStreamEndFromWorker(channelId, first)
    await advance(250)
    const second = liveStreamIds()[0]!
    await h.sendStreamMessageFromWorker(channelId, second, firstBatch(undefined, token))
    await h.sendStreamEndFromWorker(channelId, second)
    await advance(500)
    await h.sendStreamMessageFromWorker(channelId, liveStreamIds()[0]!, firstBatch(undefined, token))
    await advance(0)
    expect(liveStreamIds()).toEqual([])
    expect(onSnapshotStart.mock.calls).toEqual([[false], [true]])
    subscription.close()
  })

  it.each([true, false])('reconnects after a frame that does not decode and delivers events with manual wake %s', async (manual) => {
    const onAgentState = vi.fn()
    const { close: stop, reconnectNow } = openWorkerPrivateEventStream({ workerId: 'w1', onAgentState })
    await advance(0)
    const [first] = liveStreamIds()
    if (first === undefined)
      throw new Error('The subscriber must open a stream.')

    await h.sendStreamMessageFromWorker(channelId, first, Uint8Array.of(0xFF))

    expect(liveStreamIds(), 'a decode failure ends the stream').toEqual([])
    if (manual)
      reconnectNow()
    await advance(manual ? 0 : 250)
    const [second] = liveStreamIds()
    expect(second).toBeDefined()
    expect(second).not.toBe(first)

    await h.sendStreamMessageFromWorker(channelId, second!, firstBatch('tab-1'))
    await completeBootstrap(second!)
    expect(onAgentState).toHaveBeenCalledOnce()
    expect(onAgentState.mock.calls[0]![0]).toMatchObject({ agentId: 'tab-1', title: 'Renamed' })
    expect(onAgentState.mock.calls[0]![1]).toEqual({ rev: 1n, ackedClientSeq: 2n })
    expect(liveStreamIds()).toEqual([second])
    stop()
    expect(liveStreamIds()).toEqual([])
  })

  // A frame that fails to decode proves nothing about the stream, so a worker
  // that sends only bad frames must keep backing off.
  it('keeps the backoff streak after a frame that does not decode', async () => {
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w1',
    })
    await advance(0)
    await h.sendStreamMessageFromWorker(channelId, liveStreamIds()[0]!, Uint8Array.of(0xFF))
    await advance(250)
    await h.sendStreamMessageFromWorker(channelId, liveStreamIds()[0]!, Uint8Array.of(0xFF))

    await advance(499)
    expect(liveStreamIds(), 'the second reconnect waits for the doubled delay').toEqual([])
    await advance(1)
    expect(liveStreamIds()).toHaveLength(1)
    stop()
  })

  /** Deliver a frame that decodes, then one that fails the stream. */
  async function sendGoodThenBadFrame(): Promise<void> {
    const [stream] = liveStreamIds()
    if (stream === undefined)
      throw new Error('The subscriber must hold a stream.')
    await h.sendStreamMessageFromWorker(channelId, stream, firstBatch('tab-1'))
    await h.sendStreamMessageFromWorker(channelId, stream, Uint8Array.of(0xFF))
    expect(liveStreamIds(), 'the bad frame ends the stream').toEqual([])
  }

  // A worker that replays a bad frame delivers the frames in front of it on
  // each attempt. A good frame must not reset the streak, or the reconnect comes
  // at the minimum delay for the life of the page.
  it('keeps the backoff streak when a good frame precedes the bad one', async () => {
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w1',
    })
    await advance(0)

    await sendGoodThenBadFrame()
    await advance(250)
    expect(liveStreamIds()).toHaveLength(1)

    await sendGoodThenBadFrame()
    await advance(499)
    expect(liveStreamIds(), 'the second reconnect waits for the doubled delay').toEqual([])
    await advance(1)
    expect(liveStreamIds()).toHaveLength(1)

    await sendGoodThenBadFrame()
    await advance(999)
    expect(liveStreamIds(), 'the third reconnect doubles again').toEqual([])
    await advance(1)
    expect(liveStreamIds()).toHaveLength(1)
    stop()
  })

  it('starts a new streak after a stream that stayed open for the healthy window', async () => {
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w1',
    })
    await advance(0)
    await sendGoodThenBadFrame()
    await advance(250)
    await sendGoodThenBadFrame()
    await advance(500)
    expect(liveStreamIds()).toHaveLength(1)

    await advance(STREAM_HEALTHY_AFTER_MS)
    await sendGoodThenBadFrame()

    await advance(249)
    expect(liveStreamIds()).toEqual([])
    await advance(1)
    expect(liveStreamIds(), 'the streak restarts at the minimum delay').toHaveLength(1)
    stop()
  })

  it('keeps the streak of a stream that ended before the healthy window closed', async () => {
    const { close: stop } = openWorkerPrivateEventStream({
      workerId: 'w1',
    })
    await advance(0)
    await sendGoodThenBadFrame()
    await advance(250)
    expect(liveStreamIds()).toHaveLength(1)

    await advance(STREAM_HEALTHY_AFTER_MS - 1)
    await sendGoodThenBadFrame()

    await advance(499)
    expect(liveStreamIds(), 'one millisecond short of the window proves nothing').toEqual([])
    await advance(1)
    expect(liveStreamIds()).toHaveLength(1)
    stop()
  })

  // The try around the dispatch exists for this case alone: the stream stays
  // healthy, so a callback that throws costs no reconnect.
  it('keeps the stream when a callback throws', async () => {
    const onAgentState = vi.fn(() => {
      throw new Error('callback bug')
    })
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const { close: stop } = openWorkerPrivateEventStream({ workerId: 'w1', onAgentState })
    await advance(0)
    const [only] = liveStreamIds()

    await h.sendStreamMessageFromWorker(channelId, only!, firstBatch())
    await completeBootstrap(only!)
    await h.sendStreamMessageFromWorker(channelId, only!, agentStateFrame('tab-1'))
    await h.sendStreamMessageFromWorker(channelId, only!, agentStateFrame('tab-2'))

    expect(onAgentState).toHaveBeenCalledTimes(2)
    expect(liveStreamIds()).toEqual([only])
    expect(warn).toHaveBeenCalled()
    stop()
  })

  it('delivers browserProfilesChanged and notificationChannelsChanged on live updates and on reconnect snapshots', async () => {
    const onBrowserProfilesChanged = vi.fn()
    const onNotificationChannelsChanged = vi.fn()
    const subscription = openWorkerPrivateEventStream({
      workerId: 'w1',
      onBrowserProfilesChanged,
      onNotificationChannelsChanged,
    })
    try {
      await advance(0)
      const [first] = liveStreamIds()
      expect(first).toBeDefined()

      // Initial snapshot batch carries both invalidation signals.
      const initialBatch = toBinary(WorkerPrivateEventSchema, create(WorkerPrivateEventSchema, {
        rev: 1n,
        ackedClientSeq: 2n,
        payload: {
          case: 'stateBatch',
          value: {
            baseCheckpointId: '',
            updates: [
              { update: { case: 'browserProfilesChanged', value: {} } },
              { update: { case: 'notificationChannelsChanged', value: {} } },
            ],
          },
        },
      }))
      await h.sendStreamMessageFromWorker(channelId, first!, initialBatch)
      await completeBootstrap(first!)

      expect(onBrowserProfilesChanged).toHaveBeenCalledTimes(1)
      expect(onBrowserProfilesChanged).toHaveBeenLastCalledWith({ rev: 1n, ackedClientSeq: 2n })
      expect(onNotificationChannelsChanged).toHaveBeenCalledTimes(1)
      expect(onNotificationChannelsChanged).toHaveBeenLastCalledWith({ rev: 1n, ackedClientSeq: 2n })

      // Live delivery after bootstrap.
      const liveProfiles = toBinary(WorkerPrivateEventSchema, create(WorkerPrivateEventSchema, {
        rev: 3n,
        ackedClientSeq: 4n,
        payload: {
          case: 'stateUpdate',
          value: { update: { case: 'browserProfilesChanged', value: {} } },
        },
      }))
      const liveChannels = toBinary(WorkerPrivateEventSchema, create(WorkerPrivateEventSchema, {
        rev: 4n,
        ackedClientSeq: 5n,
        payload: {
          case: 'stateUpdate',
          value: { update: { case: 'notificationChannelsChanged', value: {} } },
        },
      }))
      await h.sendStreamMessageFromWorker(channelId, first!, liveProfiles)
      await h.sendStreamMessageFromWorker(channelId, first!, liveChannels)

      expect(onBrowserProfilesChanged).toHaveBeenCalledTimes(2)
      expect(onBrowserProfilesChanged).toHaveBeenLastCalledWith({ rev: 3n, ackedClientSeq: 4n })
      expect(onNotificationChannelsChanged).toHaveBeenCalledTimes(2)
      expect(onNotificationChannelsChanged).toHaveBeenLastCalledWith({ rev: 4n, ackedClientSeq: 5n })

      // Disconnect and reconnect: snapshot batch reloads both domains on the new stream.
      await h.sendStreamEndFromWorker(channelId, first!)
      await advance(250)
      const [second] = liveStreamIds()
      expect(second).toBeDefined()
      expect(second).not.toBe(first)

      const reconnectBatch = toBinary(WorkerPrivateEventSchema, create(WorkerPrivateEventSchema, {
        rev: 9n,
        ackedClientSeq: 6n,
        payload: {
          case: 'stateBatch',
          value: {
            baseCheckpointId: '',
            updates: [
              { update: { case: 'browserProfilesChanged', value: {} } },
              { update: { case: 'notificationChannelsChanged', value: {} } },
            ],
          },
        },
      }))
      await h.sendStreamMessageFromWorker(channelId, second!, reconnectBatch)
      await completeBootstrap(second!)

      expect(onBrowserProfilesChanged).toHaveBeenCalledTimes(3)
      expect(onBrowserProfilesChanged).toHaveBeenLastCalledWith({ rev: 9n, ackedClientSeq: 6n })
      expect(onNotificationChannelsChanged).toHaveBeenCalledTimes(3)
      expect(onNotificationChannelsChanged).toHaveBeenLastCalledWith({ rev: 9n, ackedClientSeq: 6n })
    }
    finally {
      subscription.close()
    }
  })
})
