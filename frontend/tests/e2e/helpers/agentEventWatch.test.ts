import type { AgentEvent, WatchAgentState, WatchEventsResponse } from '../../../src/generated/proto/leapmux/v1/watch_pb'
import type { FakeStream } from '~/test-support/channelStreamFake'
import { create } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { fakeStreamChannel } from '~/test-support/channelStreamFake'
import { AgentEventSchema, WatchAgentStateSchema, WatchEventsRequestSchema, WatchEventsResponseSchema, WatchReplayMode, WorkerWatchService } from '../../../src/generated/proto/leapmux/v1/watch_pb'
import { WorkerPrivateEventSchema, WorkerPrivateService, WorkerStateDomain } from '../../../src/generated/proto/leapmux/v1/worker_private_pb'
import { AGENT_WATCH_UPDATE_ID, AgentEventCollector, agentWatchRequest, readAgentWatchFrame, watchAgentEvents, watchWorkerPrivateEvents } from './agentEventWatch'

type WatchEventsStream = FakeStream<typeof WatchEventsRequestSchema, typeof WatchEventsResponseSchema>

const { getTestChannel } = vi.hoisted(() => ({
  getTestChannel: vi.fn(),
}))
vi.mock('./api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./api')>()
  return { ...actual, getTestChannel }
})

afterEach(() => {
  getTestChannel.mockReset()
})

const server = { hubUrl: 'http://mock.invalid', adminToken: 'mock-admin', workerId: 'worker-1' }

function acknowledgement(updateId = AGENT_WATCH_UPDATE_ID, rejectedAgent?: string, states: WatchAgentState[] = [
  create(WatchAgentStateSchema, {
    agentId: 'agent-1',
    replayId: AGENT_WATCH_UPDATE_ID,
  }),
]): WatchEventsResponse {
  return create(WatchEventsResponseSchema, {
    event: {
      case: 'updateAck',
      value: {
        updateId,
        rejectedAgents: rejectedAgent === undefined
          ? []
          : [
              { entityId: rejectedAgent },
            ],
        agentStates: states,
      },
    },
  })
}

/** A frame that carries one input-queue event, whose revision a test selects. */
function queueEvent(agentId: string, revision: bigint): WatchEventsResponse {
  return create(WatchEventsResponseSchema, {
    event: {
      case: 'agentEvent',
      value: {
        agentId,
        event: {
          case: 'inputQueueChanged',
          value: {
            snapshot: { revision },
          },
        },
      },
    },
  })
}

function replayQueueEvent(origin: string, replayId = AGENT_WATCH_UPDATE_ID, destination = 'agent-1'): WatchEventsResponse {
  const event = create(AgentEventSchema, {
    agentId: destination,
    replay: { replayId, agentId: origin },
    event: {
      case: 'inputQueueChanged',
      value: {
        snapshot: { revision: 7n },
      },
    },
  })
  return create(WatchEventsResponseSchema, {
    event: { case: 'agentEvent', value: event },
  })
}

/** Keep the revision of each input-queue event, and skip every other event. */
function queueRevision(event: AgentEvent): bigint | undefined {
  return event.event.case === 'inputQueueChanged'
    ? event.event.value.snapshot?.revision
    : undefined
}

describe('agentWatchRequest', () => {
  it('subscribes to the live events of one agent with the shared update ID', () => {
    expect(create(WatchEventsRequestSchema, agentWatchRequest('agent-1'))).toMatchObject({
      agents: [
        {
          agentId: 'agent-1',
          replay: WatchReplayMode.LATEST,
          cursorSeq: 0n,
          replayId: AGENT_WATCH_UPDATE_ID,
        },
      ],
      updateId: AGENT_WATCH_UPDATE_ID,
    })
  })

  it.each(['', ' \t'])('refuses an empty agent ID: %j', (agentId) => {
    expect(() => agentWatchRequest(agentId)).toThrow('requires an agent ID')
  })
})

