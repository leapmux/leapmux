import type { WatchAgentState, WatchEventsResponse } from '../../../src/generated/proto/leapmux/v1/watch_pb'
import { create } from '@bufbuild/protobuf'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { fakeStreamChannel } from '~/test-support/channelStreamFake'
import {
  AgentInputKind,
  AgentInputQueuePauseReason,
  AgentInputQueueSnapshotSchema,
  AgentInputState,
  ListAgentInputQueueResponseSchema,
  WorkerAgentInputService,
} from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { WatchAgentStateSchema, WatchEventsRequestSchema, WatchEventsResponseSchema, WatchMode, WatchRejectionReason, WatchReplayMode, WorkerWatchService } from '../../../src/generated/proto/leapmux/v1/watch_pb'
import { AGENT_WATCH_UPDATE_ID } from './agentEventWatch'
import { NativeInputQueueIdleCollector, readNativeInputQueue, waitForNativeInputQueueIdle } from './nativeInputQueueIdle'
import { WAIT_REPORT_MARGIN_MS } from './testDeadline'

const { getTestChannel } = vi.hoisted(() => ({
  getTestChannel: vi.fn(),
}))
vi.mock('./api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./api')>()
  return { ...actual, getTestChannel }
})

afterEach(() => {
  getTestChannel.mockReset()
  vi.useRealTimers()
})

function acknowledgement(updateId = AGENT_WATCH_UPDATE_ID, rejectedAgent?: string, options: { agentId?: string, agentStates?: WatchAgentState[] } = {}): WatchEventsResponse {
  const agentId = options.agentId ?? 'agent-1'
  const agentStates = options.agentStates ?? (rejectedAgent === agentId
    ? []
    : [
        create(WatchAgentStateSchema, { agentId, mode: WatchMode.FULL, replayId: AGENT_WATCH_UPDATE_ID }),
      ])
  return create(WatchEventsResponseSchema, {
    event: {
      case: 'updateAck',
      value: {
        updateId,
        rejectedAgents: rejectedAgent === undefined
          ? []
          : [
              { entityId: rejectedAgent, reason: WatchRejectionReason.NOT_FOUND },
            ],
        agentStates,
      },
    },
  })
}

function queueFrame(agentId: string, options: { revision?: bigint, active?: boolean, paused?: boolean, absent?: boolean } = {}): WatchEventsResponse {
  return create(WatchEventsResponseSchema, {
    event: {
      case: 'agentEvent',
      value: {
        agentId,
        event: {
          case: 'inputQueueChanged',
          value: options.absent
            ? {}
            : {
                snapshot: {
                  revision: options.revision ?? 1n,
                  activeTurn: options.active ?? true,
                  pauseReason: options.paused
                    ? AgentInputQueuePauseReason.MANUAL
                    : AgentInputQueuePauseReason.UNSPECIFIED,
                },
              },
        },
      },
    },
  })
}

