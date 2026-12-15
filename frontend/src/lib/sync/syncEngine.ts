import type { Accessor } from 'solid-js'
import type { SyncLane } from './clientId'
import { batch, createComputed, createRoot, createSignal } from 'solid-js'
import { floorLaneClientSeq, laneClientId, nextLaneClientSeq } from './clientId'
import { generateId } from './id'

export const DEFAULT_COALESCE_WINDOW_MS = 16

/**
 * Typed error raised by `flushThrough(clientSeq)` when a command at or before
 * `clientSeq` is rejected by the authority, fails with an ambiguous transport
 * error, or is discarded by a `reset()`.
 */
export class SyncFlushRejectedError extends Error {
  readonly clientSeq: number
  readonly reason: unknown

  constructor(clientSeq: number, reason: unknown, message?: string) {
    super(message ?? `Sync command ${clientSeq} did not commit`)
    this.name = 'SyncFlushRejectedError'
    this.clientSeq = clientSeq
    this.reason = reason
  }
}

export type CommitOutcome<R = void>
  = | { kind: 'committed', value: R }
    | { kind: 'rejected', reason: unknown }
    | { kind: 'unknown', idempotencyKey: string, reason?: unknown }

export interface SyncCommandEnvelope<Cmd> {
  readonly clientId: string
  readonly clientSeq: number
  readonly idempotencyKey: string
  readonly cmd: Cmd
}

export type SyncDispatchOutcome<R = void>
  = | { kind: 'committed', value: R }
    | { kind: 'rejected', reason: unknown }
    | { kind: 'unknown', reason?: unknown }

export interface SyncEngineOptions<S, Cmd, R = void> {
  lane: SyncLane
  initialState: S
  reducer: (state: S, cmd: Cmd) => S
  /**
   * Dispatches one FIFO batch to the authority. Each returned outcome aligns
   * positionally with `entries`. Returning a single outcome when `entries` has
   * length 1 is standard; throwing is classified via `classifyError` (defaulting
   * to `'unknown'` so callers can retry with the same `idempotencyKey`).
   */
  send: (
    entries: readonly SyncCommandEnvelope<Cmd>[],
    opts: { unload: boolean },
  ) => Promise<readonly SyncDispatchOutcome<R>[]>
  /**
   * Optional error classifier when `send()` rejects outright. Return `'rejected'`
   * for definitive server refusals (e.g. InvalidArgument, PermissionDenied,
   * FailedPrecondition) or `'unknown'` for transport/timeout errors.
   */
  classifyError?: (err: unknown) => 'rejected' | 'unknown'
  /**
   * Coalescing window for `enqueue()` in milliseconds (default 16 ms).
   */
  coalesceMs?: number
  /**
   * Optional callback invoked when a fire-and-forget `enqueue()` command is
   * rejected or fails with an unknown transport error.
   */
  onCommandFailure?: (cmd: Cmd, outcome: { kind: 'rejected', reason: unknown } | { kind: 'unknown', idempotencyKey: string, reason?: unknown }) => void
}

export interface EnqueueOptions {
  coalesceKey?: string
  idempotencyKey?: string
  requeueOnBootChange?: boolean
}

export interface CommitOptions {
  idempotencyKey?: string
  requeueOnBootChange?: boolean
}

export interface FlushNowOptions {
  unload?: boolean
}

export interface ApplyAuthoritativeOptions {
  bootId?: string
}

export interface SyncEngine<S, Cmd, R = void> {
  readonly lane: SyncLane
  readonly clientId: () => string
  readonly confirmed: Accessor<S>
  readonly speculative: Accessor<S>
  readonly pendingCount: Accessor<number>
  readonly ackedClientSeq: Accessor<number>
  enqueue: (cmd: Cmd, opts?: EnqueueOptions) => number
  commit: (cmd: Cmd, opts?: CommitOptions) => Promise<CommitOutcome<R>>
  submitConfirmed: (cmd: Cmd, opts?: { idempotencyKey?: string }) => Promise<CommitOutcome<R>>
  flushThrough: (clientSeq: number) => Promise<void>
  flushNow: (opts?: FlushNowOptions) => void
  applyAuthoritative: (nextConfirmed: S, ackedClientSeq: number, opts?: ApplyAuthoritativeOptions) => void
  reset: (emptyState: S) => void
  dispose: () => void
}