describe('readAgentWatchFrame', () => {
  const fullState = () => create(WatchAgentStateSchema, { agentId: 'agent-1', replayId: AGENT_WATCH_UPDATE_ID })

  it.each([
    {
      label: 'no registered state',
      states: () => [],
    },
    {
      label: 'another agent',
      states: () => [
        create(WatchAgentStateSchema, { agentId: 'agent-2', replayId: AGENT_WATCH_UPDATE_ID }),
      ],
    },
    {
      label: 'an empty agent ID',
      states: () => [
        create(WatchAgentStateSchema, { replayId: AGENT_WATCH_UPDATE_ID }),
      ],
    },
    {
      label: 'zero replay identity',
      states: () => [
        create(WatchAgentStateSchema, { agentId: 'agent-1' }),
      ],
    },
    {
      label: 'a different replay identity',
      states: () => [
        create(WatchAgentStateSchema, { agentId: 'agent-1', replayId: 2n }),
      ],
    },
    {
      label: 'a large replay identity',
      states: () => [
        create(WatchAgentStateSchema, { agentId: 'agent-1', replayId: 18446744073709551615n }),
      ],
    },
    {
      label: 'a repeated matching state',
      states: () => [
        fullState(),
        fullState(),
      ],
    },
  ])('refuses $label in the actual registration acknowledgement', ({ states }) => {
    expect(() => readAgentWatchFrame(acknowledgement(AGENT_WATCH_UPDATE_ID, undefined, states()), 'agent-1', 'test watch'))
      .toThrow('The Worker did not register the test watch with its requested FULL replay identity.')
  })

  it('accepts the exact registered identity beside another registered agent', () => {
    const states = [
      create(WatchAgentStateSchema, { agentId: 'agent-2', replayId: 2n }),
      fullState(),
    ]
    expect(readAgentWatchFrame(acknowledgement(AGENT_WATCH_UPDATE_ID, undefined, states), 'agent-1', 'test watch')).toEqual({ kind: 'acknowledged' })
  })

  it('reads the acknowledgement of the shared update, and ignores one of another update even when it refuses', () => {
    expect(readAgentWatchFrame(acknowledgement(), 'agent-1', 'test watch')).toEqual({ kind: 'acknowledged' })
    expect(readAgentWatchFrame(acknowledgement(2n, 'agent-1'), 'agent-1', 'test watch')).toEqual({ kind: 'ignored' })
  })

  it('refuses a rejected subscription with the watch label and the rejected agents', () => {
    expect(() => readAgentWatchFrame(acknowledgement(AGENT_WATCH_UPDATE_ID, 'agent-1'), 'agent-1', 'test watch'))
      .toThrow(/^The Worker refused the test watch: .*agent-1/)
  })

  it('returns an event of the watched agent and ignores an event of another agent', () => {
    const frame = readAgentWatchFrame(queueEvent('agent-1', 3n), 'agent-1', 'test watch')
    expect(frame.kind).toBe('event')
    expect(frame.kind === 'event'
      ? queueRevision(frame.event)
      : undefined).toBe(3n)
    expect(readAgentWatchFrame(queueEvent('agent-2', 3n), 'agent-1', 'test watch')).toEqual({ kind: 'ignored' })
  })

  it.each([
    {
      label: 'the exact origin and lifetime',
      origin: 'agent-1',
      replayId: AGENT_WATCH_UPDATE_ID,
      accepted: true,
    },
    {
      label: 'an empty origin',
      origin: '',
      replayId: AGENT_WATCH_UPDATE_ID,
      accepted: false,
    },
    {
      label: 'a foreign origin',
      origin: 'agent-2',
      replayId: AGENT_WATCH_UPDATE_ID,
      accepted: false,
    },
    {
      label: 'a zero lifetime',
      origin: 'agent-1',
      replayId: 0n,
      accepted: false,
    },
    {
      label: 'another lifetime',
      origin: 'agent-1',
      replayId: 2n,
      accepted: false,
    },
    {
      label: 'the maximum lifetime',
      origin: 'agent-1',
      replayId: (1n << 64n) - 1n,
      accepted: false,
    },
  ])('selects replay only with its requested identity: $label', ({ origin, replayId, accepted }) => {
    const frame = readAgentWatchFrame(replayQueueEvent(origin, replayId), 'agent-1', 'test watch')
    expect(frame.kind).toBe(accepted ? 'event' : 'ignored')
    const collector = new AgentEventCollector('agent-1', 'test watch', queueRevision)
    collector.accept(acknowledgement())
    collector.accept(replayQueueEvent(origin, replayId))
    collector.assertHealthy()
    expect(collector.items).toEqual(accepted
      ? [7n]
      : [])
  })

  it('ignores another replay destination even when its origin matches the watch', () => {
    expect(readAgentWatchFrame(replayQueueEvent('agent-1', AGENT_WATCH_UPDATE_ID, 'agent-2'), 'agent-1', 'test watch')).toEqual({ kind: 'ignored' })
    const collector = new AgentEventCollector('agent-1', 'test watch', queueRevision)
    collector.accept(replayQueueEvent('agent-1', AGENT_WATCH_UPDATE_ID, 'agent-2'))
    collector.assertHealthy()
    expect(collector.items).toEqual([])
  })
})