describe('NativeInputQueueIdleCollector', () => {
  const fullState = () => create(WatchAgentStateSchema, { agentId: 'agent-1', mode: WatchMode.FULL, replayId: AGENT_WATCH_UPDATE_ID })

  it.each([
    {
      label: 'absent registration',
      states: () => [],
    },
    {
      label: 'duplicate registration',
      states: () => [
        fullState(),
        fullState(),
      ],
    },
    {
      label: 'another agent',
      states: () => [
        create(WatchAgentStateSchema, { agentId: 'agent-2', mode: WatchMode.FULL, replayId: AGENT_WATCH_UPDATE_ID }),
      ],
    },
    {
      label: 'another mode',
      states: () => [
        create(WatchAgentStateSchema, { agentId: 'agent-1', mode: WatchMode.NOTIFY, replayId: AGENT_WATCH_UPDATE_ID }),
      ],
    },
    {
      label: 'another replay ID',
      states: () => [
        create(WatchAgentStateSchema, { agentId: 'agent-1', mode: WatchMode.FULL, replayId: AGENT_WATCH_UPDATE_ID + 1n }),
      ],
    },
  ])('refuses $label before an idle snapshot can complete the subscription', ({ states }) => {
    const collector = new NativeInputQueueIdleCollector('agent-1')
    collector.accept(queueFrame('agent-1', { active: false }))
    expect(() => collector.accept(acknowledgement(AGENT_WATCH_UPDATE_ID, undefined, {
      agentStates: states(),
    }))).toThrow('requested FULL replay identity')
    expect(collector.subscribed).toBe(false)
    expect(collector.idleSnapshot).toBeUndefined()
  })

  it('requires both the matching acknowledgement and a real idle snapshot', () => {
    const collector = new NativeInputQueueIdleCollector('agent-1')
    collector.accept(queueFrame('agent-1', { active: false, revision: 0n }))
    expect(collector.idleSnapshot).toBeUndefined()
    collector.accept(acknowledgement(2n, 'unrelated-agent'))
    expect(collector.subscribed).toBe(false)
    collector.accept(acknowledgement())
    expect(collector.idleSnapshot).toMatchObject({ revision: 0n, activeTurn: false })
  })

  it('keeps an acknowledged active turn pending until its newer idle revision', () => {
    const collector = new NativeInputQueueIdleCollector('agent-1')
    collector.accept(acknowledgement())
    collector.accept(queueFrame('agent-1', { revision: 4n }))
    expect(collector.idleSnapshot).toBeUndefined()
    collector.accept(queueFrame('agent-1', { revision: 3n, active: false }))
    expect(collector.idleSnapshot).toBeUndefined()
    collector.accept(queueFrame('agent-1', { revision: 5n, active: false }))
    expect(collector.idleSnapshot?.revision).toBe(5n)
  })

  it.each(['canSteer', 'canPreempt'] as const)('accepts a native %s refresh without a queue revision change', (capability) => {
    const collector = new NativeInputQueueIdleCollector('agent-1')
    const initial = capability === 'canSteer'
    const frame = (enabled: boolean) => create(WatchEventsResponseSchema, {
      event: {
        case: 'agentEvent',
        value: {
          agentId: 'agent-1',
          event: {
            case: 'inputQueueChanged',
            value: {
              snapshot: {
                revision: 7n,
                activeTurn: true,
                activeTurnSteerable: capability === 'canSteer',
                pauseReason: capability === 'canSteer'
                  ? AgentInputQueuePauseReason.MANUAL
                  : AgentInputQueuePauseReason.UNSPECIFIED,
                items: [
                  {
                    id: 'queued-native-input',
                    kind: capability === 'canSteer'
                      ? AgentInputKind.USER_MESSAGE
                      : AgentInputKind.PLAN_EXECUTION,
                    state: AgentInputState.QUEUED,
                    [capability]: enabled,
                  },
                ],
              },
            },
          },
        },
      },
    })
    collector.accept(acknowledgement())
    collector.accept(frame(initial))
    expect(() => collector.accept(frame(!initial))).not.toThrow()
    expect(collector.idleSnapshot).toBeUndefined()
    collector.accept(queueFrame('agent-1', { revision: 8n, active: false }))
    expect(collector.idleSnapshot).toMatchObject({ revision: 8n, activeTurn: false })
  })

  it('accepts a repeated identical revision without changing its native state', () => {
    const collector = new NativeInputQueueIdleCollector('agent-1')
    collector.accept(acknowledgement())
    const frame = queueFrame('agent-1', { active: false })
    collector.accept(frame)
    const original = collector.idleSnapshot
    collector.accept(frame)
    expect(collector.idleSnapshot).toEqual(original)
  })

  it.each([
    { active: false },
  ])('rejects conflicting native state at one revision: %j', (change) => {
    const collector = new NativeInputQueueIdleCollector('agent-1')
    collector.accept(queueFrame('agent-1'))
    expect(() => collector.accept(queueFrame('agent-1', change))).toThrow('changed at the same revision')
  })

  it('preserves the maximum uint64 revision', () => {
    const collector = new NativeInputQueueIdleCollector('agent-1')
    collector.accept(acknowledgement())
    const revision = (1n << 64n) - 1n
    collector.accept(queueFrame('agent-1', { revision, active: false }))
    expect(collector.idleSnapshot?.revision).toBe(revision)
  })

  it('ignores a foreign outer agent before it reads an absent snapshot', () => {
    const collector = new NativeInputQueueIdleCollector('agent-1')
    collector.accept(acknowledgement())
    collector.accept(queueFrame('another-agent', { absent: true }))
    expect(collector.idleSnapshot).toBeUndefined()
  })

  it('ignores unrelated native agent events', () => {
    const collector = new NativeInputQueueIdleCollector('agent-1')
    collector.accept(create(WatchEventsResponseSchema, {
      event: {
        case: 'agentEvent',
        value: {
          agentId: 'agent-1',
          event: { case: 'catchUpComplete', value: {} },
        },
      },
    }))
    expect(collector.idleSnapshot).toBeUndefined()
  })

  it('rejects an absent queue snapshot', () => {
    const collector = new NativeInputQueueIdleCollector('agent-1')
    expect(() => collector.accept(queueFrame('agent-1', { absent: true }))).toThrow('no queue snapshot')
  })

  it('rejects a refused subscription', () => {
    const collector = new NativeInputQueueIdleCollector('agent-1')
    expect(() => collector.accept(acknowledgement(1n, 'agent-1'))).toThrow('refused')
    expect(collector.subscribed).toBe(false)
  })

  it.each(['', ' \n\t'])('rejects an empty agent ID: %j', (agentId) => {
    expect(() => new NativeInputQueueIdleCollector(agentId)).toThrow('requires an agent ID')
  })
})

