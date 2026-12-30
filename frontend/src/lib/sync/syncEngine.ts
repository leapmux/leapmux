import type { Accessor } from 'solid-js'
import type { SyncLane } from './clientId'
import { batch, createMemo, createRoot, createSignal } from 'solid-js'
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
  = | { kind: 'committed', value: R, ackedClientSeq?: number }
    | { kind: 'rejected', reason: unknown, ackedClientSeq?: number }
    | { kind: 'unknown', reason?: unknown, ackedClientSeq?: number }

export interface PendingStep<Cmd, Effect> {
  idempotencyKey: string
  clientSeq: number
  cmd: Cmd
  effect: Effect
}

export interface SyncEngineOptions<S, Cmd, R = void, Effect = never> {
  project?: (before: S, cmd: Cmd) => { state: S, effect: Effect }
  combine?: (state: S) => S
  batchKey?: (cmd: Cmd) => string
  canResend?: (cmd: Cmd) => boolean
  retainOnAck?: (cmd: Cmd, key: string, settled: boolean) => boolean
  onSettled?: (entry: SyncCommandEnvelope<Cmd>, result: CommitOutcome<R>) => void
  applyBatch?: (state: S, entries: readonly SyncCommandEnvelope<Cmd>[], outcomes: readonly SyncDispatchOutcome<R>[], eligible: boolean) => S
  awaitingDependency?: (cmd: Cmd) => boolean
  prepare?: (cmd: Cmd) => Cmd | undefined
  lane: SyncLane
  /**
   * Optional sequence-counter scope key (defaults to `lane`). Use a per-Worker
   * key such as `` `worker-meta:${workerId}` `` when multiple engines share a
   * wire lane name so one Worker's ack watermark never skews another's counter.
   */
  seqScope?: SyncLane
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
    opts: { unload: boolean, duplicateUnload?: boolean },
  ) => Promise<readonly SyncDispatchOutcome<R>[]>
  /**
   * Optional error classifier when `send()` rejects outright. Return `'rejected'`
   * for definitive server refusals (e.g. InvalidArgument, PermissionDenied,
   * FailedPrecondition) or `'unknown'` for transport/timeout errors.
   */
  classifyError?: (err: unknown) => 'rejected' | 'unknown'
  /**
   * Optional pure updater applied to the authoritative baseline when a command
   * commits with a server-computed response value (e.g. `UpdateUserSetting` /
   * `ResetUserSetting`), avoiding re-entrant `applyAuthoritative` calls inside
   * `send()`.
   */
  applyCommittedValue?: (authoritative: S, cmd: Cmd, value: R) => S
  /**
   * Coalescing window for `enqueue()` in milliseconds (default 16 ms).
   */
  coalesceMs?: number
  /**
   * Optional semantic merger invoked when `enqueue()` finds a queued entry with
   * the same `coalesceKey`. Return the merged command, or `null` to skip
   * coalescing and append as a distinct command. When omitted, the newer
   * command replaces the older one at the tail of the queue.
   */
  coalesce?: (prev: Cmd, next: Cmd) => Cmd | null
  /**
   * Number of immediate retries on an `'unknown'` transport error for
   * fire-and-forget `enqueue()` batches (default 0; `submitConfirmed` always
   * replays once with the exact same envelope).
   */
  enqueueUnknownRetries?: number
  /**
   * Optional callback invoked when a fire-and-forget `enqueue()` command is
   * rejected or fails with an unknown transport error.
   */
  onCommandFailure?: (cmd: Cmd, outcome: { kind: 'rejected', reason: unknown } | { kind: 'unknown', idempotencyKey: string, reason?: unknown }) => void
}

export interface EnqueueOptions {
  onAllocated?: (clientSeq: number, idempotencyKey: string) => void
  /** Set to false when the command may already be in the authoritative snapshot. */
  optimistic?: boolean
  coalesceKey?: string
  idempotencyKey?: string
  requeueOnBootChange?: boolean
}

export interface CommitOptions {
  retryOnceOnUnknown?: boolean
  batchRelativeMoves?: boolean
  idempotencyKey?: string
  requeueOnBootChange?: boolean
  /** Invoked synchronously with the allocated `clientSeq` before dispatch. */
  onAllocated?: (clientSeq: number, idempotencyKey: string) => void
}