describe('AgentEventCollector', () => {
  it('retains a registration failure and does not accept a later acknowledgement', () => {
    const collector = new AgentEventCollector('agent-1', 'test watch', queueRevision)
    collector.accept(acknowledgement(AGENT_WATCH_UPDATE_ID, undefined, []))
    collector.accept(acknowledgement())
    expect(collector.subscribed).toBe(false)
    expect(() => collector.assertHealthy()).toThrow('The Worker did not register the test watch')
  })

  it('keeps the selected items in arrival order after the acknowledgement', () => {
    const collector = new AgentEventCollector('agent-1', 'test watch', queueRevision)
    collector.accept(queueEvent('agent-1', 0n))
    collector.accept(acknowledgement())
    collector.accept(queueEvent('agent-2', 9n))
    collector.accept(queueEvent('agent-1', 2n))
    collector.accept(queueEvent('agent-1', 2n))
    collector.assertHealthy()
    expect(collector.subscribed).toBe(true)
    expect(collector.items).toEqual([0n, 2n, 2n])
  })

  it('records a selector failure without throwing from the stream callback, and ignores later frames', () => {
    const failure = new Error('The selector refused the event.')
    const collector = new AgentEventCollector('agent-1', 'test watch', () => {
      throw failure
    })
    expect(() => collector.accept(queueEvent('agent-1', 1n))).not.toThrow()
    collector.accept(acknowledgement())
    expect(collector.subscribed).toBe(false)
    expect(() => collector.assertHealthy()).toThrow(failure)
  })

  it('never hands an event of another agent to the selector', () => {
    const collector = new AgentEventCollector('agent-1', 'test watch', () => {
      throw new Error('The selector read a foreign event.')
    })
    collector.accept(queueEvent('agent-2', 1n))
    collector.assertHealthy()
    expect(collector.items).toEqual([])
  })

  it('keeps the first failure when a stream end follows it', () => {
    const collector = new AgentEventCollector('agent-1', 'test watch', queueRevision)
    collector.accept(acknowledgement(AGENT_WATCH_UPDATE_ID, 'agent-1'))
    collector.fail(new Error('The stream ended.'))
    expect(() => collector.assertHealthy()).toThrow('The Worker refused the test watch')
  })

  it('wraps a failure that is not an Error', () => {
    const collector = new AgentEventCollector('agent-1', 'test watch', queueRevision)
    collector.fail('transport closed')
    expect(() => collector.assertHealthy()).toThrow('transport closed')
  })

  it('refuses an empty agent ID', () => {
    expect(() => new AgentEventCollector('', 'test watch', queueRevision)).toThrow('The test watch requires an agent ID.')
  })
})

