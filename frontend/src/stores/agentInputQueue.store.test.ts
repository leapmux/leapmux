import { create } from '@bufbuild/protobuf'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentInputProcessRecoverySchema, AgentInputQueuePauseReason, AgentInputQueueSnapshotSchema, AgentInputState, AgentProvider, QueuedAgentInputSchema } from '~/generated/proto/leapmux/v1/agent_pb'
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

describe('createAgentInputQueueStore arrival', () => {
  beforeEach(() => {
    vi.useFakeTimers({
      toFake: ['performance'],
    })
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  /** A snapshot of `revision` with one input for each `[id, state]`, and the stated turn and pause. */
  const snapshot = (
    revision: bigint,
    items: ReadonlyArray<readonly [string, AgentInputState]>,
    agent: { activeTurn?: boolean, pauseReason?: AgentInputQueuePauseReason } = {},
  ) => create(AgentInputQueueSnapshotSchema, {
    revision,
    activeTurn: agent.activeTurn ?? false,
    pauseReason: agent.pauseReason ?? AgentInputQueuePauseReason.UNSPECIFIED,
    items: items.map(([id, state]) => create(QueuedAgentInputSchema, { id, state })),
  })

  it('records the time, the turn, the pause, and the state of an input that the first snapshot of an agent brings', () => {
    // An agent whose queue never held an input has no snapshot, so its first one can be a live send.
    const store = createAgentInputQueueStore()
    vi.advanceTimersByTime(1000)
    store.apply('a1', snapshot(1n, [
      ['m1', AgentInputState.QUEUED],
    ]))
    expect(store.arrival('a1', 'm1')).toEqual({
      at: performance.now(),
      turnActive: false,
      queuePaused: false,
      states: [AgentInputState.QUEUED],
    })
  })

  it('records what the snapshot that brings an input states about the agent', () => {
    const store = createAgentInputQueueStore()
    store.apply('a1', snapshot(1n, [
      ['m1', AgentInputState.QUEUED],
    ], { activeTurn: true }))
    store.apply('a1', snapshot(2n, [
      ['m1', AgentInputState.QUEUED],
      ['m2', AgentInputState.QUEUED],
    ], { pauseReason: AgentInputQueuePauseReason.MANUAL }))
    expect(store.arrival('a1', 'm1')).toMatchObject({ turnActive: true, queuePaused: false })
    expect(store.arrival('a1', 'm2')).toMatchObject({ turnActive: false, queuePaused: true })
  })

  it('keeps the arrival through later snapshots, and adds each new state once', () => {
    const store = createAgentInputQueueStore()
    store.apply('a1', snapshot(1n, [
      ['m1', AgentInputState.QUEUED],
    ]))
    const at = store.arrival('a1', 'm1')!.at
    vi.advanceTimersByTime(30)
    // The snapshot of the dispatch states an active turn: the arrival keeps what the first snapshot stated.
    store.apply('a1', snapshot(2n, [
      ['m1', AgentInputState.DISPATCHING],
    ], { activeTurn: true }))
    store.apply('a1', snapshot(3n, [
      ['m1', AgentInputState.FAILED],
    ]))
    store.apply('a1', snapshot(4n, [
      ['m1', AgentInputState.QUEUED],
    ]))
    expect(store.arrival('a1', 'm1')).toEqual({
      at,
      turnActive: false,
      queuePaused: false,
      states: [AgentInputState.QUEUED, AgentInputState.DISPATCHING, AgentInputState.FAILED],
    })
  })

  it('records an input that a later snapshot adds beside a known one', () => {
    const store = createAgentInputQueueStore()
    store.apply('a1', snapshot(1n, [
      ['m1', AgentInputState.QUEUED],
    ], { activeTurn: true }))
    vi.advanceTimersByTime(200)
    store.apply('a1', snapshot(2n, [
      ['m1', AgentInputState.QUEUED],
      ['m2', AgentInputState.QUEUED],
    ], { activeTurn: true }))
    expect(store.arrival('a1', 'm2')?.at).toBe(performance.now())
    expect(store.arrival('a1', 'm1')!.at).toBe(performance.now() - 200)
  })

  it('drops the arrival of an input that left the queue, so a later input with its id is new', () => {
    const store = createAgentInputQueueStore()
    store.apply('a1', snapshot(1n, [
      ['m1', AgentInputState.DISPATCHING],
    ]))
    store.apply('a1', snapshot(2n, []))
    expect(store.arrival('a1', 'm1')).toBeUndefined()
    vi.advanceTimersByTime(50)
    store.apply('a1', snapshot(3n, [
      ['m1', AgentInputState.QUEUED],
    ]))
    expect(store.arrival('a1', 'm1')).toMatchObject({
      at: performance.now(),
      states: [AgentInputState.QUEUED],
    })
  })

  it('records nothing for a snapshot that it refuses', () => {
    const store = createAgentInputQueueStore()
    store.apply('a1', snapshot(5n, []))
    expect(store.apply('a1', snapshot(4n, [
      ['m1', AgentInputState.QUEUED],
    ]))).toBe(false)
    expect(store.arrival('a1', 'm1')).toBeUndefined()
    const closed = createAgentInputQueueStore(() => false)
    expect(closed.apply('a1', snapshot(1n, [
      ['m1', AgentInputState.QUEUED],
    ]))).toBe(false)
    expect(closed.arrival('a1', 'm1')).toBeUndefined()
  })

  it('keeps the arrival when the same revision arrives again', () => {
    const store = createAgentInputQueueStore()
    store.apply('a1', snapshot(1n, [
      ['m1', AgentInputState.QUEUED],
    ]))
    const first = store.arrival('a1', 'm1')
    vi.advanceTimersByTime(100)
    store.apply('a1', snapshot(1n, [
      ['m1', AgentInputState.QUEUED],
    ]))
    expect(store.arrival('a1', 'm1')).toBe(first)
  })

  it('keeps the arrivals of each agent apart, and forgets them with the agent', () => {
    const store = createAgentInputQueueStore()
    store.apply('a1', snapshot(1n, [
      ['m1', AgentInputState.QUEUED],
    ]))
    store.apply('a2', snapshot(1n, [
      ['m1', AgentInputState.QUEUED],
    ], { activeTurn: true }))
    expect(store.arrival('a1', 'm1')?.turnActive).toBe(false)
    expect(store.arrival('a2', 'm1')?.turnActive).toBe(true)
    store.clearAgent('a1')
    expect(store.arrival('a1', 'm1')).toBeUndefined()
    expect(store.arrival('a2', 'm1')).toBeDefined()
  })

  it('records the arrival before the snapshot reaches a reader', () => {
    const store = createAgentInputQueueStore()
    const seen: unknown[] = []
    store.onApply(agentId => seen.push(store.arrival(agentId, 'm1')))
    store.apply('a1', snapshot(1n, [
      ['m1', AgentInputState.QUEUED],
    ]))
    expect(seen).toEqual([
      expect.objectContaining({
        states: [AgentInputState.QUEUED],
      }),
    ])
  })
})