const server = { hubUrl: 'http://mock.invalid', adminToken: 'mock-admin', workerId: 'worker-1' }
const testDeadline = () => Date.now() + WAIT_REPORT_MARGIN_MS + 60_000

describe('waitForNativeInputQueueIdle', () => {
  it('sends the exact native subscription and cancels after acknowledged completion', async () => {
    const channel = fakeStreamChannel(WorkerWatchService.method.watchEvents)
    getTestChannel.mockResolvedValue(channel.channel)
    const waiting = waitForNativeInputQueueIdle(server, 'agent-1', testDeadline)
    const stream = await channel.opened()
    expect(getTestChannel).toHaveBeenCalledExactlyOnceWith(server.hubUrl, server.adminToken)
    expect(channel.channel.getOrOpenChannel).toHaveBeenCalledExactlyOnceWith(server.workerId)
    const request = channel.channel.stream.mock.calls[0]
    expect(request).toBeDefined()
    if (!request)
      throw new Error('The input queue wait did not create its native stream.')
    const [channelId, method, payload] = request
    expect(channelId).toBe('native-channel')
    expect(method).toBe(WorkerWatchService.method.watchEvents)
    expect(create(WatchEventsRequestSchema, payload)).toMatchObject({
      agents: [
        {
          agentId: 'agent-1',
          mode: WatchMode.FULL,
          replay: WatchReplayMode.LATEST,
          cursorSeq: 0n,
        },
      ],
      updateId: 1n,
    })
    stream.message(queueFrame('agent-1', { active: false }))
    expect(stream.cancel).not.toHaveBeenCalled()
    stream.message(acknowledgement())
    await expect(waiting).resolves.toMatchObject({ activeTurn: false })
    expect(stream.cancel).toHaveBeenCalledExactlyOnceWith()
  })

  it('waits for real native active-to-idle output without a completion timer', async () => {
    const channel = fakeStreamChannel(WorkerWatchService.method.watchEvents)
    getTestChannel.mockResolvedValue(channel.channel)
    const waiting = waitForNativeInputQueueIdle(server, 'agent-1', testDeadline)
    const stream = await channel.opened()
    stream.message(acknowledgement())
    stream.message(queueFrame('agent-1', { revision: 8n }))
    expect(stream.cancel).not.toHaveBeenCalled()
    stream.message(queueFrame('agent-1', { revision: 9n, active: false }))
    await expect(waiting).resolves.toMatchObject({ revision: 9n })
    expect(stream.cancel).toHaveBeenCalledOnce()
  })

  it.each([
    {
      frame: queueFrame('agent-1', { absent: true }),
      message: 'no queue snapshot',
    },
    {
      frame: acknowledgement(1n, 'agent-1'),
      message: 'refused',
    },
  ])('cancels when the native stream fails validation: $message', async ({ frame, message }) => {
    const channel = fakeStreamChannel(WorkerWatchService.method.watchEvents)
    getTestChannel.mockResolvedValue(channel.channel)
    const waiting = waitForNativeInputQueueIdle(server, 'agent-1', testDeadline)
    const stream = await channel.opened()
    stream.message(frame)
    await expect(waiting).rejects.toThrow(message)
    expect(stream.cancel).toHaveBeenCalledOnce()
  })

  it('preserves a native transport failure and cancels its stream', async () => {
    const channel = fakeStreamChannel(WorkerWatchService.method.watchEvents)
    getTestChannel.mockResolvedValue(channel.channel)
    const waiting = waitForNativeInputQueueIdle(server, 'agent-1', testDeadline)
    const stream = await channel.opened()
    const failure = new Error('The native transport disconnected.')
    stream.error(failure)
    await expect(waiting).rejects.toBe(failure)
    expect(stream.cancel).toHaveBeenCalledOnce()
  })

  it('rejects a stream that ends before acknowledged completion', async () => {
    const channel = fakeStreamChannel(WorkerWatchService.method.watchEvents)
    getTestChannel.mockResolvedValue(channel.channel)
    const waiting = waitForNativeInputQueueIdle(server, 'agent-1', testDeadline)
    const stream = await channel.opened()
    stream.end()
    await expect(waiting).rejects.toThrow('ended before completion')
    expect(stream.cancel).toHaveBeenCalledOnce()
  })

  it('keeps both the native failure and its cancellation failure', async () => {
    const channel = fakeStreamChannel(WorkerWatchService.method.watchEvents)
    getTestChannel.mockResolvedValue(channel.channel)
    const waiting = waitForNativeInputQueueIdle(server, 'agent-1', testDeadline)
    const stream = await channel.opened()
    const nativeFailure = new Error('The native stream failed.')
    const cleanupFailure = new Error('The stream cancellation failed.')
    stream.cancel.mockImplementation(() => {
      throw cleanupFailure
    })
    stream.error(nativeFailure)
    await expect(waiting).rejects.toMatchObject({
      errors: [nativeFailure, cleanupFailure],
    })
  })

  it('reports a cancellation failure after actual completion', async () => {
    const channel = fakeStreamChannel(WorkerWatchService.method.watchEvents)
    getTestChannel.mockResolvedValue(channel.channel)
    const waiting = waitForNativeInputQueueIdle(server, 'agent-1', testDeadline)
    const stream = await channel.opened()
    const failure = new Error('The stream cancellation failed.')
    stream.cancel.mockImplementation(() => {
      throw failure
    })
    stream.message(acknowledgement())
    stream.message(queueFrame('agent-1', { active: false }))
    await expect(waiting).rejects.toBe(failure)
  })

  it('preserves a connection failure before a stream exists', async () => {
    const failure = new Error('The encrypted channel failed.')
    getTestChannel.mockRejectedValue(failure)
    await expect(waitForNativeInputQueueIdle(server, 'agent-1', testDeadline)).rejects.toBe(failure)
  })

  it('preserves a Worker channel failure before a stream exists', async () => {
    const channel = fakeStreamChannel(WorkerWatchService.method.watchEvents)
    const failure = new Error('The Worker channel failed.')
    channel.channel.getOrOpenChannel.mockRejectedValue(failure)
    getTestChannel.mockResolvedValue(channel.channel)
    await expect(waitForNativeInputQueueIdle(server, 'agent-1', testDeadline)).rejects.toBe(failure)
    expect(channel.channel.stream).not.toHaveBeenCalled()
  })

  it('preserves a failure to create the native stream', async () => {
    const channel = fakeStreamChannel(WorkerWatchService.method.watchEvents)
    const failure = new Error('The native stream could not start.')
    channel.channel.stream.mockImplementation(() => {
      throw failure
    })
    getTestChannel.mockResolvedValue(channel.channel)
    await expect(waitForNativeInputQueueIdle(server, 'agent-1', testDeadline)).rejects.toBe(failure)
    expect(channel.channel.stream).toHaveBeenCalledOnce()
    expect(channel.streams).toEqual([])
  })

  it('cancels a stream after its handler registration fails', async () => {
    const channel = fakeStreamChannel(WorkerWatchService.method.watchEvents)
    const failure = new Error('The native handler could not start.')
    const open = channel.channel.stream.getMockImplementation()!
    channel.channel.stream.mockImplementation((...args) => ({
      ...open(...args),
      onMessage: () => {
        throw failure
      },
    }))
    getTestChannel.mockResolvedValue(channel.channel)
    await expect(waitForNativeInputQueueIdle(server, 'agent-1', testDeadline)).rejects.toBe(failure)
    expect(channel.at(0).cancel).toHaveBeenCalledOnce()
  })

  it('rejects an empty agent ID before reading the deadline or opening a channel', async () => {
    const deadline = vi.fn(testDeadline)
    await expect(waitForNativeInputQueueIdle(server, '', deadline)).rejects.toThrow('requires an agent ID')
    expect(deadline).not.toHaveBeenCalled()
    expect(getTestChannel).not.toHaveBeenCalled()
  })

  it('preserves a failure to read the current whole-test deadline', async () => {
    const failure = new Error('The test fixture could not read its deadline.')
    await expect(waitForNativeInputQueueIdle(server, 'agent-1', () => {
      throw failure
    })).rejects.toBe(failure)
    expect(getTestChannel).not.toHaveBeenCalled()
  })

  it.each([
    undefined,
    Number.NaN,
    Infinity,
    Number.MAX_SAFE_INTEGER + 1,
  ])('rejects an absent or invalid whole-test deadline: %s', async (deadline) => {
    await expect(waitForNativeInputQueueIdle(server, 'agent-1', () => deadline)).rejects.toThrow('requires the current whole-test deadline')
    expect(getTestChannel).not.toHaveBeenCalled()
  })

  it.each([
    -1,
    0,
    Date.now(),
  ])('rejects an exhausted whole-test deadline before opening a channel: %s', async (deadline) => {
    await expect(waitForNativeInputQueueIdle(server, 'agent-1', () => deadline)).rejects.toThrow('leaves no time')
    expect(getTestChannel).not.toHaveBeenCalled()
  })

  it('cancels a pending stream at the existing whole-test failure deadline', async () => {
    vi.useFakeTimers()
    const channel = fakeStreamChannel(WorkerWatchService.method.watchEvents)
    getTestChannel.mockResolvedValue(channel.channel)
    const deadline = Date.now() + WAIT_REPORT_MARGIN_MS + 100
    const waiting = waitForNativeInputQueueIdle(server, 'agent-1', () => deadline)
    const rejected = expect(waiting).rejects.toThrow('did not complete before the whole-test deadline')
    const stream = await channel.opened()
    await vi.advanceTimersByTimeAsync(100)
    await rejected
    expect(stream.cancel).toHaveBeenCalledOnce()
    expect(vi.getTimerCount()).toBe(0)
  })

  it('does not create a late stream after the deadline ends during channel setup', async () => {
    vi.useFakeTimers()
    const channel = fakeStreamChannel(WorkerWatchService.method.watchEvents)
    let release: ((value: string) => void) | undefined
    let signalEntry: (() => void) | undefined
    const entered = new Promise<void>((resolve) => {
      signalEntry = resolve
    })
    const opened = new Promise<string>((resolve) => {
      release = resolve
    })
    channel.channel.getOrOpenChannel.mockImplementation(() => {
      signalEntry?.()
      return opened
    })
    getTestChannel.mockResolvedValue(channel.channel)
    const deadline = Date.now() + WAIT_REPORT_MARGIN_MS + 100
    const waiting = waitForNativeInputQueueIdle(server, 'agent-1', () => deadline)
    const rejected = expect(waiting).rejects.toThrow('whole-test deadline')
    await entered
    await vi.advanceTimersByTimeAsync(100)
    await rejected
    release?.('late-channel')
    await opened
    expect(channel.channel.stream).not.toHaveBeenCalled()
    expect(vi.getTimerCount()).toBe(0)
  })

  it('handles a very large whole-test deadline without timer overflow', async () => {
    vi.useFakeTimers()
    const channel = fakeStreamChannel(WorkerWatchService.method.watchEvents)
    getTestChannel.mockResolvedValue(channel.channel)
    const waiting = waitForNativeInputQueueIdle(server, 'agent-1', () => Number.MAX_SAFE_INTEGER)
    const stream = await channel.opened()
    await vi.advanceTimersByTimeAsync(2_147_483_647)
    expect(stream.cancel).not.toHaveBeenCalled()
    stream.message(acknowledgement())
    stream.message(queueFrame('agent-1', { active: false }))
    await expect(waiting).resolves.toMatchObject({ activeTurn: false })
    expect(vi.getTimerCount()).toBe(0)
  })

  it('keeps concurrent Worker agent subscriptions separate', async () => {
    const firstChannel = fakeStreamChannel(WorkerWatchService.method.watchEvents)
    const secondChannel = fakeStreamChannel(WorkerWatchService.method.watchEvents)
    getTestChannel.mockResolvedValueOnce(firstChannel.channel).mockResolvedValueOnce(secondChannel.channel)
    const firstWait = waitForNativeInputQueueIdle(server, 'agent-1', testDeadline)
    const secondWait = waitForNativeInputQueueIdle(server, 'agent-2', testDeadline)
    const [first, second] = await Promise.all([
      firstChannel.opened(),
      secondChannel.opened(),
    ])
    first.message(acknowledgement(AGENT_WATCH_UPDATE_ID, undefined, { agentId: 'agent-1' }))
    second.message(acknowledgement(AGENT_WATCH_UPDATE_ID, undefined, { agentId: 'agent-2' }))
    // A distinct revision per agent identifies which agent's snapshot each wait returned.
    first.message(queueFrame('agent-2', { active: false, revision: 22n }))
    second.message(queueFrame('agent-1', { active: false, revision: 11n }))
    expect(first.cancel).not.toHaveBeenCalled()
    expect(second.cancel).not.toHaveBeenCalled()
    first.message(queueFrame('agent-1', { active: false, revision: 11n }))
    await expect(firstWait).resolves.toMatchObject({ revision: 11n })
    expect(second.cancel).not.toHaveBeenCalled()
    second.message(queueFrame('agent-2', { active: false, revision: 22n }))
    await expect(secondWait).resolves.toMatchObject({ revision: 22n })
    expect(first.cancel).toHaveBeenCalledOnce()
    expect(second.cancel).toHaveBeenCalledOnce()
  })
})