describe('watchAgentEvents', () => {
  it('sends the subscription, resolves on its acknowledgement, and keeps the selected events', async () => {
    const channel = fakeStreamChannel(WorkerWatchService.method.watchEvents)
    getTestChannel.mockResolvedValue(channel.channel)
    const watching = watchAgentEvents(server, 'agent-1', { label: 'test watch', select: queueRevision })
    const stream = await channel.opened()
    expect(getTestChannel).toHaveBeenCalledExactlyOnceWith(server.hubUrl, server.adminToken)
    expect(channel.channel.getOrOpenChannel).toHaveBeenCalledExactlyOnceWith(server.workerId)
    expect(channel.channel.stream).toHaveBeenCalledExactlyOnceWith('native-channel', WorkerWatchService.method.watchEvents, agentWatchRequest('agent-1'))
    stream.message(acknowledgement())
    const watch = await watching
    stream.message(queueEvent('agent-1', 4n))
    expect(watch.items()).toEqual([4n])
    expect(stream.cancel).not.toHaveBeenCalled()
    watch.cancel()
    expect(stream.cancel).toHaveBeenCalledOnce()
  })

  it('fails the read of the items after the stream ends', async () => {
    const channel = fakeStreamChannel(WorkerWatchService.method.watchEvents)
    getTestChannel.mockResolvedValue(channel.channel)
    const watching = watchAgentEvents(server, 'agent-1', { label: 'test watch', select: queueRevision })
    const stream = await channel.opened()
    stream.message(acknowledgement())
    const watch = await watching
    stream.end()
    expect(() => watch.items()).toThrow('The test watch ended before its assertion.')
  })

  it.each([
    {
      label: 'an unregistered identity',
      act: (stream: WatchEventsStream) => stream.message(acknowledgement(AGENT_WATCH_UPDATE_ID, undefined, [])),
      message: 'The Worker did not register the test watch',
    },
    {
      label: 'a refused subscription',
      act: (stream: WatchEventsStream) => stream.message(acknowledgement(AGENT_WATCH_UPDATE_ID, 'agent-1')),
      message: 'The Worker refused the test watch',
    },
    {
      label: 'a stream end',
      act: (stream: WatchEventsStream) => stream.end(),
      message: 'The test watch ended before its assertion.',
    },
    {
      label: 'a stream error',
      act: (stream: WatchEventsStream) => stream.error(new Error('The native transport disconnected.')),
      message: 'The native transport disconnected.',
    },
  ])('rejects $label before the acknowledgement, and cancels the stream', async ({ act, message }) => {
    const channel = fakeStreamChannel(WorkerWatchService.method.watchEvents)
    getTestChannel.mockResolvedValue(channel.channel)
    const watching = watchAgentEvents(server, 'agent-1', { label: 'test watch', select: queueRevision })
    const stream = await channel.opened()
    act(stream)
    await expect(watching).rejects.toThrow(message)
    expect(stream.cancel).toHaveBeenCalledOnce()
  })

  it('refuses an empty agent ID before it opens a channel', async () => {
    await expect(watchAgentEvents(server, '', { label: 'test watch', select: queueRevision })).rejects.toThrow('requires an agent ID')
    expect(getTestChannel).not.toHaveBeenCalled()
  })
})

describe('watchWorkerPrivateEvents', () => {
  it('subscribes with domains and entity filters, resolves on bootstrapComplete, and keeps selected items', async () => {
    const channel = fakeStreamChannel(WorkerPrivateService.method.watchWorkerPrivateEvents)
    getTestChannel.mockResolvedValue(channel.channel)
    const watching = watchWorkerPrivateEvents(server, {
      label: 'private watch',
      domains: [WorkerStateDomain.AGENTS],
      agentIds: ['agent-1'],
      select: (event) => {
        if (event.payload.case === 'command' && event.payload.value.command.case === 'agentTurnEnd')
          return [event.payload.value.command.value.agentId]
        return undefined
      },
    })
    const stream = await channel.opened()
    expect(channel.channel.stream).toHaveBeenCalledExactlyOnceWith('native-channel', WorkerPrivateService.method.watchWorkerPrivateEvents, {
      domains: [WorkerStateDomain.AGENTS],
      agentIds: ['agent-1'],
      terminalIds: [],
    })
    stream.message(create(WorkerPrivateEventSchema, {
      payload: {
        case: 'stateUpdate',
        value: {
          update: {
            case: 'bootstrapComplete',
            value: { workerBootId: 'boot-1' },
          },
        },
      },
    }))
    const watch = await watching
    stream.message(create(WorkerPrivateEventSchema, {
      payload: {
        case: 'command',
        value: {
          command: {
            case: 'agentTurnEnd',
            value: { agentId: 'agent-1' },
          },
        },
      },
    }))
    expect(watch.items()).toEqual(['agent-1'])
    watch.cancel()
    expect(stream.cancel).toHaveBeenCalledOnce()
  })

  it('rejects and cancels when the private stream ends before bootstrapComplete', async () => {
    const channel = fakeStreamChannel(WorkerPrivateService.method.watchWorkerPrivateEvents)
    getTestChannel.mockResolvedValue(channel.channel)
    const watching = watchWorkerPrivateEvents(server, {
      label: 'private watch',
      select: () => undefined,
    })
    const stream = await channel.opened()
    stream.end()
    await expect(watching).rejects.toThrow('The private watch ended before its assertion.')
    expect(stream.cancel).toHaveBeenCalledOnce()
  })
})
