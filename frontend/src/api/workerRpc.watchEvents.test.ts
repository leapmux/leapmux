import type { MessageInitShape } from '@bufbuild/protobuf'
import type { FakeStreamChannel } from '~/test-support/channelStreamFake'
import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentEventSchema, WatchEventsRequestSchema, WatchEventsResponseSchema, WatchMode, WatchReplayMode, WorkerWatchService } from '~/generated/proto/leapmux/v1/watch_pb'
import { fakeStreamChannel } from '~/test-support/channelStreamFake'

type WatchEventsChannel = FakeStreamChannel<typeof WatchEventsRequestSchema, typeof WatchEventsResponseSchema>

const fixture = vi.hoisted(() => ({ current: undefined as WatchEventsChannel | undefined }))

vi.mock('~/lib/channel', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/lib/channel')>()
  return {
    ...actual,
    ChannelManager: class {
      getOrOpenChannel(workerId: string) {
        if (!fixture.current)
          throw new Error('The test requires its channel fixture.')
        return fixture.current.channel.getOrOpenChannel(workerId)
      }

      stream(...args: Parameters<WatchEventsChannel['channel']['stream']>) {
        if (!fixture.current)
          throw new Error('The test requires its stream fixture.')
        return fixture.current.channel.stream(...args)
      }
    },
  }
})

vi.mock('~/api/transport', () => ({
  transport: {},
  apiLoadingTimeoutMs: () => 30_000,
}))

const { watchEventsViaChannel } = await import('./workerRpc')

beforeEach(() => {
  fixture.current = fakeStreamChannel(WorkerWatchService.method.watchEvents)
})

/** What the worker reads for a request, through the wire form that the channel stream sends. */
function onTheWire(request: MessageInitShape<typeof WatchEventsRequestSchema> | undefined) {
  return fromBinary(WatchEventsRequestSchema, toBinary(WatchEventsRequestSchema, create(WatchEventsRequestSchema, request)))
}

describe('watchEventsViaChannel', () => {
  it.each([-(1n << 63n), 0n, (1n << 63n) - 1n])('preserves maximum replay identity and signed cursor %s in actual opening bytes', async (cursorSeq) => {
    const channel = fixture.current!
    const replayId = (1n << 64n) - 1n
    const handle = await watchEventsViaChannel('worker-1', {
      updateId: 17n,
      agents: [
        {
          agentId: 'agent-1',
          mode: WatchMode.FULL,
          replay: WatchReplayMode.AFTER_CURSOR,
          replayId,
          cursorSeq,
          windowTailSeq: 0n,
        },
      ],
    })
    const [channelId, method, request] = channel.channel.stream.mock.calls[0] ?? []
    expect(channelId).toBe('native-channel')
    expect(method).toBe(WorkerWatchService.method.watchEvents)
    const encoded = onTheWire(request)
    expect(encoded.updateId).toBe(17n)
    expect(encoded.agents[0]).toMatchObject({ replayId, cursorSeq, windowTailSeq: 0n })
    const stream = await channel.opened()
    handle.close()
    expect(stream.cancel).toHaveBeenCalledOnce()
  })

  it('preserves a carried replay identity and cursor while the actual update ID changes', async () => {
    const channel = fixture.current!
    const handle = await watchEventsViaChannel('worker-1', {
      updateId: 11n,
      agents: [
        {
          agentId: 'agent-1',
          mode: WatchMode.FULL,
          replayId: 11n,
          cursorSeq: 7n,
          windowTailSeq: 6n,
        },
      ],
    })
    handle.update({
      updateId: 12n,
      agents: [
        {
          agentId: 'agent-1',
          mode: WatchMode.FULL,
          replayId: 11n,
          cursorSeq: 7n,
          windowTailSeq: 6n,
        },
        { agentId: 'agent-2', mode: WatchMode.NOTIFY, replayId: 0n },
      ],
    })
    const encoded = onTheWire(channel.at(0).send.mock.calls[0]?.[0])
    expect(encoded.updateId).toBe(12n)
    expect(encoded.agents[0]).toMatchObject({ replayId: 11n, cursorSeq: 7n, windowTailSeq: 6n })
    expect(encoded.agents[1]).toMatchObject({ agentId: 'agent-2', mode: WatchMode.NOTIFY, replayId: 0n })
    expect(channel.channel.stream).toHaveBeenCalledOnce()
    handle.close()
  })

  it('decodes the replay identity and actual registration state from received bytes', async () => {
    const handle = await watchEventsViaChannel('worker-1', {
      updateId: 12n,
      agents: [
        { agentId: 'agent-1', mode: WatchMode.FULL, replayId: 11n },
      ],
    })
    const stream = await fixture.current!.opened()
    const received = vi.fn()
    handle.onEvent(received)
    stream.message(create(WatchEventsResponseSchema, {
      event: {
        case: 'updateAck',
        value: {
          updateId: 12n,
          agentStates: [
            { agentId: 'agent-1', mode: WatchMode.FULL, replayId: 11n },
          ],
        },
      },
    }))
    stream.message(create(WatchEventsResponseSchema, {
      event: {
        case: 'agentEvent',
        value: create(AgentEventSchema, {
          agentId: 'agent-1',
          replay: { replayId: 11n, agentId: 'agent-1' },
          event: {
            case: 'catchUpStart',
            value: { latestSeq: 7n },
          },
        }),
      },
    }))
    expect(received.mock.calls[0]?.[0].event.value.agentStates).toEqual([
      expect.objectContaining({ agentId: 'agent-1', mode: WatchMode.FULL, replayId: 11n }),
    ])
    expect(received.mock.calls[1]?.[0].event.value.replay?.replayId).toBe(11n)
    expect(received.mock.calls[1]?.[0].event.value.replay?.agentId).toBe('agent-1')
    handle.close()
  })

  it.each([9007199254740993n, (1n << 64n) - 1n])('decodes the exact root destination and child origin for replay %s', async (replayId) => {
    const handle = await watchEventsViaChannel('worker-1', {
      updateId: replayId,
      agents: [
        { agentId: 'child-1', mode: WatchMode.FULL, replayId },
      ],
    })
    const stream = await fixture.current!.opened()
    const received = vi.fn()
    handle.onEvent(received)
    const event = create(AgentEventSchema, {
      agentId: 'root-1',
      replay: { replayId, agentId: 'child-1' },
      event: {
        case: 'backgroundTasksChanged',
        value: { tasks: [] },
      },
    })
    stream.message(create(WatchEventsResponseSchema, {
      event: { case: 'agentEvent', value: event },
    }))
    expect(received).toHaveBeenCalledOnce()
    expect(received.mock.calls[0]?.[0].event.value).toMatchObject({
      agentId: 'root-1',
      replay: { replayId, agentId: 'child-1' },
    })
    handle.close()
  })
})