describe('readNativeInputQueue', () => {
  const snapshot = create(AgentInputQueueSnapshotSchema, {
    revision: 3n,
    activeTurn: true,
    pauseReason: AgentInputQueuePauseReason.MANUAL,
  })

  it('returns the queue snapshot that the Worker of the agent states', async () => {
    const callWorker = vi.fn(async () => create(ListAgentInputQueueResponseSchema, { snapshot }))
    getTestChannel.mockResolvedValue({ callWorker })
    await expect(readNativeInputQueue(server, 'agent-1')).resolves.toEqual(snapshot)
    expect(getTestChannel).toHaveBeenCalledWith('http://mock.invalid', 'mock-admin')
    expect(callWorker).toHaveBeenCalledExactlyOnceWith('worker-1', WorkerAgentInputService.method.listAgentInputQueue, { agentId: 'agent-1' })
  })

  it('refuses a response with no snapshot, which states no queue', async () => {
    getTestChannel.mockResolvedValue({
      callWorker: async () => create(ListAgentInputQueueResponseSchema, {}),
    })
    await expect(readNativeInputQueue(server, 'agent-1')).rejects.toThrow('The Worker sent no input queue snapshot for agent agent-1.')
  })

  it('keeps the error of a failed Worker read', async () => {
    const failure = new Error('The Worker channel reconnects.')
    getTestChannel.mockResolvedValue({
      callWorker: async () => Promise.reject(failure),
    })
    await expect(readNativeInputQueue(server, 'agent-1')).rejects.toBe(failure)
  })

  it.each(['', ' '])('refuses the agent ID %j before it reads', async (agentId) => {
    await expect(readNativeInputQueue(server, agentId)).rejects.toThrow('requires an agent ID')
    expect(getTestChannel).not.toHaveBeenCalled()
  })
})
