import type { MessageInitShape } from '@bufbuild/protobuf'
import { create } from '@bufbuild/protobuf'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { IMMEDIATE_INPUT_REVEAL_DELAY_MS } from '~/components/chat/agentInputQueuePolicy'
import { AgentInputKind, AgentInputProcessRecoverySchema, AgentInputQueuePauseReason, AgentInputQueueSnapshotSchema, AgentInputState, AgentProvider, QueuedAgentInputSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { createAgentInputQueueStore } from './agentInputQueue.store'

describe('agent input queue store', () => {
  it.each([1n, 2n, 3n])('clears omitted recovery metadata only for an accepted revision (%s)', (revision) => {
    const store = createAgentInputQueueStore()
    const recovery = create(AgentInputProcessRecoverySchema, {
      outputGeneration: 4n,
      agentSessionId: 'session-4',
      agentProvider: AgentProvider.CODEX,
      processInstanceId: 'process-4',
    })
    store.apply('a1', create(AgentInputQueueSnapshotSchema, { revision: 2n, processRecovery: recovery }))
    const cleared = create(AgentInputQueueSnapshotSchema, { revision })
    const accepted = revision >= 2n
    expect(store.apply('a1', cleared)).toBe(accepted)
    if (accepted)
      expect(store.get('a1')?.processRecovery).toBeUndefined()
    else
      expect(store.get('a1')?.processRecovery).toStrictEqual(recovery)
    expect(store.get('a1')?.revision).toBe(accepted ? revision : 2n)
  })

  it.each([true, false])('orders conflicting login observations at one queue revision (required %s)', (required) => {
    const store = createAgentInputQueueStore()
    const recovery = create(AgentInputProcessRecoverySchema, {
      outputGeneration: 4n,
      agentSessionId: 'session-4',
      agentProvider: AgentProvider.CODEX,
      processInstanceId: 'process-4',
    })
    const observation = (active: boolean, sequence: bigint, boot = 'worker') => ({
      ...create(AgentInputQueueSnapshotSchema, {
        revision: 2n,
        ...(active && { processRecovery: recovery }),
      }),
      workerBootId: boot,
      observationSequence: sequence,
    })
    const delayed = observation(!required, 1n)
    const fresh = observation(required, 2n)
    expect(store.apply('a1', fresh)).toBe(true)
    expect(store.apply('a1', delayed)).toBe(false)
    expect(store.get('a1')).toStrictEqual(fresh)
    expect(store.apply('a1', observation(false, 1n, 'new-boot'))).toBe(true)
  })

  it('ignores an older authoritative snapshot', () => {
    const store = createAgentInputQueueStore()
    const newer = create(AgentInputQueueSnapshotSchema, { revision: 5n, pauseReason: AgentInputQueuePauseReason.MANUAL })
    const older = create(AgentInputQueueSnapshotSchema, { revision: 4n, pauseReason: AgentInputQueuePauseReason.UNSPECIFIED })

    expect(store.apply('a1', newer)).toBe(true)
    expect(store.apply('a1', older)).toBe(false)
    expect(store.get('a1')).toStrictEqual(newer)
  })

  it('accepts an equal revision for RPC reconciliation', () => {
    const store = createAgentInputQueueStore()
    const first = create(AgentInputQueueSnapshotSchema, { revision: 3n, pauseReason: AgentInputQueuePauseReason.UNSPECIFIED })
    const replacement = create(AgentInputQueueSnapshotSchema, { revision: 3n, pauseReason: AgentInputQueuePauseReason.MANUAL })

    store.apply('a1', first)
    expect(store.apply('a1', replacement)).toBe(true)
    expect(store.get('a1')?.pauseReason).toBe(AgentInputQueuePauseReason.MANUAL)
  })

  it('files the snapshot under the agent its carrier states', () => {
    const store = createAgentInputQueueStore()
    const snapshot = create(AgentInputQueueSnapshotSchema, { revision: 1n })

    expect(store.apply('a1', snapshot)).toBe(true)

    expect(store.get('a1')).toStrictEqual(snapshot)
    expect(store.get('a2')).toBeUndefined()
  })

  it('refuses an absent snapshot or an empty agent ID', () => {
    const store = createAgentInputQueueStore()

    expect(store.apply('a1', undefined)).toBe(false)
    expect(store.apply('', create(AgentInputQueueSnapshotSchema, { revision: 1n }))).toBe(false)

    expect(store.state.byAgent).toEqual({})
  })

  it('removes a closed agent without retaining a map key', () => {
    const store = createAgentInputQueueStore()
    store.apply('a1', create(AgentInputQueueSnapshotSchema, { revision: 1n }))

    store.clearAgent('a1')

    expect(store.get('a1')).toBeUndefined()
    expect('a1' in store.state.byAgent).toBe(false)
  })

  it('rejects a late snapshot after close and accepts one after revival', () => {
    const live = new Set(['a1'])
    const store = createAgentInputQueueStore(agentId => live.has(agentId))
    expect(store.apply('a1', create(AgentInputQueueSnapshotSchema, { revision: 1n }))).toBe(true)

    live.delete('a1')
    store.clearAgent('a1')
    expect(store.apply('a1', create(AgentInputQueueSnapshotSchema, { revision: 2n }))).toBe(false)
    expect(store.get('a1')).toBeUndefined()

    live.add('a1')
    expect(store.apply('a1', create(AgentInputQueueSnapshotSchema, { revision: 3n }))).toBe(true)
  })
})

// Maturity raises the revision, and the store's revision ordering is what
// makes the matured ordering win over a pre-deadline snapshot that arrives
// late.
describe('createAgentInputQueueStore onApply', () => {
  it('tells a listener each snapshot that it stores, and nothing that it refuses', () => {
    const store = createAgentInputQueueStore(agentId => agentId !== 'closed')
    const heard: Array<[string, bigint]> = []
    store.onApply((agentId, snapshot) => heard.push([agentId, snapshot.revision]))

    store.apply('a1', create(AgentInputQueueSnapshotSchema, { revision: 5n }))
    store.apply('a1', create(AgentInputQueueSnapshotSchema, { revision: 4n }))
    store.apply('a1', undefined)
    store.apply('closed', create(AgentInputQueueSnapshotSchema, { revision: 1n }))
    store.apply('a1', create(AgentInputQueueSnapshotSchema, { revision: 5n }))

    expect(heard).toEqual([
      ['a1', 5n],
      ['a1', 5n],
    ])
  })

  it('stops calling a listener that it removed', () => {
    const store = createAgentInputQueueStore()
    const heard: bigint[] = []
    const stop = store.onApply((_, snapshot) => heard.push(snapshot.revision))

    store.apply('a1', create(AgentInputQueueSnapshotSchema, { revision: 1n }))
    stop()
    store.apply('a1', create(AgentInputQueueSnapshotSchema, { revision: 2n }))

    expect(heard).toEqual([1n])
  })
})

describe('agent input queue store maturity', () => {
  it('replaces the pre-deadline ordering with a higher-revision maturity snapshot', () => {
    const store = createAgentInputQueueStore()
    const preDeadlineItems = () => [
      { id: 'future', reorderSegment: 2 },
      { id: 'now', reorderSegment: 1 },
    ]
    // Use a fresh decoded message per event, as a Worker push does. Each
    // snapshot states the complete authoritative order.
    expect(store.apply('a1', create(AgentInputQueueSnapshotSchema, {
      revision: 4n,
      items: preDeadlineItems(),
    }))).toBe(true)
    expect(store.apply('a1', create(AgentInputQueueSnapshotSchema, {
      revision: 5n,
      items: [
        { id: 'now', reorderSegment: 1 },
        { id: 'future', reorderSegment: 1 },
      ],
    }))).toBe(true)
    expect(store.get('a1')?.items.map(row => row.id)).toEqual(['now', 'future'])

    // An older snapshot cannot undo the matured order.
    expect(store.apply('a1', create(AgentInputQueueSnapshotSchema, {
      revision: 4n,
      items: preDeadlineItems(),
    }))).toBe(false)
    expect(store.get('a1')?.items.map(row => row.id)).toEqual(['now', 'future'])
  })
})

describe('createAgentInputQueueStore revealTime', () => {
  beforeEach(() => {
    vi.useFakeTimers({
      toFake: ['performance'],
    })
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  /**
   * A snapshot of `revision` whose inputs are QUEUED in reorder segment 1, unless an input states otherwise. An
   * input that an idle agent takes at once states `dispatchesNow`, as the Worker sets it.
   */
  const snapshot = (
    revision: bigint,
    items: ReadonlyArray<MessageInitShape<typeof QueuedAgentInputSchema>>,
    fields: MessageInitShape<typeof AgentInputQueueSnapshotSchema> = {},
  ) => create(AgentInputQueueSnapshotSchema, {
    ...fields,
    revision,
    items: items.map(fields => create(QueuedAgentInputSchema, { state: AgentInputState.QUEUED, reorderSegment: 1, ...fields })),
  })

  /** A store whose agent `a1` already received the snapshot that its watch replays first: an empty queue. */
  const replayedStore = () => {
    const store = createAgentInputQueueStore()
    store.apply('a1', snapshot(1n, []))
    return store
  }

  // A user can send a message before the watch of the agent replays its queue. The first snapshot
  // then holds the message, which is on its way to the provider as in every later snapshot.
  it('holds back an input that is on its way in the first snapshot of an agent, and no input that waits', () => {
    const store = createAgentInputQueueStore()
    store.apply('a1', snapshot(1n, [
      { id: 'm1', dispatchesNow: true },
    ]))
    expect(store.revealTime('a1', 'm1')).toBe(performance.now() + IMMEDIATE_INPUT_REVEAL_DELAY_MS)

    store.apply('a2', snapshot(1n, [
      { id: 'm2' },
    ], { activeTurn: true }))
    expect(store.revealTime('a2', 'm2')).toBeUndefined()
  })

  it('holds back a new input of an idle queue until the delay after its arrival', () => {
    const store = replayedStore()
    vi.advanceTimersByTime(1000)
    store.apply('a1', snapshot(2n, [
      { id: 'm1', dispatchesNow: true },
    ]))
    expect(store.revealTime('a1', 'm1')).toBe(performance.now() + IMMEDIATE_INPUT_REVEAL_DELAY_MS)
  })

  it('keeps the reveal time while the dispatch of the input runs the turn', () => {
    const store = replayedStore()
    store.apply('a1', snapshot(2n, [
      { id: 'm1', dispatchesNow: true },
    ]))
    const revealAt = store.revealTime('a1', 'm1')
    vi.advanceTimersByTime(30)
    store.apply('a1', snapshot(3n, [
      { id: 'm1', state: AgentInputState.DISPATCHING, reorderSegment: 0 },
    ], { activeTurn: true }))
    expect(store.revealTime('a1', 'm1')).toBe(revealAt)
  })

  it('shows the row for good when a snapshot no longer lets it stay hidden', () => {
    const store = replayedStore()
    store.apply('a1', snapshot(2n, [
      { id: 'm1', dispatchesNow: true },
    ]))
    store.apply('a1', snapshot(3n, [
      { id: 'm1', state: AgentInputState.FAILED },
    ]))
    expect(store.revealTime('a1', 'm1')).toBeUndefined()
    // A retry queues the input again, and the row that a reader saw stays.
    store.apply('a1', snapshot(4n, [
      { id: 'm1', dispatchesNow: true },
    ]))
    expect(store.revealTime('a1', 'm1')).toBeUndefined()
  })

  it('drops a reveal time that has passed', () => {
    const store = replayedStore()
    store.apply('a1', snapshot(2n, [
      { id: 'm1', state: AgentInputState.DISPATCHING, reorderSegment: 0 },
    ], { activeTurn: true }))
    vi.advanceTimersByTime(IMMEDIATE_INPUT_REVEAL_DELAY_MS)
    store.apply('a1', snapshot(3n, [
      { id: 'm1', state: AgentInputState.DISPATCHING, reorderSegment: 0 },
    ], { activeTurn: true }))
    expect(store.revealTime('a1', 'm1')).toBeUndefined()
  })

  it('holds back nothing for an input whose row already showed', () => {
    const store = createAgentInputQueueStore()
    store.apply('a1', snapshot(1n, [
      { id: 'm1' },
    ], { activeTurn: true }))
    store.apply('a1', snapshot(2n, [
      { id: 'm1', dispatchesNow: true },
    ]))
    expect(store.revealTime('a1', 'm1')).toBeUndefined()
  })

  it('holds back a new input of a queue that runs a turn only while its own dispatch runs it', () => {
    const store = createAgentInputQueueStore()
    store.apply('a1', snapshot(1n, [], { activeTurn: true }))
    store.apply('a1', snapshot(2n, [
      { id: 'm1' },
    ], { activeTurn: true }))
    expect(store.revealTime('a1', 'm1'), 'an input that waits behind the turn').toBeUndefined()
  })

  // The Worker steers the answer into the turn that asked the question. Its row would show and
  // leave the queue again within milliseconds.
  it('holds back a question answer that the Worker steers into the running turn', () => {
    const store = createAgentInputQueueStore()
    store.apply('a1', snapshot(1n, [], { activeTurn: true, activeTurnSteerable: true }))
    store.apply('a1', snapshot(2n, [
      {
        id: 'answer',
        kind: AgentInputKind.QUESTION_ANSWER,
        canSteer: true,
        dispatchesNow: true,
      },
    ], { activeTurn: true, activeTurnSteerable: true }))
    expect(store.revealTime('a1', 'answer')).toBe(performance.now() + IMMEDIATE_INPUT_REVEAL_DELAY_MS)
  })

  it('forgets an input that left the queue, so a later input with its id is new', () => {
    const store = replayedStore()
    store.apply('a1', snapshot(2n, [
      { id: 'm1', dispatchesNow: true },
    ]))
    store.apply('a1', snapshot(3n, []))
    expect(store.revealTime('a1', 'm1')).toBeUndefined()
    vi.advanceTimersByTime(50)
    store.apply('a1', snapshot(4n, [
      { id: 'm1', dispatchesNow: true },
    ]))
    expect(store.revealTime('a1', 'm1')).toBe(performance.now() + IMMEDIATE_INPUT_REVEAL_DELAY_MS)
  })

  it('holds back nothing for a snapshot that it refuses', () => {
    const store = createAgentInputQueueStore()
    store.apply('a1', snapshot(5n, []))
    expect(store.apply('a1', snapshot(4n, [
      { id: 'm1', dispatchesNow: true },
    ]))).toBe(false)
    expect(store.revealTime('a1', 'm1')).toBeUndefined()
    const closed = createAgentInputQueueStore(() => false)
    expect(closed.apply('a1', snapshot(1n, []))).toBe(false)
    expect(closed.apply('a1', snapshot(2n, [
      { id: 'm1', dispatchesNow: true },
    ]))).toBe(false)
    expect(closed.revealTime('a1', 'm1')).toBeUndefined()
  })

  it('keeps the reveal time when the same revision arrives again', () => {
    const store = replayedStore()
    store.apply('a1', snapshot(2n, [
      { id: 'm1', dispatchesNow: true },
    ]))
    const revealAt = store.revealTime('a1', 'm1')
    vi.advanceTimersByTime(100)
    store.apply('a1', snapshot(2n, [
      { id: 'm1', dispatchesNow: true },
    ]))
    expect(store.revealTime('a1', 'm1')).toBe(revealAt)
  })

  it('keeps the rows of each agent apart, and forgets them with the agent', () => {
    const store = replayedStore()
    store.apply('a2', snapshot(1n, []))
    store.apply('a1', snapshot(2n, [
      { id: 'm1', dispatchesNow: true },
    ]))
    store.apply('a2', snapshot(2n, [
      { id: 'm1' },
    ], { activeTurn: true }))
    expect(store.revealTime('a1', 'm1')).toBeDefined()
    expect(store.revealTime('a2', 'm1')).toBeUndefined()
    store.clearAgent('a1')
    expect(store.revealTime('a1', 'm1')).toBeUndefined()
    expect('a1' in store.state.heldBackByAgent).toBe(false)
  })

  it('writes the reveal time before the snapshot reaches a listener', () => {
    const store = replayedStore()
    const seen: Array<number | undefined> = []
    store.onApply(agentId => seen.push(store.revealTime(agentId, 'm1')))
    store.apply('a1', snapshot(2n, [
      { id: 'm1', dispatchesNow: true },
    ]))
    expect(seen).toEqual([performance.now() + IMMEDIATE_INPUT_REVEAL_DELAY_MS])
  })
})
