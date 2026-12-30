import type { SyncCommandEnvelope, SyncDispatchOutcome } from './syncEngine'
import { batch, createEffect, createRoot, createSignal, untrack } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { floorLaneClientSeq, getTabInstanceId, laneClientId, nextLaneClientSeq, resetTabInstanceIdForTest } from './clientId'
import { cmpStr, generateId } from './id'
import { createSyncEngine } from './syncEngine'

interface CounterState {
  value: number
  label: string
}

type CounterCmd
  = | { type: 'add', delta: number }
    | { type: 'label', label: string }

function reduceCounter(state: CounterState, cmd: CounterCmd): CounterState {
  switch (cmd.type) {
    case 'add':
      return { ...state, value: state.value + cmd.delta }
    case 'label':
      return { ...state, label: cmd.label }
  }
}

describe('sync primitives: id and clientId', () => {
  it('returns 48-char alphanumeric IDs from generateId and compares bytewise in cmpStr', () => {
    const a = generateId()
    const b = generateId()
    expect(a).toMatch(/^[A-Z0-9]{48}$/i)
    expect(b).toMatch(/^[A-Z0-9]{48}$/i)
    expect(a).not.toBe(b)
    expect(cmpStr('a', 'b')).toBe(-1)
    expect(cmpStr('b', 'a')).toBe(1)
    expect(cmpStr('same', 'same')).toBe(0)
  })

  it('keeps tabInstanceId in module memory (never sessionStorage) and namespaces lanes', () => {
    const id = resetTabInstanceIdForTest()
    expect(id).toMatch(/^[A-Z0-9]{48}$/i)
    expect(getTabInstanceId()).toBe(id)
    expect(laneClientId('layout')).toBe(`${id}:layout`)
    expect(laneClientId('worker-meta')).toBe(`${id}:worker-meta`)
    expect(globalThis.sessionStorage?.length ?? 0).toBe(0)
  })

  it('ignores non-positive/non-finite floors in floorLaneClientSeq and never regresses the lane counter', () => {
    resetTabInstanceIdForTest('tab-floor-edge-cases')
    floorLaneClientSeq('layout', 0)
    floorLaneClientSeq('layout', -5)
    floorLaneClientSeq('layout', Number.NaN)
    floorLaneClientSeq('layout', Number.POSITIVE_INFINITY)
    expect(nextLaneClientSeq('layout')).toBe(1n)

    floorLaneClientSeq('layout', 10.9)
    expect(nextLaneClientSeq('layout')).toBe(11n)

    // Lower floor must never regress the counter.
    floorLaneClientSeq('layout', 3n)
    expect(nextLaneClientSeq('layout')).toBe(12n)

    // Higher bigint floor advances the counter.
    floorLaneClientSeq('layout', 50n)
    expect(nextLaneClientSeq('layout')).toBe(51n)
  })
})

