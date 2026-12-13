import type { BatchCommitted, BatchRejection, OpBatch } from '~/generated/proto/leapmux/v1/user_ops_pb'
import type { StorageAccount } from '~/lib/browserStorage'
import type { PendingOpsManager } from '~/lib/crdt'
import type { LayoutBatchOutcome, LayoutCommitOptions } from '~/lib/crdt/bridge'
import { clone } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { createEffect, createSignal, onCleanup } from 'solid-js'
import { userCRDTClient, userCRDTUnloadClient } from '~/api/clients'
import { MAX_KEEPALIVE_BODY_BYTES } from '~/api/transport'
import { showWarnToast } from '~/components/common/Toast'
import { BatchRejectionReason, OpBatchSchema } from '~/generated/proto/leapmux/v1/user_ops_pb'
import { coalesceQueuedBatches, supersededParkedBatchIds } from '~/lib/crdt/coalesce'
import { guardedClose, isPinBatch, pinWorkspaceId, writesTabParent } from '~/lib/crdt/ops'
import { dropOutboxBatch, outboxBatchIsStale, readOutboxBatches, stageOutboxBatch } from '~/lib/crdt/outbox'
import { createLogger } from '~/lib/logger'
import { createExponentialBackoff } from '~/lib/retry'

const log = createLogger('opsSubmitter')

/**
 * Ordinary batches queued within this window share a SubmitOps RPC. A 16 ms
 * window keeps mutations like drag-resize ratios within one animation frame.
 * Pin batches wait for their own durable writes.
 */
const SUBMIT_FLUSH_MS = 16

/**
 * MAX_TRANSPORT_RETRIES caps the number of times the submitter will
 * automatically re-send a batch after a transport-level failure. Each
 * retry uses the original `op_id`s so the hub's principal-aware
 * dedup returns canonical HLCs if the first attempt did commit. The
 * cap stops automatic retries while offline. A guarded close remains
 * durable even when its caller receives an unknown outcome.
 */
const MAX_TRANSPORT_RETRIES = 5

/**
 * MAX_REJECTION_RETRIES caps auto-retries of a hub-REJECTED batch whose
 * reason is retryable (e.g. `epoch_required` before bootstrap completes). Like
 * the transport cap it stops a client from re-hammering SubmitOps in a
 * tight loop -- and, for an epoch-refresh reason, from re-tearing-down the
 * `/ws/userevents` socket whose async bootstrap it is waiting on -- when the
 * refresh never lands. After the cap the batch's optimistic ops are reverted
 * and the user is warned, because the change never reached the server.
 */
const MAX_REJECTION_RETRIES = 5

/**
 * createOpsSubmitter returns the batched submitter the stores call
 * after they apply a local batch speculatively. Ordinary batches share each
 * request. A pin batch can send as soon as its write completes after the same
 * aggregation window. Each `BatchResult` is dispatched back
 * to `pending.consumeBatchCommitted` / `consumeBatchRejected`, with
 * per-rejection-reason recovery driven by the plan's spec:
 *
 *   - `epoch_required` → re-bootstrap to obtain a nonzero epoch, then
 *     retry the same batch. The hub rejects epoch zero before commit.
 *   - `stale_epoch` → re-bootstrap and drop the batch with a warn
 *     toast; auto-retry would defeat the staleness protection. The
 *     user re-issues the intent against current state.
 *   - any other reason → drop the batch, warn-toast keyed by reason.
 *   - transport timeout/error → retry with the same `op_id`s up to
 *     `MAX_TRANSPORT_RETRIES` times; principal-aware dedup returns
 *     the canonical HLCs if the original commit landed.
 */
export interface CreateOpsSubmitterOpts {
  pending: () => PendingOpsManager | null
  /** Current authenticated storage account. Enables the durable outbox. */
  storageAccount?: () => StorageAccount | null
  /** Current workspace write eligibility for explicit retries. */
  canWriteWorkspace?: (workspaceId: string) => boolean
  /** Optional override for the SubmitOps client (tests). */
  client?: typeof userCRDTClient
  /**
   * Optional override for the UNLOAD client (tests). Production uses the
   * keepalive transport; see `flush({ unload: true })`.
   */
  unloadClient?: typeof userCRDTClient
  /**
   * Called to force a teardown + fresh `/ws/userevents` subscription
   * after `epoch_required` / `stale_epoch`. Resolved by the time the
   * WebSocket has been torn down; the next `UserMaterialized` arrives
   * asynchronously and refreshes `pending.state.currentEpoch`.
   */
  reconnect?: () => Promise<void>
}

/**
 * Rough serialized size of a batch, for the keepalive budget check only.
 *
 * Deliberately an ESTIMATE: the budget is a guard rail with ~4 KiB of slack
 * below the browser's 64 KiB limit, so paying `toBinary` on the unload path to
 * learn an exact number would cost more than the precision buys.
 */
function estimateBatchBytes(batch: OpBatch): number {
  // Each op carries a handful of ids and a small value; 256 B is comfortably
  // above the measured ~39 B frame and leaves the estimate conservative.
  return 64 + batch.ops.length * 256
}

function requiresExactReceipt(batch: OpBatch): boolean {
  return guardedClose(batch) || writesTabParent(batch) || isPinBatch(batch)
}