export interface FlushNowOptions {
  unload?: boolean
}

export interface ApplyAuthoritativeOptions {
  bootId?: string
}

export interface SyncEngine<S, Cmd, R = void, Effect = never> {
  readonly steps: Accessor<readonly PendingStep<Cmd, Effect>[]>
  release: (keys: ReadonlySet<string>) => void
  readonly lane: SyncLane
  readonly clientId: () => string
  readonly confirmed: Accessor<S>
  readonly speculative: Accessor<S>
  readonly pendingCount: Accessor<number>
  readonly ackedClientSeq: Accessor<number>
  readonly latestPendingSeq: () => number
  enqueue: (cmd: Cmd, opts?: EnqueueOptions) => number
  commit: (cmd: Cmd, opts?: CommitOptions) => Promise<CommitOutcome<R>>
  submitConfirmed: (cmd: Cmd, opts?: { idempotencyKey?: string, onAllocated?: (clientSeq: number, idempotencyKey: string) => void }) => Promise<CommitOutcome<R>>
  flushThrough: (clientSeq: number) => Promise<void>
  flushNow: (opts?: FlushNowOptions) => void
  applyAuthoritative: (nextConfirmed: S, ackedClientSeq: number, opts?: ApplyAuthoritativeOptions) => void
  /**
   * Applies an incremental update directly against the raw `authoritativeConfirmed`
   * snapshot (never folding un-echoed `committed_awaiting_ack` entries into it).
   */
  updateAuthoritative: (updater: (prevAuthoritative: S) => S, ackedClientSeq: number, opts?: ApplyAuthoritativeOptions) => void
  /**
   * Advances `ackedClientSeq` and prunes acknowledged pending entries without
   * mutating `authoritativeConfirmed`.
   */
  advanceAck: (ackedClientSeq: number, opts?: ApplyAuthoritativeOptions) => void
  reset: (emptyState: S) => void
  dispose: () => void
}