describe('createSyncEngine', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    resetTabInstanceIdForTest('tabInstanceId00000000000000000000000000000000001')
  })

  it('settles a batch, flush and subsequent dispatch when a settlement observer throws', async () => {
    const first = deferred<SyncDispatchOutcome[]>()
    const dispatch = vi.fn((entries: readonly SyncCommandEnvelope<CounterCmd>[]) => {
      if (entries[0]!.cmd.type === 'label')
        return first.promise
      return Promise.resolve(entries.map(() => ({
        kind: 'committed' as const,
        value: undefined,
        ackedClientSeq: entries.at(-1)!.clientSeq,
      })))
    })
    const observer = vi.fn((entry: SyncCommandEnvelope<CounterCmd>) => {
      if (entry.cmd.type === 'add' && entry.cmd.delta === 1)
        throw new Error('observer failed')
    })
    const engine = createSyncEngine({
      lane: 'layout',
      initialState: { value: 0, label: '' },
      reducer: reduceCounter,
      send: dispatch,
      onSettled: observer,
    })
    const blocker = engine.enqueue({ type: 'label', label: 'held' })
    engine.flushNow()
    const a = engine.commit({ type: 'add', delta: 1 }, { batchable: true })
    const b = engine.commit({ type: 'add', delta: 2 }, { batchable: true })
    first.resolve([{ kind: 'committed', value: undefined, ackedClientSeq: blocker }])
    await expect(Promise.all([a, b])).resolves.toMatchObject([{ kind: 'committed' }, { kind: 'committed' }])
    expect(observer).toHaveBeenCalledTimes(3)
    await expect(engine.commit({ type: 'add', delta: 3 })).resolves.toMatchObject({ kind: 'committed' })
    expect(dispatch).toHaveBeenCalledTimes(3)
    engine.dispose()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  /**
   * The same-tick contract holds inside a Solid update too.
   *
   * Solid defers a computation that a signal write marks stale until the update
   * that wrote it ends. solid-dnd calls its drop handler from an effect, and a
   * drop that moves a tab and then asks whether the source tile is empty reads
   * `speculative()` on the next line -- so a state that a deferred computation
   * maintains still shows the tab where it was.
   */
  describe('inside a Solid update', () => {
    function counterEngine() {
      return createSyncEngine<CounterState, CounterCmd>({
        lane: 'layout',
        initialState: { value: 0, label: 'init' },
        reducer: reduceCounter,
        send: async entries => entries.map(() => ({ kind: 'committed', value: undefined })),
      })
    }

    it('publishes a placement and its projected command together', async () => {
      const engine = counterEngine()
      const [allocated, setAllocated] = createSignal(false)
      const observed: number[] = []
      const dispose = createRoot((dispose) => {
        createEffect(() => {
          if (allocated())
            observed.push(engine.speculative().value)
        })
        return dispose
      })
      const done = engine.commit({ type: 'add', delta: 3 }, { onAllocated: () => setAllocated(true) })
      expect(observed).toEqual([3])
      dispose()
      await done
      engine.dispose()
    })

    it('updates speculative() on the line after enqueue() in an effect', () => {
      const engine = counterEngine()
      const seen: number[] = []
      const [trigger, setTrigger] = createSignal(0)
      const dispose = createRoot((disposeRoot) => {
        createEffect(() => {
          if (trigger() === 0)
            return
          untrack(() => {
            engine.enqueue({ type: 'add', delta: 5 })
            seen.push(engine.speculative().value)
            engine.enqueue({ type: 'add', delta: 3 })
            seen.push(engine.speculative().value)
          })
        })
        return disposeRoot
      })
      setTrigger(1)
      expect(seen).toEqual([5, 8])
      dispose()
      engine.dispose()
    })

    it('updates speculative() on the line after enqueue() in a batch', () => {
      const engine = counterEngine()
      let inside = -1
      batch(() => {
        engine.enqueue({ type: 'add', delta: 5 })
        inside = engine.speculative().value
      })
      expect(inside).toBe(5)
      expect(engine.speculative().value).toBe(5)
      engine.dispose()
    })

    it('updates confirmed() on the line after applyAuthoritative() in a batch', () => {
      const engine = counterEngine()
      let inside = -1
      batch(() => {
        engine.applyAuthoritative({ value: 7, label: 'init' }, 0)
        inside = engine.confirmed().value
      })
      expect(inside).toBe(7)
      engine.dispose()
    })
  })

  it('updates speculative() synchronously on enqueue() and drops overlay on applyAuthoritative()', async () => {
    const sent: SyncCommandEnvelope<CounterCmd>[][] = []
    const engine = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 0, label: 'init' },
      reducer: reduceCounter,
      send: async (entries) => {
        sent.push([...entries])
        return entries.map(() => ({ kind: 'committed', value: undefined }))
      },
    })

    const seq1 = engine.enqueue({ type: 'add', delta: 5 })
    expect(seq1).toBe(1)
    // Synchronous update on the very next line (same-tick chain contract).
    expect(engine.speculative().value).toBe(5)
    expect(engine.confirmed().value).toBe(0)

    const seq2 = engine.enqueue({ type: 'add', delta: 3 })
    expect(seq2).toBe(2)
    expect(engine.speculative().value).toBe(8)

    // Coalesce window hasn't fired yet.
    expect(sent).toHaveLength(0)

    await vi.advanceTimersByTimeAsync(16)
    expect(sent).toHaveLength(1)
    expect(sent[0]!.map(e => e.clientSeq)).toEqual([1, 2])
    expect(sent[0]![0]!.clientId).toBe('tabInstanceId00000000000000000000000000000000001:layout')
    // Both commands returned HTTP committed, so confirmed() advances immediately
    // even before the WebSocket delta echoes acked_client_seq.
    expect(engine.confirmed().value).toBe(8)
    expect(engine.speculative().value).toBe(8)

    // Authoritative push acks seq 1 first; seq 2 stays committed_awaiting_ack
    // so confirmed() and speculative() stay at 8 without reverting.
    engine.applyAuthoritative({ value: 5, label: 'init' }, 1)
    expect(engine.confirmed().value).toBe(8)
    expect(engine.speculative().value).toBe(8)
    expect(engine.pendingCount()).toBe(1)

    // Authoritative push acks seq 2, dropping all pending overlays with zero flicker.
    engine.applyAuthoritative({ value: 8, label: 'init' }, 2)
    expect(engine.confirmed().value).toBe(8)
    expect(engine.speculative().value).toBe(8)
    expect(engine.pendingCount()).toBe(0)

    engine.dispose()
  })

  it('coalesces queued enqueue() commands sharing coalesceKey within the 16 ms window', async () => {
    const sent: SyncCommandEnvelope<CounterCmd>[][] = []
    const engine = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 0, label: '' },
      reducer: reduceCounter,
      send: async (entries) => {
        sent.push([...entries])
        return entries.map(() => ({ kind: 'committed', value: undefined }))
      },
    })

    engine.enqueue({ type: 'label', label: 'a' }, { coalesceKey: 'rename' })
    expect(engine.speculative().label).toBe('a')
    const latestSeq = engine.enqueue({ type: 'label', label: 'ab' }, { coalesceKey: 'rename' })
    expect(engine.speculative().label).toBe('ab')
    expect(engine.pendingCount()).toBe(1)

    await vi.advanceTimersByTimeAsync(16)
    expect(sent).toHaveLength(1)
    expect(sent[0]).toHaveLength(1)
    expect(sent[0]![0]!.clientSeq).toBe(latestSeq)
    expect(sent[0]![0]!.cmd).toEqual({ type: 'label', label: 'ab' })

    engine.dispose()
  })

  it('handles partial batch rejection without dropping sibling committed or later pending commands', async () => {
    let resolveFirst!: (outcomes: SyncDispatchOutcome[]) => void
    let calls = 0
    const engine = createSyncEngine<CounterState, CounterCmd>({
      lane: 'workspaces',
      initialState: { value: 10, label: 'start' },
      reducer: reduceCounter,
      send: (entries) => {
        calls++
        if (calls === 1) {
          return new Promise<SyncDispatchOutcome[]>((resolve) => {
            resolveFirst = resolve
          })
        }
        return Promise.resolve(entries.map(() => ({ kind: 'committed' as const, value: undefined })))
      },
    })

    engine.enqueue({ type: 'add', delta: 5 })
    engine.enqueue({ type: 'label', label: 'bad' })
    await vi.advanceTimersByTimeAsync(16)
    expect(calls).toBe(1)

    // Queue a 3rd command while the first batch is in flight.
    engine.enqueue({ type: 'add', delta: 2 })
    expect(engine.speculative()).toEqual({ value: 17, label: 'bad' })

    // Command 1 commits, command 2 is rejected.
    resolveFirst([
      { kind: 'committed', value: undefined },
      { kind: 'rejected', reason: 'invalid label' },
    ])
    await Promise.resolve()
    await Promise.resolve()

    // Rejected label reverted; command 1 (+5) and command 3 (+2) remain active.
    expect(engine.speculative()).toEqual({ value: 17, label: 'start' })
    expect(calls).toBe(2)

    engine.applyAuthoritative({ value: 17, label: 'start' }, 3)
    expect(engine.pendingCount()).toBe(0)
    expect(engine.speculative()).toEqual({ value: 17, label: 'start' })

    engine.dispose()
  })

  it('commit() preserves caller idempotencyKey, reverts on unknown transport error without wedging FIFO', async () => {
    const seenKeys: string[] = []
    let failNext = true
    const engine = createSyncEngine<CounterState, CounterCmd, string>({
      lane: 'layout',
      initialState: { value: 0, label: 'init' },
      reducer: reduceCounter,
      send: async (entries) => {
        seenKeys.push(...entries.map(e => e.idempotencyKey))
        if (failNext) {
          failNext = false
          throw new Error('network reset')
        }
        return entries.map(() => ({ kind: 'committed' as const, value: 'ok' }))
      },
    })

    const p1 = engine.commit({ type: 'add', delta: 10 }, { idempotencyKey: 'pin-idem-1' })
    expect(engine.speculative().value).toBe(10)

    const outcome1 = await p1
    expect(outcome1.kind).toBe('unknown')
    if (outcome1.kind === 'unknown') {
      expect(outcome1.idempotencyKey).toBe('pin-idem-1')
    }
    // Reverted overlay and removed from active FIFO lane so next gesture works.
    expect(engine.speculative().value).toBe(0)
    expect(engine.pendingCount()).toBe(0)

    const p2 = engine.commit({ type: 'add', delta: 10 }, { idempotencyKey: 'pin-idem-1' })
    const outcome2 = await p2
    expect(outcome2).toEqual({ kind: 'committed', value: 'ok' })
    expect(seenKeys).toEqual(['pin-idem-1', 'pin-idem-1'])

    engine.dispose()
  })

  it('applies no optimistic overlay in submitConfirmed and resolves on server confirmation', async () => {
    let resolveSend!: (outcomes: SyncDispatchOutcome<number>[]) => void
    const engine = createSyncEngine<CounterState, CounterCmd, number>({
      lane: 'layout',
      initialState: { value: 1, label: 'init' },
      reducer: reduceCounter,
      send: () => new Promise((resolve) => {
        resolveSend = resolve
      }),
    })

    const p = engine.submitConfirmed({ type: 'add', delta: 99 })
    expect(engine.speculative().value).toBe(1)

    resolveSend([
      { kind: 'committed', value: 42 },
    ])
    expect(await p).toEqual({ kind: 'committed', value: 42 })
    expect(engine.pendingCount()).toBe(0)

    engine.dispose()
  })

  it('replays the exact envelope once in submitConfirmed after an ambiguous transport failure', async () => {
    const attempts: SyncCommandEnvelope<CounterCmd>[] = []
    const engine = createSyncEngine<CounterState, CounterCmd, number>({
      lane: 'layout',
      initialState: { value: 1, label: 'init' },
      reducer: reduceCounter,
      classifyError: () => 'unknown',
      send: async (entries) => {
        attempts.push(entries[0]!)
        if (attempts.length === 1) {
          // Simulate UserEvents echo arriving before the HTTP reply drops.
          engine.applyAuthoritative({ value: 100, label: 'init' }, entries[0]!.clientSeq)
          throw new Error('connection reset')
        }
        return [
          { kind: 'committed', value: 77 },
        ]
      },
    })

    const outcome = await engine.submitConfirmed({ type: 'add', delta: 99 })
    expect(outcome).toEqual({ kind: 'committed', value: 77 })
    expect(attempts).toHaveLength(2)
    expect(attempts[1]).toEqual(attempts[0])
    expect(engine.pendingCount()).toBe(0)

    engine.dispose()
  })

  it('dispatches submitConfirmed alone without retrying definitive rejections', async () => {
    const batches: SyncCommandEnvelope<CounterCmd>[][] = []
    const refusal = new Error('permission denied')
    const engine = createSyncEngine<CounterState, CounterCmd, number>({
      lane: 'layout',
      initialState: { value: 0, label: 'init' },
      reducer: reduceCounter,
      classifyError: () => 'rejected',
      send: async (entries) => {
        batches.push([...entries])
        if (entries[0]!.cmd.type === 'label')
          throw refusal
        return entries.map(() => ({ kind: 'committed' as const, value: 1 }))
      },
    })

    engine.enqueue({ type: 'add', delta: 2 })
    const outcome = await engine.submitConfirmed({ type: 'label', label: 'refused' })
    expect(outcome).toEqual({ kind: 'rejected', reason: refusal })
    expect(batches).toHaveLength(2)
    expect(batches[0]).toHaveLength(1)
    expect(batches[0]![0]!.cmd).toEqual({ type: 'add', delta: 2 })
    expect(batches[1]).toHaveLength(1)
    expect(batches[1]![0]!.cmd).toEqual({ type: 'label', label: 'refused' })

    engine.dispose()
  })

  it('re-queues unsettled idempotent commands when worker bootId changes', async () => {
    const dispatches: Array<{ seq: number, cmd: CounterCmd }> = []
    let holdFirst!: (outcomes: SyncDispatchOutcome[]) => void
    let callNum = 0
    const engine = createSyncEngine<CounterState, CounterCmd>({
      lane: 'worker-meta',
      initialState: { value: 0, label: 'old' },
      reducer: reduceCounter,
      send: (entries) => {
        callNum++
        for (const e of entries) dispatches.push({ seq: e.clientSeq, cmd: e.cmd })
        if (callNum === 1) {
          return new Promise<SyncDispatchOutcome[]>((resolve) => {
            holdFirst = resolve
          })
        }
        return Promise.resolve(entries.map(() => ({ kind: 'committed' as const, value: undefined })))
      },
    })

    engine.applyAuthoritative({ value: 0, label: 'old' }, 0, { bootId: 'boot-1' })
    engine.enqueue({ type: 'label', label: 'new-name' })
    await vi.advanceTimersByTimeAsync(16)
    expect(dispatches).toHaveLength(1)

    // Worker restarts with a new bootId while command 1 is still unsettled.
    engine.applyAuthoritative({ value: 0, label: 'old' }, 0, { bootId: 'boot-2' })
    await Promise.resolve()
    expect(dispatches).toHaveLength(2)
    expect(dispatches[1]!.cmd).toEqual({ type: 'label', label: 'new-name' })
    expect(dispatches[1]!.seq).toBeGreaterThan(dispatches[0]!.seq)
    expect(engine.speculative().label).toBe('new-name')

    // Stale resolution from boot-1 must be ignored.
    holdFirst([
      { kind: 'rejected', reason: 'stale boot' },
    ])
    await Promise.resolve()
    expect(engine.speculative().label).toBe('new-name')

    // Authoritative push from boot-2 confirms the re-queued command.
    engine.applyAuthoritative({ value: 0, label: 'new-name' }, dispatches[1]!.seq, { bootId: 'boot-2' })
    expect(engine.pendingCount()).toBe(0)
    expect(engine.confirmed().label).toBe('new-name')

    engine.dispose()
  })

  it('dispatches immediately on flushNow({ unload: true }) and clears state on reset', async () => {
    const unloadFlags: boolean[] = []
    const engine = createSyncEngine<CounterState, CounterCmd>({
      lane: 'prefs',
      initialState: { value: 0, label: 'a' },
      reducer: reduceCounter,
      send: async (entries, opts) => {
        unloadFlags.push(opts.unload)
        return entries.map(() => ({ kind: 'committed' as const, value: undefined }))
      },
    })

    engine.enqueue({ type: 'add', delta: 4 })
    engine.flushNow({ unload: true })
    await Promise.resolve()
    expect(unloadFlags).toEqual([true])

    engine.reset({ value: 0, label: 'empty' })
    expect(engine.confirmed()).toEqual({ value: 0, label: 'empty' })
    expect(engine.speculative()).toEqual({ value: 0, label: 'empty' })
    expect(engine.pendingCount()).toBe(0)

    engine.dispose()
  })

  it('keeps clientSeq strictly above ackedClientSeq and monotonic across engine recreation on the same tabInstanceId', async () => {
    const sent1: number[] = []
    const engine1 = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 0, label: 'init' },
      reducer: reduceCounter,
      send: async (entries) => {
        sent1.push(...entries.map(e => e.clientSeq))
        return entries.map(() => ({ kind: 'committed' as const, value: undefined }))
      },
    })

    // Authoritative push reports a higher ack watermark (e.g. after remount).
    engine1.applyAuthoritative({ value: 10, label: 'server' }, 25)
    const seqAfterAck = engine1.enqueue({ type: 'add', delta: 5 })
    expect(seqAfterAck).toBeGreaterThan(25)
    expect(engine1.speculative().value).toBe(15)

    // A stale authoritative echo at ack=25 must keep the optimistic entry alive.
    engine1.applyAuthoritative({ value: 10, label: 'server' }, 25)
    expect(engine1.speculative().value).toBe(15)
    expect(engine1.pendingCount()).toBe(1)

    await vi.advanceTimersByTimeAsync(16)
    expect(sent1).toEqual([seqAfterAck])
    engine1.applyAuthoritative({ value: 15, label: 'server' }, seqAfterAck)
    expect(engine1.pendingCount()).toBe(0)
    engine1.dispose()

    // Recreate a brand-new engine on the same lane + tabInstanceId (without page reload):
    // next clientSeq must continue monotonically past seqAfterAck even before bootstrap arrives.
    const sent2: number[] = []
    const engine2 = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 15, label: 'server' },
      reducer: reduceCounter,
      send: async (entries) => {
        sent2.push(...entries.map(e => e.clientSeq))
        return entries.map(() => ({ kind: 'committed' as const, value: undefined }))
      },
    })
    const seqRecreated = engine2.enqueue({ type: 'add', delta: 1 })
    expect(seqRecreated).toBeGreaterThan(seqAfterAck)
    // Stale echo with the previous engine's acked seq must NOT drop the new optimistic entry.
    engine2.applyAuthoritative({ value: 15, label: 'server' }, seqAfterAck)
    expect(engine2.speculative().value).toBe(16)
    expect(engine2.pendingCount()).toBe(1)
    engine2.dispose()
  })

  it('preserves monotonic clientSeq order on coalesced enqueue', async () => {
    const sent: SyncCommandEnvelope<CounterCmd>[][] = []
    const failures: Array<{ cmd: CounterCmd, kind: string }> = []
    const engine = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 0, label: 'init' },
      reducer: reduceCounter,
      onCommandFailure: (cmd, outcome) => failures.push({ cmd, kind: outcome.kind }),
      send: async (entries) => {
        sent.push([...entries])
        return entries.map(e =>
          e.cmd.type === 'label' && e.cmd.label === 'final-fail'
            ? { kind: 'rejected' as const, reason: 'bad label' }
            : { kind: 'committed' as const, value: undefined },
        )
      },
    })

    engine.enqueue({ type: 'label', label: 'first' }, { coalesceKey: 'lbl' })
    const seq2 = engine.enqueue({ type: 'add', delta: 5 })
    const seq3 = engine.enqueue({ type: 'label', label: 'final-fail' }, { coalesceKey: 'lbl' })
    expect(seq3).toBeGreaterThan(seq2)

    engine.flushNow()
    await vi.runAllTimersAsync()
    expect(sent).toHaveLength(1)
    expect(sent[0]!.map(e => e.clientSeq)).toEqual([seq2, seq3])
    expect(failures).toEqual([{ cmd: { type: 'label', label: 'final-fail' }, kind: 'rejected' }])

    engine.dispose()
  })

  it('settles non-requeued promises, drops committed_awaiting_ack, and re-dispatches queued entries on bootChanged', async () => {
    let callCount = 0
    let resolveInFlight!: (outcomes: SyncDispatchOutcome<string>[]) => void
    const dispatches: Array<{ seq: number, cmd: CounterCmd }> = []
    const failures: CounterCmd[] = []
    const engine = createSyncEngine<CounterState, CounterCmd, string>({
      lane: 'worker-meta',
      initialState: { value: 0, label: 'init' },
      reducer: reduceCounter,
      onCommandFailure: cmd => failures.push(cmd),
      send: (entries) => {
        callCount++
        for (const e of entries) dispatches.push({ seq: e.clientSeq, cmd: e.cmd })
        if (callCount === 1) {
          return Promise.resolve(entries.map(() => ({ kind: 'committed' as const, value: 'ok' })))
        }
        if (callCount === 2) {
          return new Promise<SyncDispatchOutcome<string>[]>((resolve) => {
            resolveInFlight = resolve
          })
        }
        return Promise.resolve(entries.map(() => ({ kind: 'rejected' as const, reason: 'post-boot-reject' })))
      },
    })

    engine.applyAuthoritative({ value: 0, label: 'init' }, 0, { bootId: 'boot-1' })

    // 1. Committed entry awaiting ack must NOT be re-dispatched on bootChanged.
    const committedOutcome = await engine.commit({ type: 'add', delta: 1 })
    expect(committedOutcome).toEqual({ kind: 'committed', value: 'ok' })

    // 2. Non-requeued submitConfirmed in flight must settle (not hang) on bootChanged.
    const submitPromise = engine.submitConfirmed({ type: 'label', label: 'confirm-only' })
    // 3. Queued entry re-dispatches after boot change and reports failure if rejected.
    engine.enqueue({ type: 'label', label: 'queued-after' })

    engine.applyAuthoritative({ value: 1, label: 'init' }, 0, { bootId: 'boot-2' })

    const settled = await submitPromise
    expect(settled.kind).toBe('unknown')
    await Promise.resolve()
    expect(failures).toEqual([{ type: 'label', label: 'queued-after' }])
    // Only queued-after should have been re-dispatched after boot-2 (not the already-committed add).
    expect(dispatches.slice(2).map(d => d.cmd)).toEqual([
      { type: 'label', label: 'queued-after' },
    ])

    // Settling old boot-1 request must be a safe no-op.
    resolveInFlight([
      { kind: 'committed', value: 'late' },
    ])
    await Promise.resolve()

    engine.dispose()
  })

  describe('a reply that acknowledges its command before the pushed state shows it', () => {
    const counterEngine = (applyCommittedValue = false) => createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 0, label: '' },
      reducer: reduceCounter,
      send: async entries => entries.map(entry => ({ kind: 'committed' as const, value: undefined, ackedClientSeq: entry.clientSeq })),
      ...(applyCommittedValue
        ? {
            applyCommittedValue: (state: CounterState, cmd: CounterCmd) => reduceCounter(state, cmd),
          }
        : {}),
    })

    it('keeps the change on screen until a push includes it', async () => {
      const engine = counterEngine()
      const base = engine.ackedClientSeq()
      const seq = engine.enqueue({ type: 'add', delta: 5 })
      await vi.advanceTimersByTimeAsync(16)
      expect(engine.ackedClientSeq()).toBe(seq)
      expect(engine.speculative().value).toBe(5)

      // A push from before the command, such as the change of another client.
      engine.applyAuthoritative({ value: 100, label: '' }, base)
      expect(engine.speculative().value).toBe(105)

      engine.applyAuthoritative({ value: 105, label: '' }, seq)
      expect(engine.speculative().value).toBe(105)
      expect(engine.pendingCount()).toBe(0)
      engine.dispose()
    })

    it('drops the command at the reply when the engine writes the committed value itself', async () => {
      const engine = counterEngine(true)
      engine.enqueue({ type: 'add', delta: 5 })
      await vi.advanceTimersByTimeAsync(16)
      expect(engine.speculative().value).toBe(5)
      expect(engine.pendingCount()).toBe(0)
      engine.dispose()
    })
  })

  it.each(['reset', 'dispose'] as const)('settles an acknowledged request once on %s before its reply', async (end) => {
    const reply = deferred<SyncDispatchOutcome[]>()
    const completed = vi.fn()
    let sent!: SyncCommandEnvelope<CounterCmd>
    const engine = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 0, label: '' },
      reducer: reduceCounter,
      send: (entries) => {
        sent = entries[0]!
        return reply.promise
      },
    })
    void engine.submitConfirmed({ type: 'add', delta: 1 }).then(completed)
    engine.applyAuthoritative({ value: 1, label: '' }, sent.clientSeq)
    expect(engine.pendingCount()).toBe(0)
    if (end === 'reset')
      engine.reset({ value: 0, label: 'new' })
    else
      engine.dispose()
    reply.resolve([{ kind: 'committed', value: undefined }])
    await vi.runAllTimersAsync()
    expect(completed).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ kind: 'unknown', idempotencyKey: sent.idempotencyKey }))
    if (end === 'reset') {
      expect(engine.confirmed()).toEqual({ value: 0, label: 'new' })
      engine.dispose()
    }
  })

  it('preserves a queued label and its key after a page hide exposes it', async () => {
    const first = deferred<void>()
    const duplicate = deferred<void>()
    const requests: SyncCommandEnvelope<CounterCmd>[][] = []
    const keys = new Set<string>()
    let saved = { value: 0, label: '' }
    const engine = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: saved,
      reducer: reduceCounter,
      send: async (entries) => {
        requests.push([...entries])
        if (requests.length === 1)
          await first.promise
        else if (requests.length === 2)
          await duplicate.promise
        return entries.map((entry) => {
          if (!keys.has(entry.idempotencyKey)) {
            keys.add(entry.idempotencyKey)
            saved = reduceCounter(saved, entry.cmd)
          }
          return { kind: 'committed' as const, value: undefined }
        })
      },
    })
    engine.enqueue({ type: 'add', delta: 1 })
    engine.flushNow()
    engine.enqueue({ type: 'label', label: 'old' }, { coalesceKey: 'label' })
    engine.flushNow({ unload: true })
    expect(requests[1]).toHaveLength(2)
    engine.enqueue({ type: 'label', label: 'new' }, { coalesceKey: 'label' })
    first.resolve()
    await vi.runAllTimersAsync()
    const normal = requests.slice(2).flat()
    expect.soft(normal[0]?.idempotencyKey).toBe(requests[1]![1]!.idempotencyKey)
    expect.soft(normal.map(entry => entry.cmd)).toEqual([{ type: 'label', label: 'old' }, { type: 'label', label: 'new' }])
    duplicate.resolve()
    await vi.runAllTimersAsync()
    expect(saved).toEqual({ value: 1, label: 'new' })
    engine.dispose()
  })

  it('keeps an early acknowledgment and an identical retry from clearing unload exposure', async () => {
    const replies: ReturnType<typeof deferred<SyncDispatchOutcome[]>>[] = []
    const send = vi.fn((entries: readonly SyncCommandEnvelope<CounterCmd>[], opts: { unload: boolean, duplicateUnload?: boolean }) => {
      if (opts.duplicateUnload)
        return Promise.resolve(entries.map(() => ({ kind: 'committed' as const, value: undefined })))
      const reply = deferred<SyncDispatchOutcome[]>()
      replies.push(reply)
      return reply.promise
    })
    const applyBatch = vi.fn((state: CounterState) => state)
    const engine = createSyncEngine({
      lane: 'layout',
      initialState: { value: 0, label: '' },
      reducer: reduceCounter,
      canResend: cmd => cmd.type !== 'label' || cmd.label !== 'unsafe',
      send,
      applyBatch,
    })
    const first = engine.commit({ type: 'add', delta: 1 }, { retryOnceOnUnknown: true })
    let last = 0
    const unsafe = engine.commit({ type: 'label', label: 'unsafe' }, { onAllocated: seq => last = seq })
    const third = engine.commit({ type: 'add', delta: 3 }, { onAllocated: seq => last = seq })
    const original = send.mock.calls[0]![0]
    const firstSeq = original[0]!.clientSeq
    engine.flushNow({ unload: true })
    engine.applyAuthoritative({ value: 1, label: '' }, firstSeq)
    engine.flushNow({ unload: true })
    expect(send.mock.calls.slice(1)).toEqual([[original, { unload: true, duplicateUnload: true }]])
    replies[0]!.reject(new Error('the first response was lost'))
    await vi.runAllTimersAsync()
    expect(send.mock.calls[2]).toEqual([original, { unload: false }])
    replies[1]!.resolve([{ kind: 'committed', value: undefined, ackedClientSeq: firstSeq }])
    await expect(first).resolves.toMatchObject({ kind: 'committed' })
    expect(applyBatch).toHaveBeenCalledExactlyOnceWith(expect.anything(), original, expect.anything(), false)
    const forwarded = send.mock.calls[3]!
    expect(forwarded[1]).toEqual({ unload: false })
    expect(forwarded[0].map(entry => entry.cmd)).toEqual([{ type: 'label', label: 'unsafe' }, { type: 'add', delta: 3 }])
    replies[2]!.resolve(forwarded[0].map(() => ({ kind: 'committed', value: undefined, ackedClientSeq: last })))
    await expect(Promise.all([unsafe, third])).resolves.toMatchObject([{ kind: 'committed' }, { kind: 'committed' }])
    expect(send).toHaveBeenCalledTimes(4)
    engine.dispose()
  })

  // The browser cancels an ordinary request of a page that goes away.
  it('sends the commands in flight again, then the queued ones, when the page goes away', async () => {
    const dispatches: Array<{ unload: boolean, cmds: CounterCmd[], keys: string[] }> = []
    let resolveFirst!: (outcomes: SyncDispatchOutcome[]) => void
    const engine = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 0, label: '' },
      reducer: reduceCounter,
      send: (entries, opts) => {
        dispatches.push({
          unload: opts.unload,
          cmds: entries.map(e => e.cmd),
          keys: entries.map(e => e.idempotencyKey),
        })
        if (dispatches.length === 1) {
          return new Promise<SyncDispatchOutcome[]>((resolve) => {
            resolveFirst = resolve
          })
        }
        return Promise.resolve(entries.map(() => ({ kind: 'committed' as const, value: undefined })))
      },
    })

    engine.enqueue({ type: 'add', delta: 1 })
    await vi.advanceTimersByTimeAsync(16)
    expect(dispatches).toHaveLength(1)

    engine.enqueue({ type: 'add', delta: 2 })
    engine.flushNow({ unload: true })
    await Promise.resolve()

    expect(dispatches).toHaveLength(2)
    expect(dispatches[1]).toMatchObject({
      unload: true,
      cmds: [
        { type: 'add', delta: 1 },
        { type: 'add', delta: 2 },
      ],
    })
    // The same key, so the Hub runs the command once when both requests arrive.
    expect(dispatches[1]!.keys[0]).toBe(dispatches[0]!.keys[0])

    resolveFirst([
      { kind: 'committed', value: undefined },
    ])
    await Promise.resolve()
    engine.dispose()
  })

  it('does not repeat a request that already outlives the page', async () => {
    const dispatches: CounterCmd[][] = []
    const engine = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 0, label: '' },
      reducer: reduceCounter,
      send: (entries) => {
        dispatches.push(entries.map(e => e.cmd))
        return new Promise<SyncDispatchOutcome[]>(() => {})
      },
    })

    engine.enqueue({ type: 'add', delta: 1 })
    engine.flushNow({ unload: true })
    engine.flushNow({ unload: true })
    await Promise.resolve()

    expect(dispatches).toEqual([
      [
        { type: 'add', delta: 1 },
      ],
    ])
    engine.dispose()
  })

  it('does not wedge inFlight when onCommandFailure throws synchronously and settles waiters on dispose', async () => {
    let throwOnFail = true
    const sent: CounterCmd[] = []
    const engine = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 0, label: '' },
      reducer: reduceCounter,
      send: async (entries) => {
        sent.push(...entries.map(e => e.cmd))
        if (entries[0]!.cmd.type === 'label') {
          return [
            { kind: 'rejected', reason: 'boom' },
          ]
        }
        return entries.map(() => ({ kind: 'committed' as const, value: undefined }))
      },
      onCommandFailure: () => {
        if (throwOnFail) {
          throwOnFail = false
          throw new Error('listener threw')
        }
      },
    })

    engine.enqueue({ type: 'label', label: 'bad' })
    await vi.advanceTimersByTimeAsync(16)
    await Promise.resolve()

    // Subsequent commands must still dispatch (lane is not wedged).
    const outcome = await engine.commit({ type: 'add', delta: 3 })
    expect(outcome.kind).toBe('committed')
    expect(sent).toContainEqual({ type: 'add', delta: 3 })

    // dispose() must settle pending waiters and ignore late send completions.
    let resolveLate!: (outcomes: SyncDispatchOutcome[]) => void
    const lateCalls: number[] = []
    const engine2 = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 0, label: '' },
      reducer: reduceCounter,
      send: () => {
        lateCalls.push(1)
        return new Promise<SyncDispatchOutcome[]>((resolve) => {
          resolveLate = resolve
        })
      },
    })
    const commitP = engine2.commit({ type: 'add', delta: 1 })
    engine2.enqueue({ type: 'add', delta: 2 })
    engine2.dispose()
    const disposedOutcome = await commitP
    expect(disposedOutcome.kind).toBe('unknown')
    resolveLate([
      { kind: 'committed', value: undefined },
    ])
    await Promise.resolve()
    expect(lateCalls).toHaveLength(1)

    engine.dispose()
  })

  it('keeps confirmed() reference stable across enqueue() calls while a prior command awaits ack', async () => {
    const engine = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 0, label: 'init' },
      reducer: reduceCounter,
      send: async entries => entries.map(() => ({ kind: 'committed' as const, value: undefined })),
    })

    await engine.commit({ type: 'add', delta: 1 })
    const confirmedRef = engine.confirmed()
    expect(confirmedRef.value).toBe(1)

    engine.enqueue({ type: 'add', delta: 2 })
    expect(engine.confirmed()).toBe(confirmedRef)

    engine.dispose()
  })

  it('skips applyCommittedValue when applyAuthoritative already acked the command while in flight', async () => {
    let resolveSend!: (outcomes: SyncDispatchOutcome<void>[]) => void
    let sentSeq = 0
    const appliedCmds: CounterCmd[] = []
    const engine = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 0, label: 'init' },
      reducer: reduceCounter,
      applyCommittedValue: (prev, cmd) => {
        appliedCmds.push(cmd)
        return reduceCounter(prev, cmd)
      },
      send: (entries) => {
        sentSeq = entries[0]!.clientSeq
        return new Promise((resolve) => {
          resolveSend = resolve
        })
      },
    })

    const commitP = engine.submitConfirmed({ type: 'add', delta: 5 })
    // Authoritative push arrives before the unary HTTP response returns.
    engine.applyAuthoritative({ value: 5, label: 'init' }, sentSeq)

    resolveSend([
      { kind: 'committed', value: undefined, ackedClientSeq: sentSeq },
    ])
    expect(await commitP).toEqual({ kind: 'committed', value: undefined })
    // Must not double-apply a command already folded into authoritative state.
    expect(appliedCmds).toEqual([])
    expect(engine.confirmed().value).toBe(5)
    expect(engine.speculative().value).toBe(5)

    engine.dispose()
  })

  it('applies applyCommittedValue only to committed entries in a mixed committed/rejected batch', async () => {
    const appliedCmds: CounterCmd[] = []
    const engine = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 1, label: 'init' },
      reducer: reduceCounter,
      applyCommittedValue: (prev, cmd) => {
        appliedCmds.push(cmd)
        return reduceCounter(prev, cmd)
      },
      send: async entries => entries.map((entry) => {
        if (entry.cmd.type === 'label') {
          return {
            kind: 'rejected' as const,
            reason: 'invalid',
            ackedClientSeq: entry.clientSeq,
          }
        }
        return {
          kind: 'committed' as const,
          value: undefined,
          ackedClientSeq: entry.clientSeq,
        }
      }),
    })

    engine.enqueue({ type: 'add', delta: 4 })
    engine.enqueue({ type: 'label', label: 'rejected' })
    engine.enqueue({ type: 'add', delta: 6 })
    await vi.advanceTimersByTimeAsync(16)
    await Promise.resolve()

    expect(appliedCmds).toEqual([
      { type: 'add', delta: 4 },
      { type: 'add', delta: 6 },
    ])
    expect(engine.confirmed()).toEqual({ value: 11, label: 'init' })
    expect(engine.speculative()).toEqual({ value: 11, label: 'init' })

    engine.dispose()
  })

  it('invokes onSettled when aborting via cancelDispatch, boot drop, reset, or dispose', async () => {
    // 1. Early ack + reset (cancelDispatch)
    const settledCancel: Array<{ key: string, kind: string }> = []
    const reply1 = deferred<SyncDispatchOutcome[]>()
    let sent1!: SyncCommandEnvelope<CounterCmd>
    const engine1 = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 0, label: '' },
      reducer: reduceCounter,
      onSettled: (entry, outcome) => settledCancel.push({ key: entry.idempotencyKey, kind: outcome.kind }),
      send: async (entries) => {
        sent1 = entries[0]!
        return reply1.promise
      },
    })
    void engine1.submitConfirmed({ type: 'add', delta: 1 })
    engine1.applyAuthoritative({ value: 1, label: '' }, sent1.clientSeq)
    engine1.reset({ value: 0, label: '' })
    expect(settledCancel).toEqual([{ key: sent1.idempotencyKey, kind: 'unknown' }])
    engine1.dispose()

    // 2. Dropped on boot change
    const settledBoot: Array<{ key: string, kind: string }> = []
    const reply2 = deferred<SyncDispatchOutcome[]>()
    let sent2!: SyncCommandEnvelope<CounterCmd>
    const engine2 = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 0, label: '' },
      reducer: reduceCounter,
      onSettled: (entry, outcome) => settledBoot.push({ key: entry.idempotencyKey, kind: outcome.kind }),
      send: async (entries) => {
        sent2 = entries[0]!
        return reply2.promise
      },
    })
    engine2.applyAuthoritative({ value: 0, label: '' }, 0, { bootId: 'boot-1' })
    void engine2.submitConfirmed({ type: 'add', delta: 2 })
    engine2.applyAuthoritative({ value: 0, label: '' }, 0, { bootId: 'boot-2' })
    expect(settledBoot).toEqual([{ key: sent2.idempotencyKey, kind: 'unknown' }])
    engine2.dispose()

    // 3. Reset with queued entry
    const settledReset: Array<{ key: string, kind: string }> = []
    const engine3 = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 0, label: '' },
      reducer: reduceCounter,
      onSettled: (entry, outcome) => settledReset.push({ key: entry.idempotencyKey, kind: outcome.kind }),
      send: async () => new Promise(() => {}),
    })
    let resetKey = ''
    engine3.enqueue({ type: 'add', delta: 3 }, {
      onAllocated: (_seq, key) => {
        resetKey = key
      },
    })
    engine3.reset({ value: 0, label: '' })
    expect(settledReset).toEqual([{ key: resetKey, kind: 'unknown' }])
    engine3.dispose()

    // 4. Dispose with queued entry
    const settledDispose: Array<{ key: string, kind: string }> = []
    const engine4 = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 0, label: '' },
      reducer: reduceCounter,
      onSettled: (entry, outcome) => settledDispose.push({ key: entry.idempotencyKey, kind: outcome.kind }),
      send: async () => new Promise(() => {}),
    })
    let disposeKey = ''
    engine4.enqueue({ type: 'add', delta: 4 }, {
      onAllocated: (_seq, key) => {
        disposeKey = key
      },
    })
    engine4.dispose()
    expect(settledDispose).toEqual([{ key: disposeKey, kind: 'unknown' }])
  })

  it('retries unknown dispatch outcomes once even when applyBatch is configured', async () => {
    let calls = 0
    const engine = createSyncEngine<CounterState, CounterCmd>({
      lane: 'layout',
      initialState: { value: 0, label: '' },
      reducer: reduceCounter,
      applyBatch: state => state,
      send: async (entries) => {
        calls++
        if (calls === 1)
          return entries.map(() => ({ kind: 'unknown' as const }))
        return entries.map(e => ({ kind: 'committed' as const, value: undefined, ackedClientSeq: e.clientSeq }))
      },
    })
    const outcome = await engine.commit({ type: 'add', delta: 1 }, { retryOnceOnUnknown: true })
    expect(calls).toBe(2)
    expect(outcome).toEqual({ kind: 'committed', value: undefined })
    engine.dispose()
  })
})