export function createOpsSubmitter(opts: CreateOpsSubmitterOpts) {
  const client = opts.client ?? userCRDTClient
  const unloadClient = opts.unloadClient ?? userCRDTUnloadClient
  let queue: OpBatch[] = []
  let timer: ReturnType<typeof setTimeout> | undefined
  // Per-batch transport-retry counter. Cleared on commit / non-
  // transport rejection / cap hit.
  const transportRetries = new Map<string, number>()
  // Per-batch transport backoff. Each batchId carries its own delay
  // sequence (100ms → 200 → 400 → 800 → 1600 → 2000), reset on commit
  // or non-transport rejection. Repeated failures of the same batch
  // within its pending timer window are no-ops — schedule's
  // already-pending guard handles that.
  const transportBackoff = createExponentialBackoff<string>({
    initialMs: 100,
    maxMs: 2000,
    multiplier: 2,
    jitterFactor: 0,
  })
  // Batches PARKED in a retry backoff: out of `queue`, not yet re-sent, and
  // therefore invisible to coalescing. Tracked so a later flush that supersedes
  // one can cancel it -- see supersededParkedBatchIds for why a parked batch is
  // uniquely dangerous (the hub never saw it, so its retry commits with a FRESH
  // HLC that beats the newer write). Entries are removed when the timer fires,
  // when the batch reaches a terminal outcome, or when it is cancelled here.
  const parked = new Map<string, OpBatch>()
  // Per-batch retryable-rejection counter, cleared on commit / give-up.
  const rejectionRetries = new Map<string, number>()
  // Per-batch retryable-rejection backoff. A retryable rejection that needs
  // an epoch refresh must give reconnect()'s ASYNC bootstrap time to refresh
  // `currentEpoch` before the resend: the aggregator window (16ms) is far too
  // short, so a fixed-cadence requeue would resend with the stale epoch and
  // reconnect() would tear down the in-flight bootstrap each round (a
  // self-starving loop). The backoff (250ms -> 4s) lets the refresh win the
  // race; the cap bounds the worst case. Reset on commit / non-retryable
  // rejection / cap hit.
  const rejectionBackoff = createExponentialBackoff<string>({
    initialMs: 250,
    maxMs: 4000,
    multiplier: 2,
    jitterFactor: 0,
  })
  let outboxAccount: StorageAccount | null = null
  let restoredAccount: StorageAccount | null = null
  let restoringAccount: StorageAccount | null = null
  let restorePromise: Promise<void> | null = null
  let ordinaryRestoreCompleted: Set<string> | undefined
  let outboxGeneration = 0
  const outboxBatches = new Map<string, OpBatch>()
  const batchWrites = new Map<string, Promise<boolean>>()
  const [retryablePinEdits, setRetryablePinEdits] = createSignal<{ batchId: string, workspaceId: string }[]>([])
  const pinRetries = new Map<string, Promise<LayoutBatchOutcome>>()
  let pinRestore: { manager: PendingOpsManager, completed?: Set<string>, read: Promise<void> } | undefined
  const batchWaiters = new Map<string, {
    resolve: (outcome: LayoutBatchOutcome) => void
    reportRejection: boolean
  }>()
  let disposed = false

  const currentAccount = () => opts.storageAccount?.() ?? null

  /** Settle the caller and report whether it handles its own rejection message. */
  function settleBatchWaiter(batchId: string, outcome: LayoutBatchOutcome): boolean {
    const batch = outboxBatches.get(batchId)
    const workspaceId = batch && pinWorkspaceId(batch)
    if (workspaceId && outcome.kind === 'unknown') {
      setRetryablePinEdits(edits => [
        ...edits.filter(edit => edit.batchId !== batchId),
        { batchId, workspaceId },
      ])
    }
    const waiter = batchWaiters.get(batchId)
    batchWaiters.delete(batchId)
    waiter?.resolve(outcome)
    return waiter !== undefined && !waiter.reportRejection
  }

  function cancelBatchWaiters(): void {
    for (const waiter of batchWaiters.values())
      waiter.resolve({ kind: 'unknown' })
    batchWaiters.clear()
  }

  function enqueueAndWait(batch: OpBatch, options?: LayoutCommitOptions): Promise<LayoutBatchOutcome> {
    const account = currentAccount()
    activateOutbox(account)
    if (disposed || !opts.pending() || (opts.storageAccount && !account))
      return Promise.resolve({ kind: 'unknown' })
    if (isPinBatch(batch) && (!account || !opts.pending()?.state.currentEpoch || batchWaiters.has(batch.batchId)))
      return Promise.resolve({ kind: 'unknown' })
    return new Promise((resolve) => {
      batchWaiters.set(batch.batchId, { resolve, reportRejection: options?.reportRejection ?? false })
      enqueue(batch)
    })
  }

  function activateOutbox(account: StorageAccount | null): void {
    if (outboxAccount === account)
      return
    cancelBatchWaiters()
    if (timer !== undefined) {
      clearTimeout(timer)
      timer = undefined
    }
    queue = []
    transportBackoff.cancelAll()
    rejectionBackoff.cancelAll()
    parked.clear()
    transportRetries.clear()
    rejectionRetries.clear()
    outboxGeneration++
    outboxAccount = account
    restoredAccount = null
    restoringAccount = null
    restorePromise = null
    ordinaryRestoreCompleted = undefined
    pinRestore = undefined
    batchWrites.clear()
    pinRetries.clear()
    setRetryablePinEdits([])
    outboxBatches.clear()
  }

  function stageOutbox(batch: OpBatch): void {
    const account = outboxAccount
    if (!account)
      return
    const pin = isPinBatch(batch)
    if (!pin && restoredAccount !== account && restoringAccount !== account)
      void restoreOutbox()
    const previous = outboxBatches.get(batch.batchId)
    const changed = !previous
      || (!pin && (previous.epoch !== batch.epoch || previous.ops.length !== batch.ops.length))
    if (changed) {
      outboxBatches.set(batch.batchId, pin
        ? clone(OpBatchSchema, batch)
        : cloneBatch(batch))
    }
    if (changed || !batchWrites.has(batch.batchId)) {
      const write = stageOutboxBatch(batch).durable
      batchWrites.set(batch.batchId, write)
      if (!pin) {
        void write.then((durable) => {
          if (!durable)
            log.warn('could not persist the CRDT outbox')
        })
      }
    }
  }

  function finishOutboxBatch(batchId: string, account = outboxAccount): void {
    if (!account || outboxAccount !== account || opts.storageAccount?.() !== account)
      return
    const batch = outboxBatches.get(batchId)
    if (!batch)
      return
    outboxBatches.delete(batchId)
    batchWrites.delete(batchId)
    if (isPinBatch(batch)) {
      pinRestore?.completed?.add(batchId)
      setRetryablePinEdits(edits => edits.filter(edit => edit.batchId !== batchId))
    }
    else {
      ordinaryRestoreCompleted?.add(batchId)
    }
    void dropOutboxBatch(batchId).durable.then((stored) => {
      if (!stored)
        log.warn('Could not remove the completed CRDT batch from storage')
    })
  }

  function restoreCheckoutPinBatches(): Promise<void> {
    const account = currentAccount()
    activateOutbox(account)
    const manager = opts.pending()
    if (!account || !manager || disposed || !manager.state.currentEpoch)
      return Promise.resolve()
    if (pinRestore?.manager === manager)
      return pinRestore.read
    const completed = new Set<string>()
    const generation = outboxGeneration
    const read = readOutboxBatches('pin').then((stored) => {
      if (disposed || generation !== outboxGeneration || account !== currentAccount() || manager !== opts.pending())
        return
      for (const batch of stored) {
        const id = batch.batchId
        if (completed.has(id) || outboxBatches.has(id))
          continue
        if (outboxBatchIsStale(batch, manager.state.confirmedState, manager.state.currentEpoch)) {
          dropOutboxBatch(id)
          continue
        }
        outboxBatches.set(id, batch)
        batchWrites.set(id, Promise.resolve(true))
        submitPending(manager, batch)
        rescheduleForWireRetry([batch])
      }
    }).finally(() => {
      if (pinRestore?.completed === completed)
        delete pinRestore.completed
    })
    pinRestore = { manager, read, completed }
    return read
  }

  function retryPinEdit(batchId: string): Promise<LayoutBatchOutcome> {
    activateOutbox(currentAccount())
    const retry = pinRetries.get(batchId)
    if (retry)
      return retry
    const edit = retryablePinEdits().find(candidate => candidate.batchId === batchId)
    const batch = outboxBatches.get(batchId)
    const manager = opts.pending()
    if (!edit || !manager || !batch || !manager.state.confirmedState.workspaces[edit.workspaceId] || !opts.canWriteWorkspace?.(edit.workspaceId))
      return Promise.resolve({ kind: 'unknown' })
    const result = enqueueAndWait(clone(OpBatchSchema, batch)).finally(() => {
      if (pinRetries.get(batchId) === result)
        pinRetries.delete(batchId)
    })
    pinRetries.set(batchId, result)
    return result
  }

  function restoreOutbox(): Promise<void> {
    const account = currentAccount()
    activateOutbox(account)
    const pending = opts.pending()
    if (disposed || !account || !pending || restoredAccount === account)
      return Promise.resolve()
    if (restoringAccount === account && restorePromise)
      return restorePromise
    const generation = outboxGeneration
    const completed = new Set<string>()
    ordinaryRestoreCompleted = completed
    restoringAccount = account
    const currentRestore = (async () => {
      try {
        const stored = await readOutboxBatches('ordinary')
        if (outboxGeneration !== generation || opts.storageAccount?.() !== account || opts.pending() !== pending)
          return
        const restoredBatches: OpBatch[] = []
        const unresolvedCloses: OpBatch[] = []
        for (const batch of stored) {
          const id = batch.batchId
          if (completed.has(id) || outboxBatches.has(id))
            continue
          if (guardedClose(batch) && batch.epoch > 0n && batch.epoch < pending.state.currentEpoch - 1n) {
            unresolvedCloses.push(batch)
            outboxBatches.set(id, batch)
            batchWrites.set(id, Promise.resolve(true))
            continue
          }
          if (outboxBatchIsStale(batch, pending.state.confirmedState, pending.state.currentEpoch)) {
            dropOutboxBatch(id)
            continue
          }
          outboxBatches.set(id, batch)
          batchWrites.set(id, Promise.resolve(true))
          restoredBatches.push(batch)
          submitPending(pending, batch)
        }
        queue = [
          ...restoredBatches,
          ...queue,
        ]
        restoredAccount = account
        if (unresolvedCloses.length)
          showWarnToast('Some tab close results could not be confirmed. Review the current workspace tabs.')
        if (queue.length > 0 && !timer)
          timer = setTimeout(flush, SUBMIT_FLUSH_MS)
      }
      finally {
        if (ordinaryRestoreCompleted === completed)
          ordinaryRestoreCompleted = undefined
        if (outboxGeneration === generation && restoringAccount === account) {
          restoringAccount = null
          restorePromise = null
        }
      }
    })()
    restorePromise = currentRestore
    return currentRestore
  }

  function submitPending(pending: PendingOpsManager, batch: OpBatch): void {
    // The pending manager can stamp canonical HLCs. Keep the original
    // operations and review evidence for exact close and parent-edit retries.
    pending.submit(requiresExactReceipt(batch)
      ? clone(OpBatchSchema, batch)
      : batch)
  }

  function enqueue(batch: OpBatch): void {
    const account = currentAccount()
    activateOutbox(account)
    if (disposed || (opts.storageAccount && !account))
      return
    const pending = opts.pending()
    if (opts.storageAccount && pending && batch.epoch === 0n)
      batch.epoch = pending.state.currentEpoch
    const wireBatch = requiresExactReceipt(batch)
      ? clone(OpBatchSchema, batch)
      : batch
    if (pending)
      stageOutbox(wireBatch)
    queue.push(wireBatch)
    if (pending)
      submitPending(pending, wireBatch)
    if (!timer)
      timer = setTimeout(flush, SUBMIT_FLUSH_MS)
  }

  async function submitConfirmed(operation: OpBatch, isCurrent: () => boolean): Promise<BatchCommitted | undefined> {
    const pending = opts.pending()
    if (!pending || !isCurrent())
      return undefined

    const batch = clone(OpBatchSchema, operation)
    batch.epoch = pending.state.currentEpoch
    const stopTracking = pending.trackConfirmedSubmission(batch)
    try {
      const request = {
        batches: [batch],
      }
      let response
      try {
        response = await client.submitOps(request)
      }
      catch (error) {
        const code = ConnectError.from(error).code
        if (!isCurrent() || (code !== Code.Unavailable && code !== Code.DeadlineExceeded && code !== Code.Unknown && code !== Code.Internal))
          throw error
        // The Hub may already have committed. Replay the exact batch once to
        // recover the original placement even if UserEvents applied its echo.
        response = await client.submitOps(request)
      }
      if (!isCurrent())
        return undefined
      const result = response.results.find(value => value.batchId === batch.batchId)
      if (result?.outcome.case !== 'committed')
        return undefined
      const committed = result.outcome.value
      pending.consumeBatchCommitted(batch.batchId, committed)
      return committed
    }
    catch (error) {
      if (isCurrent())
        throw error
      return undefined
    }
    finally {
      stopTracking()
    }
  }

  /**
   * Which client this flush should use.
   *
   * Keepalive requests share a 64 KiB budget across all in-flight ones and fail
   * outright above it, so an oversized unload flush falls back to the ordinary
   * client. That send will very likely be cancelled with the page. The durable
   * outbox retains the original batch id, so the next load can retry it safely.
   */
  function submitClientFor(unload: boolean, batches: OpBatch[]): typeof client {
    if (!unload)
      return client
    const bytes = batches.reduce((sum, b) => sum + estimateBatchBytes(b), 0)
    if (bytes > MAX_KEEPALIVE_BODY_BYTES) {
      log.warn('unload flush exceeds the keepalive budget; sending without it', { bytes })
      return client
    }
    return unloadClient
  }

  function dropTransportRetryCounter(batchId: string): void {
    transportRetries.delete(batchId)
    transportBackoff.reset(batchId)
    parked.delete(batchId)
  }

  function dropRejectionRetryCounter(batchId: string): void {
    rejectionRetries.delete(batchId)
    rejectionBackoff.reset(batchId)
    parked.delete(batchId)
  }

  // Re-enqueue a batch under the same id+ops for a retry. The pending manager
  // was already notified about this batch on the original `enqueue`; calling
  // `pending.submit(batch)` again would dupe the entry in `pendingBatches`. So
  // we only push onto the wire queue.
  //
  // Caveat when the retry follows a RECONNECT: if that reconnect fell back to a
  // full snapshot, `bootstrap()` cleared `pendingBatches` (the snapshot is the
  // hub's authoritative view and supersedes speculative edits made against the
  // state it replaced). The optimistic overlay is then gone until the hub's
  // broadcast echo of the retried batch lands, so the edit visibly reverts and
  // re-applies. Correctness is preserved -- `consumeRemote` applies the echoed
  // ops unconditionally -- but `revertPendingBatch` becomes a no-op for such a
  // batch, since there is no longer a pending entry to revert.
  function rescheduleForWireRetry(batches: OpBatch[]): void {
    queue.push(...batches)
    if (!timer)
      timer = setTimeout(flush, SUBMIT_FLUSH_MS)
  }

  /**
   * Park `batch` and arm `backoff` to un-park and re-enqueue it.
   *
   * The rejection-retry and transport-retry paths differ ONLY in which backoff
   * they use, and both must keep `parked` in exact lockstep with the scheduled
   * timer: `supersededParkedBatchIds` reads that map to cancel a stale retry
   * whose fresh canonical HLC would otherwise beat a newer write. Two hand-copied
   * sequences meant that correctness-critical bookkeeping had two homes.
   *
   * `schedule` no-ops if this batchId already has a pending retry -- the
   * existing timer fires and re-enqueues, so no work is lost.
   */
  function scheduleParkedRetry(backoff: ReturnType<typeof createExponentialBackoff<string>>, batch: OpBatch): void {
    parked.set(batch.batchId, batch)
    backoff.schedule(batch.batchId, () => {
      parked.delete(batch.batchId)
      rescheduleForWireRetry([
        cloneBatch(batch),
      ])
    })
  }

  async function flush(flushOpts?: { unload?: boolean }): Promise<void> {
    if (timer !== undefined)
      clearTimeout(timer)
    timer = undefined
    const account = currentAccount()
    activateOutbox(account)
    if (disposed || queue.length === 0)
      return
    const generation = outboxGeneration
    const isCurrent = () => !disposed && generation === outboxGeneration && account === currentAccount()
    const pending = opts.pending()
    // Bail BEFORE draining `queue`: an early return taken after the
    // drain would throw away already-queued batches with no path to
    // resubmit them.
    //
    // Re-arm on the way out. `pending` is declared nullable, so keeping the
    // queue is only half a promise: `timer` was cleared above, and `enqueue`
    // arms it only when it is called again — so bailing bare strands every
    // retained batch until the user happens to make another CRDT mutation.
    // The re-arm polls the aggregator window until a manager shows up;
    // `onCleanup` clears the timer on dispose, so it cannot outlive the owner.
    if (!pending) {
      timer = setTimeout(flush, SUBMIT_FLUSH_MS)
      return
    }
    if (account && restoredAccount !== account) {
      await restoreOutbox()
      if (!isCurrent())
        return
      if (opts.pending() !== pending) {
        if (queue.length > 0 && timer === undefined)
          timer = setTimeout(flush, SUBMIT_FLUSH_MS)
        return
      }
    }
    // Merge same-register writes that piled up in this window. High-frequency
    // gestures emit the same LWW register repeatedly, and only the last write
    // can survive the merge anywhere, so the earlier ones are pure wire,
    // storage and fan-out cost. See coalesceQueuedBatches for the two
    // structural rules that keep this behaviour-preserving.
    const { batches: outgoing, droppedBatchIds, droppedOps } = coalesceQueuedBatches(queue)
    queue = []
    // A batch that coalesced away entirely is never sent, so no BatchResult
    // will ever arrive to clear its pending entry. Drop it here or the
    // optimistic overlay waits on it forever. Reverting is safe precisely
    // because every op it held was superseded by one still being sent.
    for (const batchId of droppedBatchIds) {
      pending.revertPendingBatch(batchId)
      dropTransportRetryCounter(batchId)
      dropRejectionRetryCounter(batchId)
      finishOutboxBatch(batchId)
      settleBatchWaiter(batchId, { kind: 'unknown' })
    }
    if (droppedOps > 0)
      log.debug('coalesced superseded ops before submit', { droppedOps, droppedBatches: droppedBatchIds.length })
    // A batch parked in a retry backoff is older than this flush but has not
    // reached the hub, so its eventual retry would commit with a canonical HLC
    // NEWER than what we are about to send and win LWW with a stale value.
    // Cancel any whose every register this flush rewrites.
    for (const batchId of supersededParkedBatchIds(parked.values(), outgoing)) {
      dropTransportRetryCounter(batchId)
      dropRejectionRetryCounter(batchId)
      pending.revertPendingBatch(batchId)
      finishOutboxBatch(batchId)
      settleBatchWaiter(batchId, { kind: 'unknown' })
      log.debug('cancelled a parked retry superseded by a newer write', { batchId })
    }
    const ordinaryBatches: OpBatch[] = []
    const sends: Promise<void>[] = []
    const unload = flushOpts?.unload === true
    for (const batch of outgoing) {
      if (!isPinBatch(batch)) {
        ordinaryBatches.push(batch)
        continue
      }
      const sendPin = async () => {
        const durable = await batchWrites.get(batch.batchId)
        if (!isCurrent())
          return
        if (opts.pending() !== pending) {
          if (!durable) {
            batchWrites.delete(batch.batchId)
            outboxBatches.delete(batch.batchId)
          }
          settleBatchWaiter(batch.batchId, { kind: 'unknown' })
          return
        }
        if (!durable) {
          batchWrites.delete(batch.batchId)
          pending.revertPendingBatch(batch.batchId)
          settleBatchWaiter(batch.batchId, { kind: 'unknown' })
          showWarnToast('Could not save the pin change. Retry before reloading or you may lose it.')
          return
        }
        await sendBatches([batch], pending, account, isCurrent, unload)
      }
      sends.push(sendPin())
    }
    if (ordinaryBatches.length > 0) {
      // The epoch belongs to the batch's first submission. A reconnect may
      // refresh the manager, but must not give an uncertain retry a new epoch.
      const ordinaryWrites: Promise<boolean>[] = []
      for (const batch of ordinaryBatches) {
        if (batch.epoch === 0n)
          batch.epoch = pending.state.currentEpoch
        stageOutbox(batch)
        const write = batchWrites.get(batch.batchId)
        if (write)
          ordinaryWrites.push(write)
      }
      const sendOrdinary = async () => {
        if (account && ordinaryWrites.length > 0)
          await Promise.all(ordinaryWrites)
        if (isCurrent())
          await sendBatches(ordinaryBatches, pending, account, isCurrent, unload)
      }
      sends.push(sendOrdinary())
    }
    await Promise.all(sends)
  }

  async function sendBatches(
    batches: OpBatch[],
    pending: PendingOpsManager,
    account: StorageAccount | null,
    isCurrent: () => boolean,
    unload: boolean,
  ): Promise<void> {
    let resp: Awaited<ReturnType<typeof client.submitOps>>
    try {
      resp = await submitClientFor(unload, batches).submitOps({ batches })
    }
    catch (err) {
      if (isCurrent())
        handleTransportFailure(pending, batches, err, account)
      return
    }
    if (!isCurrent())
      return
    const retryableRejections: { batch: OpBatch, rejection: BatchRejection, needsEpochRefresh: boolean }[] = []
    /** Report a batch's rejection as final: drop its optimistic ops, finish its outbox entry and settle its waiter. `message` reaches a caller that reports no rejection of its own. */
    const rejectRetry = (batch: OpBatch, rejection: BatchRejection, message?: string) => {
      pending.revertPendingBatch(batch.batchId)
      dropRejectionRetryCounter(batch.batchId)
      finishOutboxBatch(batch.batchId, account)
      const settled = settleBatchWaiter(batch.batchId, { kind: 'rejected', rejection })
      if (message && !settled)
        showWarnToast(message)
    }
    /** Park a rejected batch for one more attempt under the backoff, until it spends the retry cap. */
    const parkRejectedRetry = (batch: OpBatch, rejection: BatchRejection) => {
      const attempts = (rejectionRetries.get(batch.batchId) ?? 0) + 1
      if (attempts > MAX_REJECTION_RETRIES) {
        rejectRetry(batch, rejection, `Couldn't sync your change after ${MAX_REJECTION_RETRIES} attempts. Please retry the action manually.`)
        return
      }
      rejectionRetries.set(batch.batchId, attempts)
      scheduleParkedRetry(rejectionBackoff, batch)
    }
    const handled = new Set<string>()
    try {
      let anyCommitted = false
      let needsReconnect = false
      const requested = new Map(batches.map(batch => [batch.batchId, batch]))
      for (const result of resp.results) {
        const original = requested.get(result.batchId)
        if (!original)
          continue
        const outcome = result.outcome
        switch (outcome.case) {
          case 'committed': {
            if (requiresExactReceipt(original)) {
              const confirmed = new Set(outcome.value.committed.filter(op => op.canonicalHlc).map(op => op.opId))
              if (outcome.value.committed.length !== original.ops.length || confirmed.size !== original.ops.length || original.ops.some(op => !confirmed.has(op.opId)))
                break
            }
            requested.delete(result.batchId)
            pending.consumeBatchCommitted(result.batchId, outcome.value)
            handled.add(result.batchId)
            anyCommitted = true
            dropTransportRetryCounter(result.batchId)
            dropRejectionRetryCounter(result.batchId)
            finishOutboxBatch(result.batchId, account)
            settleBatchWaiter(result.batchId, { kind: 'committed' })
            break
          }
          case 'rejected': {
            const rejection = outcome.value
            if (rejection.reason === BatchRejectionReason.BATCH_REJECTION_UNSPECIFIED)
              break
            requested.delete(result.batchId)
            if (guardedClose(original) && rejection.reason === BatchRejectionReason.BATCH_REJECTION_STALE_EPOCH) {
              pending.revertPendingBatch(result.batchId)
              handled.add(result.batchId)
              dropTransportRetryCounter(result.batchId)
              dropRejectionRetryCounter(result.batchId)
              if (!settleBatchWaiter(result.batchId, { kind: 'unknown' }))
                showWarnToast('The Hub could not confirm an earlier tab close. Review the current workspace tabs.')
              needsReconnect = true
              break
            }
            // Both rejection classifications come from consumeBatchRejected (the
            // module that owns them): `retryable` is the single source of truth for
            // auto-retry eligibility (pendingOps' fail-safe allowlist), and
            // `needsEpochRefresh` is the single source of truth for "a reconnect
            // must refresh currentEpoch first". Neither is re-decided by a
            // drift-prone switch here.
            const { retryable, needsEpochRefresh } = pending.consumeBatchRejected(result.batchId, rejection)
            handled.add(result.batchId)
            dropTransportRetryCounter(result.batchId)
            // A rejection that needs an epoch refresh (`epoch_required` OR
            // `stale_epoch`) must re-bootstrap so `currentEpoch` advances --
            // otherwise a `stale_epoch` client (NOT retryable, so never requeued
            // below) stays pinned at its stale epoch: the user's "retry manually"
            // re-submits the same epoch and re-rejects forever. This is orthogonal
            // to `retryable`, so it is gated on `needsEpochRefresh` alone, not on
            // the retryable branch -- `stale_epoch` reconnects but does NOT
            // auto-retry (the user re-issues), while `epoch_required` reconnects
            // AND auto-retries.
            if (needsEpochRefresh)
              needsReconnect = true
            if (retryable) {
              // A retryable rejection is NOT a final outcome -- the batch is
              // requeued below, and its optimistic ops stay applied so the edit
              // does not flicker out and back. Reverting here and then committing
              // on the retry would be the visible bug. (The one case where the
              // overlay does not survive is a reconnect that full-snapshots in
              // between -- see rescheduleForWireRetry.)
              retryableRejections.push({ batch: original, rejection, needsEpochRefresh })
            }
            else {
              // Permanent rejection: this IS the final outcome. Clear any retry
              // state (a batch retryable on an earlier attempt may now be
              // terminally rejected) and warn the user.
              dropRejectionRetryCounter(result.batchId)
              finishOutboxBatch(result.batchId, account)
              if (!settleBatchWaiter(result.batchId, { kind: 'rejected', rejection }))
                showRejectionToast(rejection)
            }
            break
          }
        }
      }
      if (requested.size > 0) {
        const missing = Array.from(requested.values())
        for (const batch of missing)
          handled.add(batch.batchId)
        handleTransportFailure(
          pending,
          missing,
          new Error('The Hub did not return a complete outcome for every batch'),
          account,
        )
      }
      if (needsReconnect && opts.reconnect)
        await opts.reconnect()
      if (!isCurrent())
        return
      // Requeue each retryable batch under a capped exponential backoff, gating
      // PER BATCH rather than on a response-wide flag. A batch that needs an epoch
      // refresh but has no reconnect handler to provide one can't make progress
      // (requeuing without a fresh epoch would just re-reject), so it's dropped
      // with an authoritative rejection. Every OTHER retryable batch requeues --
      // including a no-refresh-needed one that merely shared a response with a
      // refresh-needing sibling (the forward-compat case the allowlist exists to
      // serve): a response-wide OR here would silently drop it. A refresh-needing
      // batch has already had its reconnect() awaited above.
      for (const { batch, rejection, needsEpochRefresh } of retryableRejections) {
        if (needsEpochRefresh && !opts.reconnect)
          rejectRetry(batch, rejection, 'Couldn\'t sync your change (your view needs to reconnect). Please retry the action manually.')
        else
          parkRejectedRetry(batch, rejection)
      }
      // Surface a `leapmux:layout-saved` event when any batch commits,
      // so E2E tests waiting for persistence (e.g. workspace-tab moves)
      // have a deterministic signal.
      if (anyCommitted && typeof window !== 'undefined')
        window.dispatchEvent(new CustomEvent('leapmux:layout-saved'))
    }
    catch (err) {
      if (!isCurrent())
        return
      const retrying = new Set(retryableRejections.map(item => item.batch.batchId))
      for (const { batch, rejection, needsEpochRefresh } of retryableRejections) {
        if (needsEpochRefresh) {
          // The next attempt of this batch needs the epoch that the failed
          // reconnect did not refresh. Every other retry keeps its place.
          rejectRetry(batch, rejection)
          continue
        }
        parkRejectedRetry(batch, rejection)
      }
      // A received response is authoritative. A local processing or reconnect
      // failure must not resend batches whose outcomes were already handled.
      for (const batch of batches) {
        if (retrying.has(batch.batchId) || handled.has(batch.batchId))
          continue
        pending.revertPendingBatch(batch.batchId)
        dropTransportRetryCounter(batch.batchId)
        dropRejectionRetryCounter(batch.batchId)
        if (!guardedClose(batch) && !isPinBatch(batch))
          finishOutboxBatch(batch.batchId, account)
        settleBatchWaiter(batch.batchId, { kind: 'unknown' })
      }
      showWarnToast('Couldn\'t confirm your layout change. Please reconnect before trying again.', err)
    }
  }

  // showRejectionToast surfaces a permanent (non-retryable) rejection to the
  // user. A retryable rejection recovers on its own (requeue) and gets no toast
  // unless it later exhausts its retries.
  function showRejectionToast(rejection: BatchRejection): void {
    switch (rejection.reason) {
      case BatchRejectionReason.BATCH_REJECTION_STALE_EPOCH:
        showWarnToast('Your view was offline too long. Please retry the action manually.')
        break
      default:
        showWarnToast(`Action rejected: ${rejectionLabel(rejection.reason)}`)
        break
    }
  }

  function handleTransportFailure(
    pending: PendingOpsManager,
    batches: OpBatch[],
    err: unknown,
    account: StorageAccount | null,
  ): void {
    for (const batch of batches) {
      const attempts = (transportRetries.get(batch.batchId) ?? 0) + 1
      if (attempts > MAX_TRANSPORT_RETRIES) {
        dropTransportRetryCounter(batch.batchId)
        // Give up. consumeBatchRejected splices this still-pending batch and
        // recomputes speculative WITHOUT it, so its optimistic ops are
        // reverted (not preserved) — we never got an authoritative answer, so
        // the user re-issues manually. Note this is NOT an authoritative
        // rejection: nothing may treat a transport give-up as the server having
        // refused the change. Surface a toast so the failure isn't silent.
        pending.consumeBatchRejected(batch.batchId, { $typeName: 'leapmux.v1.BatchRejection', reason: 0, offendingOpId: '' })
        if (!guardedClose(batch) && !isPinBatch(batch))
          finishOutboxBatch(batch.batchId, account)
        settleBatchWaiter(batch.batchId, { kind: 'unknown' })
        showWarnToast(`Connection failed — couldn't reach the server after ${MAX_TRANSPORT_RETRIES} retries.`, err)
        continue
      }
      transportRetries.set(batch.batchId, attempts)
      scheduleParkedRetry(transportBackoff, batch)
    }
  }

  if (opts.storageAccount)
    createEffect(() => activateOutbox(currentAccount()))

  onCleanup(() => {
    activateOutbox(null)
    disposed = true
    outboxGeneration++
    if (timer !== undefined)
      clearTimeout(timer)
    transportBackoff.cancelAll()
    rejectionBackoff.cancelAll()
    parked.clear()
    cancelBatchWaiters()
  })

  return {
    enqueue,
    enqueueAndWait,
    restoreCheckoutPinBatches,
    retryablePinEdits,
    retryPinEdit,
    endAccount: () => activateOutbox(null),
    restoreOutbox,
    submitConfirmed,
    /**
     * Force-flush.
     *
     * `{ unload: true }` routes the request through the keepalive transport so
     * it survives the document being torn down. A normal fetch started from a
     * `pagehide` handler is cancelled with the page, which is why simply
     * enqueueing at unload was never enough: the 16 ms timer never fires. The
     * durable outbox remains the fallback when the keepalive request receives
     * no acknowledgement.
     */
    flush,
  }
}