interface PendingEntry<Cmd, R> {
  readonly clientSeq: number
  /** Lowest clientSeq absorbed into this entry via coalescing, for flushThrough rejection. */
  readonly minClientSeq: number
  readonly idempotencyKey: string
  readonly cmd: Cmd
  readonly coalesceKey?: string | undefined
  readonly optimistic: boolean
  readonly requeueOnBootChange: boolean
  readonly retryOnceOnUnknown?: boolean | undefined
  readonly batchRelativeMoves?: boolean | undefined
  readonly historical?: boolean | undefined
  readonly status: 'queued' | 'in_flight' | 'committed_awaiting_ack'
  readonly resolveCommit?: ((outcome: CommitOutcome<R>) => void) | undefined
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
 * `confirmed()` and `speculative()` are memos, so same-tick command chains
 * (e.g. `addWindow()` -> `moveTabToTile()` -> `closeTile()`) observe each
 * optimistic mutation immediately on the next line, inside a Solid update too.
 */
export function createSyncEngine<S, Cmd, R = void, Effect = never>(
  options: SyncEngineOptions<S, Cmd, R, Effect>,
): SyncEngine<S, Cmd, R, Effect> {
  const coalesceMs = options.coalesceMs ?? DEFAULT_COALESCE_WINDOW_MS
  const seqScope = options.seqScope ?? options.lane
  const classifyError = options.classifyError ?? (() => 'unknown')
  const enqueueUnknownRetries = Math.max(0, options.enqueueUnknownRetries ?? 0)

  let disposeRoot: (() => void) | null = null
  let authoritativeConfirmed!: Accessor<S>
  let setAuthoritativeConfirmed!: (v: S | ((prev: S) => S)) => S
  let confirmed!: Accessor<S>
  let pendingEntries!: Accessor<readonly PendingEntry<Cmd, R>[]>
  let setPendingEntries!: (v: readonly PendingEntry<Cmd, R>[] | ((prev: readonly PendingEntry<Cmd, R>[]) => readonly PendingEntry<Cmd, R>[])) => readonly PendingEntry<Cmd, R>[]
  let speculative!: Accessor<S>
  let steps!: Accessor<readonly PendingStep<Cmd, Effect>[]>
  let active: readonly PendingEntry<Cmd, R>[] = []
  const exposed = new Set<string>()
  let ackedSeqSignal!: Accessor<number>
  let setAckedSeqSignal!: (v: number) => number

  createRoot((dispose) => {
    disposeRoot = dispose
    ;[authoritativeConfirmed, setAuthoritativeConfirmed] = createSignal<S>(options.initialState)
    ;[pendingEntries, setPendingEntries] = createSignal<readonly PendingEntry<Cmd, R>[]>([])
    ;[ackedSeqSignal, setAckedSeqSignal] = createSignal<number>(0)

    // Cache confirmedState across pure enqueue() ticks so adding queued entries
    // does not allocate a new confirmed() object reference when authoritative
    // state and committed_awaiting_ack entries have not changed.
    let cachedAuthInitialized = false
    let cachedAuth!: S
    let cachedCommittedEntries: PendingEntry<Cmd, R>[] = []
    let cachedConfirmedState: S = options.initialState

    // confirmed() and speculative() are current on the line after enqueue(),
    // commit(), or applyAuthoritative(), because they are MEMOS: Solid
    // recomputes a stale memo when it is read. A computation that wrote them
    // into signals is impossible here. Solid runs such a computation only when
    // it flushes its queue, which inside an effect or a batch is after the
    // effect or the batch ends -- and solid-dnd calls its drop handler from an
    // effect, so a drop that moved a tab read the state from before its own move.
    //
    // HTTP-committed entries awaiting their WebSocket delta echo advance
    // confirmed() immediately so callers reading confirmed state do not stall
    // while the push stream catches up.
    confirmed = createMemo(() => {
      const auth = authoritativeConfirmed()
      const entries = pendingEntries()
      const committedNow: PendingEntry<Cmd, R>[] = []
      for (const entry of entries) {
        if (entry.status === 'committed_awaiting_ack') {
          committedNow.push(entry)
        }
      }

      const confirmedUnchanged = cachedAuthInitialized
        && Object.is(auth, cachedAuth)
        && committedNow.length === cachedCommittedEntries.length
        && committedNow.every((e, i) => e === cachedCommittedEntries[i])

      if (confirmedUnchanged)
        return cachedConfirmedState
      let confirmedState = auth
      for (const entry of committedNow) {
        confirmedState = options.reducer(confirmedState, entry.cmd)
      }
      cachedAuthInitialized = true
      cachedAuth = auth
      cachedCommittedEntries = committedNow
      cachedConfirmedState = confirmedState
      return confirmedState
    })

    const folded = createMemo(() => {
      let state = options.combine ? options.combine(confirmed()) : confirmed()
      const transitions: PendingStep<Cmd, Effect>[] = []
      for (const entry of pendingEntries()) {
        if (!entry.optimistic || entry.status === 'committed_awaiting_ack')
          continue
        if (options.project) {
          const { cmd, clientSeq, idempotencyKey } = entry
          const projected = options.project(state, cmd)
          state = projected.state
          transitions.push({ cmd, clientSeq, idempotencyKey, effect: projected.effect })
        }
        else {
          state = options.reducer(state, entry.cmd)
        }
      }
      return { state, transitions }
    })
    speculative = createMemo(() => folded().state)
    steps = createMemo(() => folded().transitions)
  })

  // Allocate clientSeq from the shared per-(tabInstanceId, seqScope) counter so
  // engine resets, remounts, and transient Worker reconnects never reuse a
  // lower clientSeq against persisted Hub or Worker client ack watermarks.
  const allocClientSeq = (): number => Number(nextLaneClientSeq(seqScope))
  let inFlight = false
  /** Whether the request in flight outlives the page (keepalive). */
  let inFlightUnload = false
  let pendingUnloadFlush = false
  let coalesceTimer: ReturnType<typeof setTimeout> | null = null
  let lastBootId: string | null = null
  /**
   * The highest command that the authoritative state holds.
   *
   * It can trail `ackedSeqSignal`: a reply acknowledges a command as soon as the authority ran it, and the state that
   * shows the command arrives with a later push. A committed command stays applied on top of the state until then.
   * Otherwise the change disappears for the time between the two, and comes back.
   */
  let includedSeq = 0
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

  const safeInvoke = (fn: () => void) => {
    try {
      fn()
    }
    catch {
      // Never allow a caller callback to abort drainQueue cleanup or wedge inFlight.
    }
  }

  const dispatchBatch = async (
    envelopes: readonly SyncCommandEnvelope<Cmd>[],
    batchEntries: readonly PendingEntry<Cmd, R>[],
    unload: boolean,
    dispatchEpoch: number,
  ): Promise<readonly SyncDispatchOutcome<R>[]> => {
    const canRetrySingleConfirmed = !unload
      && batchEntries.every(entry => entry.retryOnceOnUnknown)
    const canRetryEnqueueBatch = !unload
      && enqueueUnknownRetries > 0
      && batchEntries.every(e => !e.resolveCommit)
    const maxRetries = canRetrySingleConfirmed
      ? 1
      : canRetryEnqueueBatch
        ? enqueueUnknownRetries
        : 0

    let attempt = 0
    while (true) {
      try {
        const res = await options.send(envelopes, { unload })
        const allUnknown = res.length > 0 && res.every(o => o.kind === 'unknown')
        if (allUnknown && !options.applyBatch && attempt < maxRetries && epoch === dispatchEpoch) {
          attempt++
          continue
        }
        return res
      }
      catch (err) {
        const kind = classifyError(err)
        if (kind === 'unknown' && attempt < maxRetries && epoch === dispatchEpoch) {
          attempt++
          continue
        }
        return batchEntries.map(() =>
          kind === 'rejected'
            ? { kind: 'rejected' as const, reason: err }
            : { kind: 'unknown' as const, reason: err },
        )
      }
    }
  }

  const drainQueue = async (unload: boolean): Promise<void> => {
    if (inFlight) {
      if (unload) {
        pendingUnloadFlush = true
        // The browser cancels an ordinary request when the page goes away, so the commands in
        // flight can be lost with it. Send them again with keepalive, before the queued ones, which
        // can depend on them. A command that already reached the Hub runs once: both requests carry
        // the same idempotency key.
        if (inFlightUnload && options.canResend)
          return
        const unsent = pendingEntries().filter(e =>
          e.status === 'queued' || (e.status === 'in_flight' && !inFlightUnload))
        if (options.canResend) {
          if (active.some(entry => !options.canResend!(entry.cmd)))
            return
          const stop = unsent.findIndex(entry => !options.canResend!(entry.cmd))
          if (stop >= 0)
            unsent.length = stop
        }
        if (options.lane === 'layout') {
          for (const entry of unsent)
            exposed.add(entry.idempotencyKey)
        }
        if (unsent.length > 0) {
          const cid = getClientId()
          const unloadEnvelopes: SyncCommandEnvelope<Cmd>[] = unsent.map(entry => ({
            clientId: cid,
            clientSeq: entry.clientSeq,
            idempotencyKey: entry.idempotencyKey,
            cmd: entry.cmd,
          }))
          void options.send(unloadEnvelopes, { unload: true, duplicateUnload: true }).catch(() => {})
        }
      }
      return
    }
    const queued = pendingEntries().filter(e => e.status === 'queued')
    if (queued.length === 0 || options.awaitingDependency?.(queued[0]!.cmd))
      return

    clearCoalesceTimer()
    inFlight = true
    inFlightUnload = unload
    const dispatchEpoch = epoch

    try {
      const clientId = getClientId()
      const batchEntries: PendingEntry<Cmd, R>[] = []
      const envelopes: SyncCommandEnvelope<Cmd>[] = []
      const inFlightSeqs = new Set<number>()
      const first = queued[0]!
      const group = options.batchKey?.(first.cmd)
      let invalid = false
      for (const entry of queued) {
        if (entry !== first && (Boolean(entry.historical) !== Boolean(first.historical) || options.batchKey?.(entry.cmd) !== group
          || Boolean(first.batchRelativeMoves) !== Boolean(entry.batchRelativeMoves)
          || (!first.batchRelativeMoves && (entry.retryOnceOnUnknown || first.retryOnceOnUnknown)))) {
          break
        }
        if (entry !== first && options.awaitingDependency?.(entry.cmd))
          break
        const wire = options.prepare ? options.prepare(entry.cmd) : entry.cmd
        if (wire === undefined && batchEntries.length)
          break
        inFlightSeqs.add(entry.clientSeq)
        batchEntries.push(entry)
        envelopes.push({
          clientId,
          clientSeq: entry.clientSeq,
          idempotencyKey: entry.idempotencyKey,
          cmd: wire ?? entry.cmd,
        })
        if (wire === undefined) {
          invalid = true
          break
        }
      }
      active = batchEntries
      if (options.canResend && batchEntries.some(entry => !options.canResend!(entry.cmd)))
        unload = false

      setPendingEntries(prev => prev.map(e =>
        inFlightSeqs.has(e.clientSeq)
          ? { ...e, status: 'in_flight' as const }
          : e,
      ))

      const outcomes: readonly SyncDispatchOutcome<R>[] = invalid
        ? [{ kind: 'rejected', reason: new Error('The destination tile changed. Try again.') }]
        : await dispatchBatch(envelopes, batchEntries, unload, dispatchEpoch)

      // If reset(), dispose(), or bootChanged ran while this request was in flight, discard stale outcomes.
      if (epoch !== dispatchEpoch) {
        return
      }

      const priorAcked = ackedSeqSignal()
      // `applyCommittedValue` writes a committed value into the state itself, so that state needs no push.
      const includedAfter = (acked: number) => (options.applyCommittedValue
        ? acked
        : includedSeq)
      let returnedAcked = priorAcked
      for (const outcome of outcomes) {
        if (typeof outcome.ackedClientSeq === 'number' && Number.isFinite(outcome.ackedClientSeq) && outcome.ackedClientSeq > returnedAcked) {
          returnedAcked = outcome.ackedClientSeq
        }
      }

      const toRemove = new Set<number>()
      const committedSeqs = new Set<number>()
      const failuresToNotify: Array<{ entry: PendingEntry<Cmd, R>, outcome: CommitOutcome<R> }> = []
      const flushRejects: Array<{ seq: number, reason: unknown }> = []
      const commitsToResolve: Array<{ entry: PendingEntry<Cmd, R>, outcome: CommitOutcome<R> }> = []
      let nextAuthoritative = authoritativeConfirmed()
      let authoritativeChanged = false

      for (let i = 0; i < batchEntries.length; i++) {
        const entry = batchEntries[i]!
        const outcome = outcomes[i] ?? {
          kind: 'unknown' as const,
          reason: new Error('Missing command outcome'),
        }

        if (outcome.kind === 'committed') {
          if (options.applyCommittedValue && entry.clientSeq > priorAcked) {
            try {
              const updated = options.applyCommittedValue(nextAuthoritative, entry.cmd, outcome.value)
              if (updated !== nextAuthoritative) {
                nextAuthoritative = updated
                authoritativeChanged = true
              }
            }
            catch {
              // Preserve the previous authoritative baseline if the callback throws.
            }
          }
          // A command that shows nothing, or that the state holds already, can drop immediately.
          if (options.applyBatch || !entry.optimistic || entry.clientSeq <= includedAfter(returnedAcked)) {
            toRemove.add(entry.clientSeq)
          }
          else {
            committedSeqs.add(entry.clientSeq)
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
          flushRejects.push({ seq: entry.minClientSeq, reason: outcome.reason })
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
          flushRejects.push({ seq: entry.minClientSeq, reason: outcome.reason ?? new Error('Transport error') })
        }
      }

      batch(() => {
        if (options.applyBatch) {
          const eligible = batchEntries.every(entry => !entry.historical && !exposed.has(entry.idempotencyKey))
          const applied = options.applyBatch(nextAuthoritative, envelopes, outcomes, eligible)
          if (applied !== nextAuthoritative)
            setAuthoritativeConfirmed(() => applied)
        }
        if (authoritativeChanged) {
          setAuthoritativeConfirmed(() => nextAuthoritative)
        }
        if (returnedAcked > ackedSeqSignal()) {
          setAckedSeqSignal(returnedAcked)
          floorLaneClientSeq(seqScope, returnedAcked)
        }
        includedSeq = Math.max(includedSeq, includedAfter(returnedAcked))
        setPendingEntries((prev) => {
          const next: PendingEntry<Cmd, R>[] = []
          for (const e of prev) {
            if (toRemove.has(e.clientSeq) && !options.retainOnAck?.(e.cmd, e.idempotencyKey, true))
              continue
            if (e.status === 'committed_awaiting_ack' && e.clientSeq <= includedAfter(returnedAcked))
              continue
            if (committedSeqs.has(e.clientSeq)) {
              next.push({ ...e, status: 'committed_awaiting_ack' })
            }
            else {
              next.push(e)
            }
          }
          return next
        })
        for (const [index, item] of commitsToResolve.entries()) {
          exposed.delete(item.entry.idempotencyKey)
          safeInvoke(() => options.onSettled?.({ ...envelopes[index]!, cmd: item.entry.cmd }, item.outcome))
        }
        active = []
      })

      for (const item of commitsToResolve) {
        safeInvoke(() => item.entry.resolveCommit?.(item.outcome))
      }
      for (const item of failuresToNotify) {
        if (item.outcome.kind !== 'committed') {
          safeInvoke(() => options.onCommandFailure?.(item.entry.cmd, item.outcome as { kind: 'rejected', reason: unknown } | { kind: 'unknown', idempotencyKey: string, reason?: unknown }))
        }
      }
      for (const rej of flushRejects) {
        rejectFlushWaitersUpTo(rej.seq, rej.reason)
      }
    }
    finally {
      if (epoch === dispatchEpoch) {
        inFlight = false
        settleFlushWaiters()
        const nextUnload = pendingUnloadFlush
        pendingUnloadFlush = false
        if (pendingEntries().some(e => e.status === 'queued')) {
          void drainQueue(nextUnload)
        }
      }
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
    opts?.onAllocated?.(seq, idempotencyKey)
    const coalesceKey = opts?.coalesceKey
    const requeueOnBootChange = opts?.requeueOnBootChange ?? true

    setPendingEntries((prev) => {
      if (coalesceKey !== undefined) {
        const idx = prev.findIndex(e => e.status === 'queued' && !exposed.has(e.idempotencyKey) && e.coalesceKey === coalesceKey && !e.resolveCommit)
        if (idx >= 0) {
          const existing = prev[idx]!
          const mergedCmd = options.coalesce
            ? options.coalesce(existing.cmd, cmd)
            : cmd
          if (mergedCmd !== null) {
            // Move the coalesced entry to the tail so pendingEntries stays strictly
            // ordered by clientSeq and later entries never apply after newer ones.
            const withoutExisting = [
              ...prev.slice(0, idx),
              ...prev.slice(idx + 1),
            ]
            withoutExisting.push({
              ...existing,
              clientSeq: seq,
              minClientSeq: Math.min(existing.minClientSeq, seq),
              idempotencyKey,
              cmd: mergedCmd,
              optimistic: opts?.optimistic ?? true,
              requeueOnBootChange,
            })
            return withoutExisting
          }
        }
      }
      return [
        ...prev,
        {
          clientSeq: seq,
          minClientSeq: seq,
          idempotencyKey,
          cmd,
          coalesceKey,
          historical: opts?.idempotencyKey !== undefined,
          optimistic: opts?.optimistic ?? true,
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
    opts?.onAllocated?.(seq, idempotencyKey)

    return new Promise<CommitOutcome<R>>((resolve) => {
      setPendingEntries(prev => [
        ...prev,
        {
          clientSeq: seq,
          minClientSeq: seq,
          idempotencyKey,
          cmd,
          optimistic,
          requeueOnBootChange,
          retryOnceOnUnknown: retryOnceOnUnknown || opts?.retryOnceOnUnknown,
          batchRelativeMoves: opts?.batchRelativeMoves,
          historical: opts?.idempotencyKey !== undefined,
          status: 'queued',
          resolveCommit: resolve,
        },
      ])
      clearCoalesceTimer()
      void drainQueue(false)
    })
  }

  const commit = (cmd: Cmd, opts?: CommitOptions): Promise<CommitOutcome<R>> => {
    // The placement callback can move a live editor. Publish the corresponding
    // layout change in the same update so the editor always has a slot.
    return batch(() => commitInternal(cmd, true, opts))
  }

  const submitConfirmed = (
    cmd: Cmd,
    opts?: { idempotencyKey?: string, onAllocated?: (clientSeq: number, idempotencyKey: string) => void },
  ): Promise<CommitOutcome<R>> => {
    const commitOpts: CommitOptions = {
      ...(opts?.idempotencyKey !== undefined
        ? { idempotencyKey: opts.idempotencyKey }
        : {}),
      ...(opts?.onAllocated !== undefined
        ? { onAllocated: opts.onAllocated }
        : {}),
      requeueOnBootChange: false,
    }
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

  // An early acknowledgment removes the optimistic row. Its original request
  // still owns the completion until the response arrives or the epoch ends.
  function cancelDispatch() {
    const pending = new Set(pendingEntries().map(e => e.idempotencyKey))
    for (const entry of active) {
      if (!pending.has(entry.idempotencyKey))
        entry.resolveCommit?.({ kind: 'unknown', idempotencyKey: entry.idempotencyKey })
    }
    active = []
    exposed.clear()
  }

  const reconcileAuthoritative = (
    nextConfirmedUpdater: ((prev: S) => S) | null,
    ackedClientSeq: number,
    opts?: ApplyAuthoritativeOptions,
  ): void => {
    const incomingBootId = opts?.bootId
    const bootChanged = Boolean(incomingBootId && lastBootId !== null && incomingBootId !== lastBootId)
    if (incomingBootId) {
      lastBootId = incomingBootId
    }

    if (bootChanged)
      cancelDispatch()
    let shouldRedrain = false
    const droppedOnBoot: PendingEntry<Cmd, R>[] = []
    const seqRemaps: Array<{ oldMin: number, oldMax: number, newSeq: number }> = []

    batch(() => {
      if (nextConfirmedUpdater !== null) {
        setAuthoritativeConfirmed(nextConfirmedUpdater)
      }
      if (bootChanged) {
        // Worker restarted: previous RAM clientAcks were reset. Re-queue only
        // unsettled idempotent commands (never already-committed entries) with
        // fresh monotonic clientSeqs, and settle dropped non-requeued entries.
        setAckedSeqSignal(ackedClientSeq)
        includedSeq = ackedClientSeq
        floorLaneClientSeq(seqScope, ackedClientSeq)
        setPendingEntries((prev) => {
          const next: PendingEntry<Cmd, R>[] = []
          for (const entry of prev) {
            if (entry.status === 'committed_awaiting_ack') {
              // Already committed and resolved before restart; do not re-dispatch.
              continue
            }
            if (entry.status === 'queued') {
              if (entry.clientSeq <= ackedClientSeq) {
                const newSeq = allocClientSeq()
                seqRemaps.push({ oldMin: entry.minClientSeq, oldMax: entry.clientSeq, newSeq })
                next.push({
                  ...entry,
                  clientSeq: newSeq,
                  minClientSeq: newSeq,
                })
              }
              else {
                next.push(entry)
              }
              shouldRedrain = true
            }
            else if (entry.requeueOnBootChange) {
              const newSeq = allocClientSeq()
              seqRemaps.push({ oldMin: entry.minClientSeq, oldMax: entry.clientSeq, newSeq })
              next.push({
                ...entry,
                clientSeq: newSeq,
                minClientSeq: newSeq,
                status: 'queued',
              })
              shouldRedrain = true
            }
            else {
              droppedOnBoot.push(entry)
            }
          }
          return next
        })
      }
      else {
        const nextAcked = Math.max(ackedSeqSignal(), ackedClientSeq)
        setAckedSeqSignal(nextAcked)
        floorLaneClientSeq(seqScope, nextAcked)
        includedSeq = Math.max(includedSeq, ackedClientSeq)
        setPendingEntries(prev => prev.filter(e => e.clientSeq > includedSeq || options.retainOnAck?.(e.cmd, e.idempotencyKey, false)))
      }
    })

    if (bootChanged) {
      epoch++
      inFlight = false
      pendingUnloadFlush = false
      clearCoalesceTimer()

      // Remap flushWaiters targeting renumbered entries so they track the new seq.
      if (seqRemaps.length > 0 && flushWaiters.length > 0) {
        for (const waiter of flushWaiters) {
          for (const remap of seqRemaps) {
            if (waiter.targetSeq >= remap.oldMin && waiter.targetSeq <= remap.oldMax) {
              waiter.targetSeq = remap.newSeq
              break
            }
          }
        }
      }

      if (droppedOnBoot.length > 0) {
        const restartErr = new Error('Sync authority restarted while command was in flight')
        for (const entry of droppedOnBoot) {
          safeInvoke(() => entry.resolveCommit?.({
            kind: 'unknown',
            idempotencyKey: entry.idempotencyKey,
            reason: restartErr,
          }))
          rejectFlushWaitersUpTo(entry.minClientSeq, restartErr)
        }
      }
    }

    settleFlushWaiters()

    if (shouldRedrain && !inFlight) {
      void drainQueue(false)
    }
  }

  const applyAuthoritative = (
    nextConfirmed: S,
    ackedClientSeq: number,
    opts?: ApplyAuthoritativeOptions,
  ): void => {
    reconcileAuthoritative(() => nextConfirmed, ackedClientSeq, opts)
  }

  const updateAuthoritative = (
    updater: (prevAuthoritative: S) => S,
    ackedClientSeq: number,
    opts?: ApplyAuthoritativeOptions,
  ): void => {
    reconcileAuthoritative(updater, ackedClientSeq, opts)
  }

  const advanceAck = (
    ackedClientSeq: number,
    opts?: ApplyAuthoritativeOptions,
  ): void => {
    reconcileAuthoritative(null, ackedClientSeq, opts)
  }

  const settleAllOnAbort = (reason: Error, message: string) => {
    const oldEntries = pendingEntries()
    const oldWaiters = flushWaiters
    flushWaiters = []
    for (const entry of oldEntries) {
      if (entry.status !== 'committed_awaiting_ack') {
        safeInvoke(() => entry.resolveCommit?.({
          kind: 'unknown',
          idempotencyKey: entry.idempotencyKey,
          reason,
        }))
      }
    }
    for (const waiter of oldWaiters) {
      waiter.reject(new SyncFlushRejectedError(waiter.targetSeq, reason, message))
    }
  }

  const reset = (emptyState: S): void => {
    cancelDispatch()
    epoch++
    inFlight = false
    pendingUnloadFlush = false
    lastBootId = null
    clearCoalesceTimer()

    const resetErr = new Error('SyncEngine reset')
    const oldEntries = pendingEntries()
    const oldWaiters = flushWaiters
    flushWaiters = []

    batch(() => {
      setAuthoritativeConfirmed(() => emptyState)
      setPendingEntries([])
      setAckedSeqSignal(0)
      includedSeq = 0
    })

    for (const entry of oldEntries) {
      if (entry.status !== 'committed_awaiting_ack') {
        safeInvoke(() => entry.resolveCommit?.({
          kind: 'unknown',
          idempotencyKey: entry.idempotencyKey,
          reason: resetErr,
        }))
      }
    }
    for (const waiter of oldWaiters) {
      waiter.reject(new SyncFlushRejectedError(waiter.targetSeq, resetErr, 'SyncEngine reset'))
    }
  }

  const dispose = (): void => {
    cancelDispatch()
    epoch++
    inFlight = false
    pendingUnloadFlush = false
    clearCoalesceTimer()
    settleAllOnAbort(new Error('SyncEngine disposed'), 'SyncEngine disposed')
    disposeRoot?.()
    disposeRoot = null
  }

  const latestPendingSeq = (): number => {
    const entries = pendingEntries()
    return entries.length > 0
      ? entries[entries.length - 1]!.clientSeq
      : 0
  }

  return {
    lane: options.lane,
    steps,
    release: keys => setPendingEntries(entries => entries.filter(entry => !keys.has(entry.idempotencyKey))),
    clientId: getClientId,
    confirmed,
    speculative,
    pendingCount: () => pendingEntries().length,
    ackedClientSeq: ackedSeqSignal,
    latestPendingSeq,
    enqueue,
    commit,
    submitConfirmed,
    flushThrough,
    flushNow,
    applyAuthoritative,
    updateAuthoritative,
    advanceAck,
    reset,
    dispose,
  }
}