interface PendingEntry<Cmd, R> {
  clientSeq: number
  idempotencyKey: string
  cmd: Cmd
  coalesceKey?: string | undefined
  optimistic: boolean
  requeueOnBootChange: boolean
  retryOnceOnUnknown?: boolean | undefined
  status: 'queued' | 'in_flight' | 'committed_awaiting_ack'
  resolveCommit?: ((outcome: CommitOutcome<R>) => void) | undefined
}

interface FlushWaiter {
  targetSeq: number
  resolve: () => void
  reject: (err: SyncFlushRejectedError) => void
}

/**
 * Shared optimistic rebase + single-flight FIFO command queue for Hub lanes
 * (`layout`, `workspaces`, `sections`, `prefs`) and per-Worker `worker-meta`.
 *
 * `speculative()` is computed synchronously via `createComputed` so same-tick
 * command chains (e.g. `addWindow()` -> `moveTabToTile()` -> `closeTile()`)
 * observe each optimistic mutation immediately on the next line.
 */
export function createSyncEngine<S, Cmd, R = void>(
  options: SyncEngineOptions<S, Cmd, R>,
): SyncEngine<S, Cmd, R> {
  const coalesceMs = options.coalesceMs ?? DEFAULT_COALESCE_WINDOW_MS
  const classifyError = options.classifyError ?? (() => 'unknown')

  let disposeRoot: (() => void) | null = null
  let authoritativeConfirmed!: Accessor<S>
  let setAuthoritativeConfirmed!: (v: S | ((prev: S) => S)) => S
  let confirmed!: Accessor<S>
  let setConfirmed!: (v: S | ((prev: S) => S)) => S
  let pendingEntries!: Accessor<readonly PendingEntry<Cmd, R>[]>
  let setPendingEntries!: (v: readonly PendingEntry<Cmd, R>[] | ((prev: readonly PendingEntry<Cmd, R>[]) => readonly PendingEntry<Cmd, R>[])) => readonly PendingEntry<Cmd, R>[]
  let speculative!: Accessor<S>
  let setSpeculative!: (v: S | ((prev: S) => S)) => S
  let ackedSeqSignal!: Accessor<number>
  let setAckedSeqSignal!: (v: number) => number

  createRoot((dispose) => {
    disposeRoot = dispose
    ;[authoritativeConfirmed, setAuthoritativeConfirmed] = createSignal<S>(options.initialState)
    ;[confirmed, setConfirmed] = createSignal<S>(options.initialState)
    ;[pendingEntries, setPendingEntries] = createSignal<readonly PendingEntry<Cmd, R>[]>([])
    ;[speculative, setSpeculative] = createSignal<S>(options.initialState)
    ;[ackedSeqSignal, setAckedSeqSignal] = createSignal<number>(0)

    // Synchronous recomputation guarantees confirmed() and speculative() are
    // immediately current on the line after enqueue(), commit(), or
    // applyAuthoritative(). HTTP-committed entries awaiting their WebSocket
    // delta echo advance confirmed() immediately so callers reading confirmed
    // state do not stall while the push stream catches up.
    createComputed(() => {
      let confirmedState = authoritativeConfirmed()
      const entries = pendingEntries()
      for (const entry of entries) {
        if (entry.status === 'committed_awaiting_ack') {
          confirmedState = options.reducer(confirmedState, entry.cmd)
        }
      }
      setConfirmed(() => confirmedState)

      let speculativeState = confirmedState
      for (const entry of entries) {
        if (entry.optimistic && entry.status !== 'committed_awaiting_ack') {
          speculativeState = options.reducer(speculativeState, entry.cmd)
        }
      }
      setSpeculative(() => speculativeState)
    })
  })

  // Allocate clientSeq from the shared per-(tabInstanceId, lane) counter so
  // engine resets, remounts, and transient Worker reconnects never reuse a
  // lower clientSeq against persisted Hub or Worker client ack watermarks.
  const allocClientSeq = (): number => Number(nextLaneClientSeq(options.lane))
  let inFlight = false
  let coalesceTimer: ReturnType<typeof setTimeout> | null = null
  let lastBootId: string | null = null
  let epoch = 0
  let flushWaiters: FlushWaiter[] = []

  const getClientId = () => laneClientId(options.lane)

  const clearCoalesceTimer = () => {
    if (coalesceTimer !== null) {
      clearTimeout(coalesceTimer)
      coalesceTimer = null
    }
  }

  const settleFlushWaiters = () => {
    if (flushWaiters.length === 0)
      return
    const acked = ackedSeqSignal()
    const remaining: FlushWaiter[] = []
    for (const waiter of flushWaiters) {
      if (acked >= waiter.targetSeq) {
        waiter.resolve()
      }
      else {
        remaining.push(waiter)
      }
    }
    flushWaiters = remaining
  }

  const rejectFlushWaitersUpTo = (failedSeq: number, reason: unknown) => {
    if (flushWaiters.length === 0)
      return
    const remaining: FlushWaiter[] = []
    for (const waiter of flushWaiters) {
      if (waiter.targetSeq >= failedSeq) {
        waiter.reject(new SyncFlushRejectedError(failedSeq, reason))
      }
      else {
        remaining.push(waiter)
      }
    }
    flushWaiters = remaining
  }

  const removeEntriesBySeq = (seqs: ReadonlySet<number>) => {
    if (seqs.size === 0)
      return
    setPendingEntries(prev => prev.filter(e => !seqs.has(e.clientSeq)))
  }

  const drainQueue = async (unload: boolean): Promise<void> => {
    if (inFlight)
      return
    const queued = pendingEntries().filter(e => e.status === 'queued')
    if (queued.length === 0)
      return

    clearCoalesceTimer()
    inFlight = true
    const dispatchEpoch = epoch

    const clientId = getClientId()
    const batchEntries: PendingEntry<Cmd, R>[] = []
    const envelopes: SyncCommandEnvelope<Cmd>[] = []
    for (const entry of queued) {
      if (entry.retryOnceOnUnknown && batchEntries.length > 0)
        break
      entry.status = 'in_flight'
      batchEntries.push(entry)
      envelopes.push({
        clientId,
        clientSeq: entry.clientSeq,
        idempotencyKey: entry.idempotencyKey,
        cmd: entry.cmd,
      })
      if (entry.retryOnceOnUnknown)
        break
    }

    let outcomes: readonly SyncDispatchOutcome<R>[]
    try {
      outcomes = await options.send(envelopes, { unload })
    }
    catch (err) {
      const kind = classifyError(err)
      if (
        kind === 'unknown'
        && !unload
        && batchEntries.length === 1
        && batchEntries[0]!.retryOnceOnUnknown
        && epoch === dispatchEpoch
      ) {
        // The server may already have committed before the reply was lost.
        // Replay the exact same envelope once so idempotency receipt replay
        // recovers the committed result even if the push echo already arrived.
        try {
          outcomes = await options.send(envelopes, { unload })
        }
        catch (retryErr) {
          const retryKind = classifyError(retryErr)
          outcomes = batchEntries.map(() =>
            retryKind === 'rejected'
              ? { kind: 'rejected' as const, reason: retryErr }
              : { kind: 'unknown' as const, reason: retryErr },
          )
        }
      }
      else {
        outcomes = batchEntries.map(() =>
          kind === 'rejected'
            ? { kind: 'rejected' as const, reason: err }
            : { kind: 'unknown' as const, reason: err },
        )
      }
    }

    // If reset() ran while this request was in flight, discard stale outcomes.
    if (epoch !== dispatchEpoch) {
      return
    }

    const toRemove = new Set<number>()
    let anyCommittedAwaitingAck = false
    const failuresToNotify: Array<{ entry: PendingEntry<Cmd, R>, outcome: CommitOutcome<R> }> = []
    const flushRejects: Array<{ seq: number, reason: unknown }> = []
    const commitsToResolve: Array<{ entry: PendingEntry<Cmd, R>, outcome: CommitOutcome<R> }> = []
    const currentAcked = ackedSeqSignal()

    for (let i = 0; i < batchEntries.length; i++) {
      const entry = batchEntries[i]!
      const outcome = outcomes[i] ?? {
        kind: 'unknown' as const,
        reason: new Error('Missing command outcome'),
      }

      if (outcome.kind === 'committed') {
        entry.status = 'committed_awaiting_ack'
        // Non-optimistic commands or already-acknowledged commands can drop immediately.
        if (!entry.optimistic || entry.clientSeq <= currentAcked) {
          toRemove.add(entry.clientSeq)
        }
        else {
          anyCommittedAwaitingAck = true
        }
        commitsToResolve.push({
          entry,
          outcome: { kind: 'committed', value: outcome.value },
        })
      }
      else if (outcome.kind === 'rejected') {
        toRemove.add(entry.clientSeq)
        const rejected: CommitOutcome<R> = { kind: 'rejected', reason: outcome.reason }
        commitsToResolve.push({ entry, outcome: rejected })
        if (!entry.resolveCommit) {
          failuresToNotify.push({ entry, outcome: rejected })
        }
        flushRejects.push({ seq: entry.clientSeq, reason: outcome.reason })
      }
      else {
        // Transport / ambiguous failure: remove from the active FIFO lane and
        // revert optimistic overlay so later gestures never wedge; resolve
        // { kind: 'unknown', idempotencyKey } so callers can persist & retry.
        toRemove.add(entry.clientSeq)
        const unknown: CommitOutcome<R> = {
          kind: 'unknown',
          idempotencyKey: entry.idempotencyKey,
          reason: outcome.reason,
        }
        commitsToResolve.push({ entry, outcome: unknown })
        if (!entry.resolveCommit) {
          failuresToNotify.push({ entry, outcome: unknown })
        }
        flushRejects.push({ seq: entry.clientSeq, reason: outcome.reason ?? new Error('Transport error') })
      }
    }

    batch(() => {
      if (toRemove.size > 0) {
        removeEntriesBySeq(toRemove)
      }
      else if (anyCommittedAwaitingAck) {
        setPendingEntries(prev => prev.slice())
      }
    })

    for (const item of commitsToResolve) {
      item.entry.resolveCommit?.(item.outcome)
    }
    for (const item of failuresToNotify) {
      if (item.outcome.kind !== 'committed') {
        options.onCommandFailure?.(item.entry.cmd, item.outcome)
      }
    }
    for (const rej of flushRejects) {
      rejectFlushWaitersUpTo(rej.seq, rej.reason)
    }

    inFlight = false
    settleFlushWaiters()

    if (pendingEntries().some(e => e.status === 'queued')) {
      void drainQueue(false)
    }
  }

  const scheduleCoalesce = () => {
    if (inFlight || coalesceTimer !== null)
      return
    if (coalesceMs <= 0) {
      void drainQueue(false)
      return
    }
    coalesceTimer = setTimeout(() => {
      coalesceTimer = null
      void drainQueue(false)
    }, coalesceMs)
  }

  const enqueue = (cmd: Cmd, opts?: EnqueueOptions): number => {
    const seq = allocClientSeq()
    const idempotencyKey = opts?.idempotencyKey ?? generateId()
    const coalesceKey = opts?.coalesceKey
    const requeueOnBootChange = opts?.requeueOnBootChange ?? true

    setPendingEntries((prev) => {
      if (coalesceKey !== undefined) {
        const idx = prev.findIndex(e => e.status === 'queued' && e.coalesceKey === coalesceKey && !e.resolveCommit)
        if (idx >= 0) {
          const existing = prev[idx]!
          const next = prev.slice()
          next[idx] = {
            ...existing,
            clientSeq: seq,
            idempotencyKey,
            cmd,
            requeueOnBootChange,
          }
          return next
        }
      }
      return [
        ...prev,
        {
          clientSeq: seq,
          idempotencyKey,
          cmd,
          coalesceKey,
          optimistic: true,
          requeueOnBootChange,
          status: 'queued',
        },
      ]
    })

    scheduleCoalesce()
    return seq
  }

  const commitInternal = (
    cmd: Cmd,
    optimistic: boolean,
    opts?: CommitOptions,
    retryOnceOnUnknown = false,
  ): Promise<CommitOutcome<R>> => {
    const seq = allocClientSeq()
    const idempotencyKey = opts?.idempotencyKey ?? generateId()
    const requeueOnBootChange = opts?.requeueOnBootChange ?? optimistic

    return new Promise<CommitOutcome<R>>((resolve) => {
      setPendingEntries(prev => [
        ...prev,
        {
          clientSeq: seq,
          idempotencyKey,
          cmd,
          optimistic,
          requeueOnBootChange,
          retryOnceOnUnknown,
          status: 'queued',
          resolveCommit: resolve,
        },
      ])
      clearCoalesceTimer()
      void drainQueue(false)
    })
  }

  const commit = (cmd: Cmd, opts?: CommitOptions): Promise<CommitOutcome<R>> => {
    return commitInternal(cmd, true, opts)
  }

  const submitConfirmed = (cmd: Cmd, opts?: { idempotencyKey?: string }): Promise<CommitOutcome<R>> => {
    const commitOpts: CommitOptions = opts?.idempotencyKey !== undefined
      ? { idempotencyKey: opts.idempotencyKey, requeueOnBootChange: false }
      : { requeueOnBootChange: false }
    return commitInternal(cmd, false, commitOpts, true)
  }

  const flushThrough = (clientSeq: number): Promise<void> => {
    if (clientSeq <= ackedSeqSignal()) {
      return Promise.resolve()
    }
    return new Promise<void>((resolve, reject) => {
      flushWaiters.push({ targetSeq: clientSeq, resolve, reject })
      clearCoalesceTimer()
      void drainQueue(false)
    })
  }

  const flushNow = (opts?: FlushNowOptions): void => {
    clearCoalesceTimer()
    void drainQueue(opts?.unload ?? false)
  }

  const applyAuthoritative = (
    nextConfirmed: S,
    ackedClientSeq: number,
    opts?: ApplyAuthoritativeOptions,
  ): void => {
    const incomingBootId = opts?.bootId
    const bootChanged = Boolean(incomingBootId && lastBootId !== null && incomingBootId !== lastBootId)
    if (incomingBootId) {
      lastBootId = incomingBootId
    }

    let shouldRedrain = false
    batch(() => {
      setAuthoritativeConfirmed(() => nextConfirmed)
      if (bootChanged) {
        // Worker restarted: previous RAM clientAcks were reset. Re-queue any
        // unsettled idempotent commands with fresh monotonic clientSeqs.
        setAckedSeqSignal(ackedClientSeq)
        floorLaneClientSeq(options.lane, ackedClientSeq)
        setPendingEntries((prev) => {
          const next: PendingEntry<Cmd, R>[] = []
          for (const entry of prev) {
            if (entry.status === 'queued') {
              next.push(
                entry.clientSeq <= ackedClientSeq
                  ? {
                      ...entry,
                      clientSeq: allocClientSeq(),
                    }
                  : entry,
              )
              shouldRedrain = true
            }
            else if (entry.requeueOnBootChange) {
              next.push({
                ...entry,
                clientSeq: allocClientSeq(),
                status: 'queued',
              })
              shouldRedrain = true
            }
          }
          return next
        })
      }
      else {
        const nextAcked = Math.max(ackedSeqSignal(), ackedClientSeq)
        setAckedSeqSignal(nextAcked)
        floorLaneClientSeq(options.lane, nextAcked)
        setPendingEntries(prev => prev.filter(e => e.clientSeq > nextAcked))
      }
    })

    if (bootChanged) {
      epoch++
      inFlight = false
      clearCoalesceTimer()
    }

    settleFlushWaiters()

    if (shouldRedrain && !inFlight) {
      void drainQueue(false)
    }
  }

  const reset = (emptyState: S): void => {
    epoch++
    inFlight = false
    lastBootId = null
    clearCoalesceTimer()

    const oldEntries = pendingEntries()
    const oldWaiters = flushWaiters
    flushWaiters = []

    batch(() => {
      setAuthoritativeConfirmed(() => emptyState)
      setPendingEntries([])
      setAckedSeqSignal(0)
    })

    const resetErr = new Error('SyncEngine reset')
    for (const entry of oldEntries) {
      entry.resolveCommit?.({
        kind: 'unknown',
        idempotencyKey: entry.idempotencyKey,
        reason: resetErr,
      })
    }
    for (const waiter of oldWaiters) {
      waiter.reject(new SyncFlushRejectedError(waiter.targetSeq, resetErr, 'SyncEngine reset'))
    }
  }

  const dispose = (): void => {
    clearCoalesceTimer()
    disposeRoot?.()
    disposeRoot = null
  }

  return {
    lane: options.lane,
    clientId: getClientId,
    confirmed,
    speculative,
    pendingCount: () => pendingEntries().length,
    ackedClientSeq: ackedSeqSignal,
    enqueue,
    commit,
    submitConfirmed,
    flushThrough,
    flushNow,
    applyAuthoritative,
    reset,
    dispose,
  }
}