// cloneBatch creates a fresh OpBatch shell pointing at the same ops
// + same batch_id. Used by the retry paths so the original batches
// (potentially mutated by other code paths) stay independent.
function cloneBatch(b: OpBatch): OpBatch {
  return {
    ...b,
    ops: [...b.ops],
  }
}

// rejectionLabels maps every BatchRejectionReason to a user-facing
// phrase. `Record<BatchRejectionReason, string>` gives compile-time
// exhaustiveness: adding a new proto enum value lights up tsc with a
// missing-key error so the frontend can't ship a numerically-rendered
// "code 19" toast.
const rejectionLabels: Record<BatchRejectionReason, string> = {
  [BatchRejectionReason.BATCH_REJECTION_UNSPECIFIED]: 'rejected (unspecified)',
  [BatchRejectionReason.BATCH_REJECTION_EPOCH_REQUIRED]: 'epoch required',
  [BatchRejectionReason.BATCH_REJECTION_STALE_EPOCH]: 'stale epoch — reconnecting',
  [BatchRejectionReason.BATCH_REJECTION_FORBIDDEN_WORKSPACE]: 'permission denied',
  [BatchRejectionReason.BATCH_REJECTION_UNKNOWN_WORKSPACE]: 'unknown workspace',
  [BatchRejectionReason.BATCH_REJECTION_TOMBSTONED_TARGET]: 'target was already deleted',
  [BatchRejectionReason.BATCH_REJECTION_OP_ID_COLLISION]: 'duplicate request',
  [BatchRejectionReason.BATCH_REJECTION_OP_ID_COLLISION_UNAUTHORIZED]: 'request collision (unauthorized)',
  [BatchRejectionReason.BATCH_REJECTION_HUB_ONLY_OP]: 'reserved operation',
  [BatchRejectionReason.BATCH_REJECTION_TAB_PLACEMENT_INVALID]: 'tab placement invalid',
  [BatchRejectionReason.BATCH_REJECTION_INCOMPLETE_RECORD]: 'incomplete record',
  [BatchRejectionReason.BATCH_REJECTION_ROOT_NODE_PROTECTED]: 'cannot delete a workspace root',
  [BatchRejectionReason.BATCH_REJECTION_ROOT_NODE_NOT_UNIQUE]: 'root node is already in use',
  [BatchRejectionReason.BATCH_REJECTION_FLOATING_MOVE_WITH_DESCENDANTS]: 'cannot move a non-empty floating window',
  [BatchRejectionReason.BATCH_REJECTION_VALUE_DOMAIN]: 'invalid value',
  [BatchRejectionReason.BATCH_REJECTION_PARENT_IMMUTABLE]: 'tile structure conflict (parent immutable)',
  [BatchRejectionReason.BATCH_REJECTION_ROOT_IMMUTABLE]: 'root assignment is immutable',
  [BatchRejectionReason.BATCH_REJECTION_TAB_ID_COLLISION_ACROSS_TYPES]: 'tab id reused across tab types',
  [BatchRejectionReason.BATCH_REJECTION_INVALID_WORKER_REF]: 'worker not available',
  [BatchRejectionReason.BATCH_REJECTION_TAB_PARENT_INVALID]: 'The parent tab is unavailable. Choose another parent or move the tab to the top level.',
  [BatchRejectionReason.BATCH_REJECTION_TAB_SUBTREE_CHANGED]: 'The tabs changed. Review the affected tabs again.',
}

export function rejectionLabel(reason: number): string {
  const known = rejectionLabels[reason as BatchRejectionReason]
  if (known !== undefined)
    return known
  // Hub running a newer enum than the frontend: render the proto name
  // (numeric TS enums support value→name reverse indexing) so logs
  // still carry a recognizable symbol, not a bare integer.
  const name = BatchRejectionReason[reason] as string | undefined
  return name
    ? `${name} (code ${reason})`
    : `code ${reason}`
}
