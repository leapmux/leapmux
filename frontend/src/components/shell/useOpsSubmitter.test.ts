import type { UserCrdtState } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import type { OpBatch } from '~/generated/proto/leapmux/v1/user_ops_pb'
import type { HubUserId } from '~/lib/browserStorage'
import { clone, create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { IDBFactory } from 'fake-indexeddb'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { userCRDTClient, userCRDTUnloadClient } from '~/api/clients'
import { showWarnToast } from '~/components/common/Toast'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { FloatingWindowRecordSchema, HLCSchema, NodeRecordSchema, TabRecordSchema, UserCrdtStateSchema } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import { BatchRejectionReason, BatchResultSchema, EntityRemovedSchema, OpBatchSchema, TabClosePlanSchema } from '~/generated/proto/leapmux/v1/user_ops_pb'
import { flushStorageWrites, resetBrowserStorageForTests, setStorageAccountForTests, storageAccountFor, TEST_HUB } from '~/lib/browserStorage'
import { HLCClock } from '~/lib/crdt/hlc'
import { addCheckoutPin, generateId, newBatch, removeCheckoutPin, setFloatingX, setTabParent, setTabTileId, tombstoneTab } from '~/lib/crdt/ops'
import * as outbox from '~/lib/crdt/outbox'
import { readOutboxBatches, stageOutboxBatch } from '~/lib/crdt/outbox'
import { PendingOpsManager } from '~/lib/crdt/pendingOps'
import { deferred } from '~/test-support/async'
import { createOpsSubmitter } from './useOpsSubmitter'

// The submitter's only user-visible side effect on a permanent rejection is a
// warn toast; stub it so the tests don't spin up the toast store.
vi.mock('~/components/common/Toast', () => ({
  showWarnToast: vi.fn(),
}))
// Default client is never used (every test injects its own), but the module
// pulls it in at import time.
vi.mock('~/api/clients', () => ({
  userCRDTClient: {
    submitOps: vi.fn(),
  },
  // The unload path uses a SECOND client, over the keepalive transport: a
  // normal fetch started while the page is unloading is cancelled with it.
  userCRDTUnloadClient: {
    submitOps: vi.fn(),
  },
}))

function batch(id: string) {
  return create(OpBatchSchema, { batchId: id, ops: [] })
}

function bootstrapPending(pending: PendingOpsManager, currentEpoch: bigint, state?: UserCrdtState) {
  const snapshot = state && clone(UserCrdtStateSchema, state)
  pending.bootstrap({
    userId: 'user',
    nodes: snapshot?.nodes ?? {},
    tabs: snapshot?.tabs ?? {},
    floatingWindows: snapshot?.floatingWindows ?? {},
    workspaces: snapshot?.workspaces ?? {},
    currentEpoch,
  })
}

function pendingAtEpoch(epoch: bigint, state?: UserCrdtState) {
  const pending = new PendingOpsManager('user' as HubUserId, new HLCClock('client'))
  bootstrapPending(pending, epoch, state)
  return pending
}

function durableBatch(pending: PendingOpsManager, id = 'durable-batch', windowId = 'window-1') {
  return newBatch([
    setFloatingX({ originClientId: 'client', clock: pending.clock }, windowId, 42),
  ], id)
}

function prepareGuardedClose(pending: PendingOpsManager, batchId = 'guarded-close') {
  const parentHlc = create(HLCSchema, { physical: 12n, clientId: 'hub' })
  const root = { tabId: 'root', tabType: TabType.AGENT }
  const child = { tabId: 'child', tabType: TabType.TERMINAL }
  const ctx = { clock: pending.clock, originClientId: 'client' }
  const batch = newBatch([
    tombstoneTab(ctx, root.tabType, root.tabId),
    tombstoneTab(ctx, child.tabType, child.tabId),
  ], batchId)
  batch.tabClosePlans.push(create(TabClosePlanSchema, {
    root: {
      tab: root,
      workspaceId: 'workspace',
      workerId: 'root-worker',
      parentHlc,
    },
    descendants: [
      {
        tab: child,
        parentTabId: root.tabId,
        workspaceId: 'workspace',
        workerId: 'child-worker',
        parentHlc,
      },
    ],
  }))
  pending.bootstrap({
    userId: 'user',
    nodes: {},
    tabs: {
      root: create(TabRecordSchema, { tabId: root.tabId, tabType: root.tabType }),
      child: create(TabRecordSchema, { tabId: child.tabId, tabType: child.tabType }),
    },
    floatingWindows: {},
    workspaces: {},
    currentEpoch: pending.state.currentEpoch,
  })
  return batch
}

function guardedCommit(batch: OpBatch) {
  return {
    results: [
      create(BatchResultSchema, {
        batchId: batch.batchId,
        outcome: {
          case: 'committed',
          value: {
            epoch: batch.epoch,
            committed: batch.ops.map((op, index) => ({
              opId: op.opId,
              canonicalHlc: {
                physical: 100n,
                logical: BigInt(index),
                clientId: 'hub',
              },
            })),
          },
        },
      }),
    ],
  }
}

interface FakePendingOpts {
  retryable?: boolean
  needsEpochRefresh?: boolean
}

// A faithful stand-in for PendingOpsManager as seen by the submitter: it owns
// the rejection classification (`retryable`, `needsEpochRefresh`), which is
// exactly the contract the submitter must honor. Controlling the classification
// lets us exercise a retryable-but-no-refresh reason (the forward-compat case
// the allowlist exists to serve) that today's RETRYABLE_REJECTIONS can't
// produce on its own.
function makeFakePending(opts: FakePendingOpts = {}) {
  return {
    state: { currentEpoch: 5n },
    submit: vi.fn(),
    consumeBatchCommitted: vi.fn(),
    consumeBatchRejected: vi.fn(() => ({
      reason: BatchRejectionReason.BATCH_REJECTION_FORBIDDEN_WORKSPACE,
      offendingOpId: '',
      retryable: opts.retryable ?? false,
      needsEpochRefresh: opts.needsEpochRefresh ?? false,
    })),
    // Called by the submitter to drop a kept retryable batch when it finally
    // gives up (retry cap or no reconnect handler).
    revertPendingBatch: vi.fn(),
  }
}

function rejectedResponse(batchId: string, reason = BatchRejectionReason.BATCH_REJECTION_FORBIDDEN_WORKSPACE) {
  return {
    results: [
      {
        batchId,
        outcome: {
          case: 'rejected' as const,
          value: { $typeName: 'leapmux.v1.BatchRejection', reason, offendingOpId: '' },
        },
      },
    ],
  }
}

function committedResponse(batchId: string) {
  return {
    results: [
      {
        batchId,
        outcome: {
          case: 'committed' as const,
          value: { committed: [], epoch: 5n },
        },
      },
    ],
  }
}

// A retryable rejection is now requeued through an exponential backoff (250ms
// base) rather than the bare aggregator window, so tests drive the retry by
// advancing fake timers past the backoff + the 16ms flush window. This spans a
// few retries at most, well under maxMs.
async function advancePastBackoff() {
  await vi.advanceTimersByTimeAsync(300)
}

describe('createOpsSubmitter (retry requeue)', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  for (const failure of ['parked', 'in flight'] as const) {
    it(`preserves a batch's submitted epoch after bootstrap while its retry is ${failure}`, async () => {
      await createRoot(async (dispose) => {
        const pending = pendingAtEpoch(1n)
        const epochs: bigint[] = []
        let rejectRequest: (error: Error) => void = () => {
          throw new Error('the first request did not start')
        }
        const held = new Promise<never>((_resolve, reject) => {
          rejectRequest = reject
        })
        const submitOps = vi.fn(async (request: { batches: { epoch: bigint }[] }) => {
          const submitted = request.batches[0]
          if (submitted === undefined)
            throw new Error('the request must contain its batch')
          epochs.push(submitted.epoch)
          if (epochs.length === 1)
            return held
          return { results: [] }
        })
        const submitter = createOpsSubmitter({
          pending: () => pending,
          client: { submitOps } as never,
        })
        submitter.enqueue(batch('lost-ack'))
        const firstRequest = submitter.flush()
        if (failure === 'parked') {
          rejectRequest(new Error('the commit acknowledgement was lost'))
          await firstRequest
        }
        bootstrapPending(pending, 2n)
        if (failure === 'in flight') {
          rejectRequest(new Error('the commit acknowledgement was lost'))
          await firstRequest
        }
        await advancePastBackoff()
        expect(epochs).toEqual([1n, 1n])
        expect(pending.state.pendingBatches).toEqual([])
        dispose()
      })
    })
  }

  it('stamps a queued batch only when a manager can submit it', async () => {
    await createRoot(async (dispose) => {
      let pending: PendingOpsManager | null = null
      const submitOps = vi.fn().mockResolvedValue({ results: [] })
      const submitter = createOpsSubmitter({
        pending: () => pending,
        client: { submitOps } as never,
      })
      const candidate = batch('waiting')
      submitter.enqueue(candidate)
      await submitter.flush()
      expect(candidate.epoch).toBe(0n)
      expect(submitOps).not.toHaveBeenCalled()
      pending = pendingAtEpoch(2n)
      await submitter.flush()
      expect(candidate.epoch).toBe(2n)
      expect(submitOps).toHaveBeenCalledTimes(1)
      dispose()
    })
  })

  for (const unload of [false, true]) {
    it(`keeps mixed batch epochs and order in one ${unload ? 'unload' : 'ordinary'} request`, async () => {
      await createRoot(async (dispose) => {
        const pending = pendingAtEpoch(2n)
        const requests: { batches: OpBatch[] }[] = []
        const send = async (request: { batches: OpBatch[] }) => {
          requests.push(request)
          return { results: [] }
        }
        const ordinary = vi.fn(send)
        const keepalive = vi.fn(send)
        const submitter = createOpsSubmitter({
          pending: () => pending,
          client: { submitOps: ordinary } as never,
          unloadClient: { submitOps: keepalive } as never,
        })
        for (const [id, epoch] of [
          ['a', 1n],
          ['b', 2n],
          ['c', 1n],
        ] as const) {
          const candidate = batch(id)
          candidate.epoch = epoch
          submitter.enqueue(candidate)
        }
        await submitter.flush({ unload })
        expect(requests).toHaveLength(1)
        expect(requests[0]?.batches.map(candidate => [candidate.batchId, candidate.epoch])).toEqual([
          ['a', 1n],
          ['b', 2n],
          ['c', 1n],
        ])
        expect(ordinary).toHaveBeenCalledTimes(unload ? 0 : 1)
        expect(keepalive).toHaveBeenCalledTimes(unload ? 1 : 0)
        dispose()
      })
    })
  }

  it('refreshes an unsubmitted epoch once and preserves it after a transport failure', async () => {
    await createRoot(async (dispose) => {
      const pending = pendingAtEpoch(0n)
      const epochs: bigint[] = []
      const submitOps = vi.fn(async (request: { batches: OpBatch[] }) => {
        const candidate = request.batches[0]
        if (candidate === undefined)
          throw new Error('the request must contain its batch')
        epochs.push(candidate.epoch)
        if (epochs.length === 1)
          return rejectedResponse('refresh', BatchRejectionReason.BATCH_REJECTION_EPOCH_REQUIRED)
        if (epochs.length === 2)
          throw new Error('the acknowledgement was lost')
        return committedResponse('refresh')
      })
      const submitter = createOpsSubmitter({
        pending: () => pending,
        client: { submitOps } as never,
        reconnect: async () => bootstrapPending(pending, 2n),
      })
      submitter.enqueue(batch('refresh'))
      await submitter.flush()
      await advancePastBackoff()
      bootstrapPending(pending, 3n)
      await advancePastBackoff()
      expect(epochs).toEqual([0n, 2n, 2n])
      dispose()
    })
  })

  it('does not resend handled results when reconnecting after a rejection fails', async () => {
    await createRoot(async (dispose) => {
      const pending = makeFakePending({ retryable: true, needsEpochRefresh: true })
      const submitOps = vi.fn().mockResolvedValue({
        results: [
          ...committedResponse('committed').results,
          ...rejectedResponse('retry').results,
        ],
      })
      const submitter = createOpsSubmitter({
        pending: () => pending as never,
        client: { submitOps } as never,
        reconnect: async () => { throw new Error('reconnect failed') },
      })
      submitter.enqueue(batch('committed'))
      submitter.enqueue(batch('retry'))
      await submitter.flush()
      await advancePastBackoff()
      expect(submitOps).toHaveBeenCalledTimes(1)
      expect(pending.consumeBatchCommitted).toHaveBeenCalledTimes(1)
      expect(pending.revertPendingBatch).toHaveBeenCalledWith('retry')
      dispose()
    })
  })

  it('requeues a retryable batch even when no epoch refresh / reconnect is needed', async () => {
    await createRoot(async (dispose) => {
      const pending = makeFakePending({ retryable: true, needsEpochRefresh: false })
      const submitOps = vi.fn()
        .mockResolvedValueOnce(rejectedResponse('b1'))
        .mockResolvedValueOnce(committedResponse('b1'))
      const submitter = createOpsSubmitter({
        pending: () => pending as never,
        client: { submitOps } as never,
        // No reconnect handler on purpose: requeue must be driven by the
        // `retryable` allowlist, NOT by a needed reconnect.
      })
      submitter.enqueue(batch('b1'))
      await submitter.flush()
      expect(submitOps).toHaveBeenCalledTimes(1)

      // The batch was retryable, so it must be requeued (the pre-fix behaviour
      // silently dropped it) — now through the backoff, not a bare 16ms timer.
      await advancePastBackoff()
      expect(submitOps).toHaveBeenCalledTimes(2)
      const secondArg = submitOps.mock.calls[1]![0] as { batches: { batchId: string }[] }
      expect(secondArg.batches.map(b => b.batchId)).toEqual(['b1'])
      dispose()
    })
  })

  it('reconnects before requeueing when the rejection needs an epoch refresh', async () => {
    await createRoot(async (dispose) => {
      const pending = makeFakePending({ retryable: true, needsEpochRefresh: true })
      const submitOps = vi.fn()
        .mockResolvedValueOnce(rejectedResponse('b1'))
        .mockResolvedValueOnce(committedResponse('b1'))
      const reconnect = vi.fn(async () => {})
      const submitter = createOpsSubmitter({
        pending: () => pending as never,
        client: { submitOps } as never,
        reconnect,
      })
      submitter.enqueue(batch('b1'))
      await submitter.flush()
      expect(reconnect).toHaveBeenCalledTimes(1)

      await advancePastBackoff()
      expect(submitOps).toHaveBeenCalledTimes(2)
      const secondArg = submitOps.mock.calls[1]![0] as { batches: { batchId: string }[] }
      expect(secondArg.batches.map(b => b.batchId)).toEqual(['b1'])
      dispose()
    })
  })

  it('does not requeue a permanent (non-retryable) rejection', async () => {
    await createRoot(async (dispose) => {
      const pending = makeFakePending({ retryable: false, needsEpochRefresh: false })
      const submitOps = vi.fn().mockResolvedValue(rejectedResponse('b1'))
      const reconnect = vi.fn(async () => {})
      const submitter = createOpsSubmitter({
        pending: () => pending as never,
        client: { submitOps } as never,
        reconnect,
      })
      submitter.enqueue(batch('b1'))
      await submitter.flush()

      await advancePastBackoff()
      expect(submitOps).toHaveBeenCalledTimes(1)
      expect(reconnect).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('reconnects (but never requeues) a non-retryable rejection that needs an epoch refresh', async () => {
    // The stale_epoch shape: NOT retryable (the user re-issues), but it MUST
    // still re-bootstrap so `currentEpoch` advances -- otherwise the client stays
    // pinned at its stale epoch and every manual retry re-rejects forever. The
    // pre-fix code gated the reconnect on `retryable`, so this reconnect was lost
    // and the batch's `needsEpochRefresh: true` classification was dead.
    await createRoot(async (dispose) => {
      const pending = makeFakePending({ retryable: false, needsEpochRefresh: true })
      const submitOps = vi.fn().mockResolvedValue(rejectedResponse('b1'))
      const reconnect = vi.fn(async () => {})
      const submitter = createOpsSubmitter({
        pending: () => pending as never,
        client: { submitOps } as never,
        reconnect,
      })
      submitter.enqueue(batch('b1'))
      await submitter.flush()
      // Reconnect fired to refresh the epoch, and the batch was consumed as
      // terminally rejected (non-retryable: the user re-issues against fresh
      // state). consumeBatchRejected IS the observable outcome -- it is what
      // reverts the optimistic ops.
      expect(reconnect).toHaveBeenCalledTimes(1)
      expect(pending.consumeBatchRejected).toHaveBeenCalledTimes(1)

      // It must NOT auto-retry -- a stale_epoch batch is never requeued.
      await advancePastBackoff()
      expect(submitOps).toHaveBeenCalledTimes(1)
      dispose()
    })
  })

  it('reports a non-retryable epoch-refresh rejection terminally when no reconnect handler is wired', async () => {
    // Edge case for the stale_epoch shape with the optional reconnect handler
    // absent: needsReconnect is set (needsEpochRefresh: true) but opts.reconnect
    // is undefined, so the `needsReconnect && opts.reconnect` guard must short-
    // circuit without throwing. The batch is still reported terminally rejected
    // and never requeued (non-retryable).
    await createRoot(async (dispose) => {
      const pending = makeFakePending({ retryable: false, needsEpochRefresh: true })
      const submitOps = vi.fn().mockResolvedValue(rejectedResponse('b1'))
      const submitter = createOpsSubmitter({
        pending: () => pending as never,
        client: { submitOps } as never,
        // No reconnect handler on purpose.
      })
      submitter.enqueue(batch('b1'))
      await submitter.flush()
      expect(pending.consumeBatchRejected).toHaveBeenCalledTimes(1)

      await advancePastBackoff()
      expect(submitOps).toHaveBeenCalledTimes(1)
      dispose()
    })
  })

  it('skips requeue when an epoch refresh is required but no reconnect handler is wired', async () => {
    await createRoot(async (dispose) => {
      const pending = makeFakePending({ retryable: true, needsEpochRefresh: true })
      const submitOps = vi.fn().mockResolvedValue(rejectedResponse('b1'))
      const submitter = createOpsSubmitter({
        pending: () => pending as never,
        client: { submitOps } as never,
        // No reconnect handler: a batch that needs an epoch refresh can't make
        // progress, so requeuing it would loop -- it must be dropped.
      })
      submitter.enqueue(batch('b1'))
      await submitter.flush()

      await advancePastBackoff()
      expect(submitOps).toHaveBeenCalledTimes(1)
      dispose()
    })
  })

  it('requeues a no-refresh retryable batch even when a sibling in the same response needs an epoch refresh and no reconnect is wired', async () => {
    // Regression guard: the requeue gate is PER BATCH, not a response-wide OR.
    // b-refresh needs an epoch refresh (can't progress without a reconnect) while
    // b-plain is retryable with NO refresh needed. A response-wide gate would drop
    // BOTH because b-refresh set the shared "needs reconnect" flag; the per-batch
    // gate must still requeue b-plain.
    await createRoot(async (dispose) => {
      const rejection = {
        $typeName: 'leapmux.v1.BatchRejection' as const,
        reason: BatchRejectionReason.BATCH_REJECTION_FORBIDDEN_WORKSPACE,
        offendingOpId: '',
      }
      const pending = {
        state: { currentEpoch: 5n },
        submit: vi.fn(),
        consumeBatchCommitted: vi.fn(),
        consumeBatchRejected: vi.fn((batchId: string) => ({
          reason: BatchRejectionReason.BATCH_REJECTION_FORBIDDEN_WORKSPACE,
          offendingOpId: '',
          retryable: true,
          needsEpochRefresh: batchId === 'b-refresh',
        })),
        revertPendingBatch: vi.fn(),
      }
      const submitOps = vi.fn()
        .mockResolvedValueOnce({
          results: [
            {
              batchId: 'b-refresh',
              outcome: { case: 'rejected' as const, value: rejection },
            },
            {
              batchId: 'b-plain',
              outcome: { case: 'rejected' as const, value: rejection },
            },
          ],
        })
        .mockResolvedValueOnce(committedResponse('b-plain'))
      const submitter = createOpsSubmitter({
        pending: () => pending as never,
        client: { submitOps } as never,
        // No reconnect handler on purpose.
      })
      submitter.enqueue(batch('b-refresh'))
      submitter.enqueue(batch('b-plain'))
      await submitter.flush()
      expect(submitOps).toHaveBeenCalledTimes(1)

      await advancePastBackoff()
      // Only b-plain requeues; b-refresh is dropped (no reconnect to refresh epoch).
      expect(submitOps).toHaveBeenCalledTimes(2)
      const secondArg = submitOps.mock.calls[1]![0] as { batches: { batchId: string }[] }
      expect(secondArg.batches.map(b => b.batchId)).toEqual(['b-plain'])
      dispose()
    })
  })

  it('caps retryable-rejection retries, then reverts the optimistic ops and warns', async () => {
    // The give-up arm. A batch drawing a retryable rejection forever must stop
    // resending -- both to avoid hammering SubmitOps and to stop re-tearing-down
    // the /ws/userevents socket whose async bootstrap an epoch-refresh retry
    // awaits -- and it must then REVERT the optimistic ops it deliberately kept
    // applied across the retries, because the change never reached the server.
    //
    // This coverage was lost when the `onBatchResult reporting` block was deleted
    // along with that seam: only the onBatchResult assertions were obsolete, while
    // the cap and the revert-and-warn tail are still live behaviour. Nothing else
    // in this suite drives more than two attempts, and revertPendingBatch appears
    // elsewhere only as an unasserted stub.
    await createRoot(async (dispose) => {
      // Module-level mock, so it carries calls from earlier tests in this file.
      vi.mocked(showWarnToast).mockClear()
      const pending = makeFakePending({ retryable: true, needsEpochRefresh: false })
      const submitOps = vi.fn().mockResolvedValue(rejectedResponse('b1'))
      const submitter = createOpsSubmitter({
        pending: () => pending as never,
        client: { submitOps } as never,
      })
      submitter.enqueue(batch('b1'))
      await submitter.flush()
      // Drive every backoff-scheduled retry to completion. The cap is 5 retries
      // (backoff 250,500,1000,2000,4000 -> ~7.75s), so 20s clears them all.
      await vi.advanceTimersByTimeAsync(20000)

      // 1 original attempt + 5 capped retries, then it STOPS.
      expect(submitOps).toHaveBeenCalledTimes(1 + 5)
      // ...and the kept optimistic ops are dropped exactly once, not per retry.
      expect(pending.revertPendingBatch).toHaveBeenCalledTimes(1)
      expect(pending.revertPendingBatch).toHaveBeenCalledWith('b1')
      expect(showWarnToast).toHaveBeenCalledTimes(1)
      dispose()
    })
  })

  it('does not revert a retryable batch before its retry commits', async () => {
    // The complement of the cap: while a retryable rejection is still being
    // retried, the optimistic ops must stay applied so the edit does not flicker
    // out and back. Reverting on the rejection and re-applying on the commit is
    // the visible bug this pins against.
    await createRoot(async (dispose) => {
      const pending = makeFakePending({ retryable: true, needsEpochRefresh: false })
      const submitOps = vi.fn()
        .mockResolvedValueOnce(rejectedResponse('b1'))
        .mockResolvedValueOnce(committedResponse('b1'))
      const submitter = createOpsSubmitter({
        pending: () => pending as never,
        client: { submitOps } as never,
      })
      submitter.enqueue(batch('b1'))
      await submitter.flush()
      await advancePastBackoff()

      expect(submitOps).toHaveBeenCalledTimes(2)
      expect(pending.revertPendingBatch).not.toHaveBeenCalled()
      expect(pending.consumeBatchCommitted).toHaveBeenCalled()
      dispose()
    })
  })
})

describe('createOpsSubmitter (pending manager unavailable)', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  // `CreateOpsSubmitterOpts.pending` is declared `() => PendingOpsManager | null`,
  // so the null case is part of the published contract. flush() deliberately
  // bails BEFORE draining the queue so the batches survive -- but bailing bare
  // also clears the only timer that could ever ship them. enqueue() re-arms
  // only when `timer` is unset AND it is called again, so a retained queue with
  // no further user mutation was stranded indefinitely.
  it('re-arms the flush timer while the pending manager is unavailable', async () => {
    await createRoot(async (dispose) => {
      let manager: ReturnType<typeof makeFakePending> | null = null
      const submitOps = vi.fn().mockResolvedValue(committedResponse('b1'))
      const submitter = createOpsSubmitter({
        pending: () => manager as never,
        client: { submitOps } as never,
      })
      submitter.enqueue(batch('b1'))

      // No manager yet: nothing may go out, and the queued batch must be kept.
      await vi.advanceTimersByTimeAsync(100)
      expect(submitOps).not.toHaveBeenCalled()

      // The manager becomes available with NO further enqueue. A re-armed
      // timer is the only thing that can ship the retained batch.
      manager = makeFakePending()
      await vi.advanceTimersByTimeAsync(100)
      expect(submitOps).toHaveBeenCalledTimes(1)
      const arg = submitOps.mock.calls[0]![0] as { batches: { batchId: string }[] }
      expect(arg.batches.map(b => b.batchId)).toEqual(['b1'])

      // Exactly once: the drained queue stops the re-arm loop.
      await vi.advanceTimersByTimeAsync(1000)
      expect(submitOps).toHaveBeenCalledTimes(1)
      dispose()
    })
  })

  it('stops re-arming once the owner is disposed', async () => {
    await createRoot(async (dispose) => {
      const submitOps = vi.fn().mockResolvedValue(committedResponse('b1'))
      const submitter = createOpsSubmitter({
        pending: () => null,
        client: { submitOps } as never,
      })
      submitter.enqueue(batch('b1'))
      await vi.advanceTimersByTimeAsync(100)
      dispose()

      await vi.advanceTimersByTimeAsync(1000)
      expect(vi.getTimerCount()).toBe(0)
      expect(submitOps).not.toHaveBeenCalled()
    })
  })
})

describe('createOpsSubmitter (op coalescing)', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  function opacityBatch(batchId: string, opId: string, windowId: string, opacity: number) {
    return create(OpBatchSchema, {
      batchId,
      ops: [
        {
          opId,
          body: {
            case: 'setFloatingWindowRegister',
            value: {
              windowId,
              field: { case: 'opacity', value: opacity },
            },
          },
        },
      ],
    })
  }

  it('sends only the last write to a register and drops the superseded batches', async () => {
    await createRoot(async (dispose) => {
      const pending = makeFakePending()
      const submitOps = vi.fn().mockResolvedValue({ results: [] })
      const submitter = createOpsSubmitter({
        pending: () => pending as never,
        client: { submitOps } as never,
      })

      // A gesture-shaped burst: three writes to one register inside one window.
      submitter.enqueue(opacityBatch('b1', 'o1', 'w1', 0.9))
      submitter.enqueue(opacityBatch('b2', 'o2', 'w1', 0.8))
      submitter.enqueue(opacityBatch('b3', 'o3', 'w1', 0.7))
      await vi.advanceTimersByTimeAsync(20)

      expect(submitOps).toHaveBeenCalledTimes(1)
      const sent = submitOps.mock.calls[0]![0].batches
      expect(sent.map((b: { batchId: string }) => b.batchId)).toEqual(['b3'])
      dispose()
    })
  })

  // The integration point that makes coalescing safe. Each batch was already
  // applied speculatively at enqueue, and only a BatchResult clears a pending
  // entry -- so a batch the hub never sees must have its entry dropped here, or
  // the optimistic overlay waits on it for the life of the page.
  it('drops the pending entry of a batch that coalesced away entirely', async () => {
    await createRoot(async (dispose) => {
      const pending = makeFakePending()
      const submitOps = vi.fn().mockResolvedValue({ results: [] })
      const submitter = createOpsSubmitter({
        pending: () => pending as never,
        client: { submitOps } as never,
      })

      submitter.enqueue(opacityBatch('b1', 'o1', 'w1', 0.9))
      submitter.enqueue(opacityBatch('b2', 'o2', 'w1', 0.7))
      await vi.advanceTimersByTimeAsync(20)

      // Both were submitted speculatively; only the superseded one is reverted.
      expect(pending.submit).toHaveBeenCalledTimes(2)
      expect(pending.revertPendingBatch).toHaveBeenCalledTimes(1)
      expect(pending.revertPendingBatch).toHaveBeenCalledWith('b1')
      dispose()
    })
  })

  it('does not coalesce writes to different windows', async () => {
    await createRoot(async (dispose) => {
      const pending = makeFakePending()
      const submitOps = vi.fn().mockResolvedValue({ results: [] })
      const submitter = createOpsSubmitter({
        pending: () => pending as never,
        client: { submitOps } as never,
      })

      submitter.enqueue(opacityBatch('b1', 'o1', 'w1', 0.9))
      submitter.enqueue(opacityBatch('b2', 'o2', 'w2', 0.9))
      await vi.advanceTimersByTimeAsync(20)

      const sent = submitOps.mock.calls[0]![0].batches
      expect(sent.map((b: { batchId: string }) => b.batchId)).toEqual(['b1', 'b2'])
      expect(pending.revertPendingBatch).not.toHaveBeenCalled()
      dispose()
    })
  })
})

describe('createOpsSubmitter (parked-retry supersession)', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  function xBatch(batchId: string, opId: string, windowId: string, x: number) {
    return create(OpBatchSchema, {
      batchId,
      ops: [
        {
          opId,
          body: {
            case: 'setFloatingWindowRegister',
            value: {
              windowId,
              field: { case: 'x', value: x },
            },
          },
        },
      ],
    })
  }

  // A batch parked in transport backoff has left the queue but never reached
  // the hub, so dedup will not apply when its timer fires: it commits with a
  // FRESH canonical HLC, newer than the write that superseded it, and the stale
  // mid-gesture value wins LWW on the hub and every peer. A drag that hits one
  // dropped request would land the window back where it was mid-drag.
  it('cancels a parked retry once a newer write to the same register goes out', async () => {
    await createRoot(async (dispose) => {
      const pending = makeFakePending()
      const submitOps = vi.fn()
        .mockRejectedValueOnce(new Error('network down'))
        .mockResolvedValue(committedResponse('b2'))
      const submitter = createOpsSubmitter({
        pending: () => pending as never,
        client: { submitOps } as never,
      })

      // Drag frame 1 fails at the transport layer and parks.
      submitter.enqueue(xBatch('b1', 'o1', 'w1', 0.1))
      await vi.advanceTimersByTimeAsync(20)
      expect(submitOps).toHaveBeenCalledTimes(1)

      // Drag frame 2 goes out and supersedes it.
      submitter.enqueue(xBatch('b2', 'o2', 'w1', 0.9))
      await vi.advanceTimersByTimeAsync(20)
      expect(submitOps).toHaveBeenCalledTimes(2)
      expect(pending.revertPendingBatch).toHaveBeenCalledWith('b1')

      // Well past the transport backoff: the parked batch must NOT be re-sent.
      await vi.advanceTimersByTimeAsync(5000)
      const sentBatchIds: string[] = submitOps.mock.calls.flatMap(
        c => (c[0] as { batches: { batchId: string }[] }).batches.map(b => b.batchId),
      )
      expect(sentBatchIds).toEqual(['b1', 'b2'])
      dispose()
    })
  })

  it('still retries a parked batch nothing supersedes', async () => {
    await createRoot(async (dispose) => {
      const pending = makeFakePending()
      const submitOps = vi.fn()
        .mockRejectedValueOnce(new Error('network down'))
        .mockResolvedValueOnce(committedResponse('b2'))
        .mockResolvedValueOnce(committedResponse('b1'))
      const submitter = createOpsSubmitter({
        pending: () => pending as never,
        client: { submitOps } as never,
      })

      submitter.enqueue(xBatch('b1', 'o1', 'w1', 0.1))
      await vi.advanceTimersByTimeAsync(20)

      // A write to a DIFFERENT window must not cancel it.
      submitter.enqueue(xBatch('b2', 'o2', 'w2', 0.9))
      await vi.advanceTimersByTimeAsync(20)
      expect(pending.revertPendingBatch).not.toHaveBeenCalled()

      await vi.advanceTimersByTimeAsync(5000)
      const sentBatchIds: string[] = submitOps.mock.calls.flatMap(
        c => (c[0] as { batches: { batchId: string }[] }).batches.map(b => b.batchId),
      )
      expect(sentBatchIds).toContain('b1')
      expect(sentBatchIds.filter(id => id === 'b1')).toHaveLength(2)
      dispose()
    })
  })
})

// A `pagehide` flush that only ENQUEUES is inert on a real unload: enqueue arms
// a ~16 ms timer and the page is gone before it fires. What makes the op arrive
// is sending it over the keepalive transport, from inside the handler.
describe('createOpsSubmitter unload flush', () => {
  // Fake timers so `enqueue`'s 16 ms auto-flush cannot fire and add a call the
  // assertions here would attribute to the explicit flush under test.
  beforeEach(() => {
    vi.useFakeTimers()
    vi.mocked(userCRDTClient.submitOps).mockClear()
    vi.mocked(userCRDTUnloadClient.submitOps).mockClear()
  })
  afterEach(() => vi.useRealTimers())

  it('sends over the keepalive client when flushing for unload', async () => {
    const submitter = createOpsSubmitter({
      pending: () => makeFakePending() as never,
    })
    vi.mocked(userCRDTUnloadClient.submitOps).mockResolvedValue({ results: [] } as never)

    submitter.enqueue(batch('b1'))
    await submitter.flush({ unload: true })

    expect(userCRDTUnloadClient.submitOps).toHaveBeenCalledTimes(1)
    expect(userCRDTClient.submitOps).not.toHaveBeenCalled()
  })

  it('uses the ordinary client for a normal flush', async () => {
    const submitter = createOpsSubmitter({
      pending: () => makeFakePending() as never,
    })
    vi.mocked(userCRDTClient.submitOps).mockResolvedValue({ results: [] } as never)

    submitter.enqueue(batch('b1'))
    await submitter.flush()

    expect(userCRDTClient.submitOps).toHaveBeenCalledTimes(1)
    expect(userCRDTUnloadClient.submitOps).not.toHaveBeenCalled()
  })

  // keepalive shares a 64 KiB budget across every in-flight request and fails
  // outright above it, so an oversized unload flush must not be handed to it --
  // that would turn a probably-cancelled send into a guaranteed rejection.
  it('falls back to the ordinary client when the batch exceeds the keepalive budget', async () => {
    const submitter = createOpsSubmitter({
      pending: () => makeFakePending() as never,
    })
    vi.mocked(userCRDTClient.submitOps).mockResolvedValue({ results: [] } as never)

    const huge = create(OpBatchSchema, {
      batchId: 'huge',
      ops: Array.from({ length: 1000 }, () => ({})),
    })
    submitter.enqueue(huge)
    await submitter.flush({ unload: true })

    expect(userCRDTClient.submitOps).toHaveBeenCalledTimes(1)
    expect(userCRDTUnloadClient.submitOps).not.toHaveBeenCalled()
  })
})

describe('createOpsSubmitter durable outbox', () => {
  const account = storageAccountFor(TEST_HUB, 'outbox-user')

  beforeEach(() => {
    vi.stubGlobal('indexedDB', new IDBFactory())
    resetBrowserStorageForTests()
    setStorageAccountForTests('outbox-user')
    vi.useFakeTimers({
      toFake: [
        'setTimeout',
        'clearTimeout',
      ],
    })
  })

  afterEach(() => vi.useRealTimers())

  it('stages a valid batch before the unload send starts', async () => {
    const pending = pendingAtEpoch(7n)
    const submitter = createOpsSubmitter({
      pending: () => pending,
      storageAccount: () => account,
      client: {
        submitOps: vi.fn(),
      } as never,
    })
    const candidate = durableBatch(pending)

    submitter.enqueue(candidate)
    await flushStorageWrites()

    expect(await readOutboxBatches('ordinary')).toEqual([
      { ...candidate, epoch: 7n },
    ])
  })

  it('restores and submits a batch once after concurrent reload calls for the same account', async () => {
    const beforeReload = pendingAtEpoch(7n)
    const firstSubmitter = createOpsSubmitter({
      pending: () => beforeReload,
      storageAccount: () => account,
      client: {
        submitOps: vi.fn(),
      } as never,
    })
    const candidate = durableBatch(beforeReload)
    firstSubmitter.enqueue(candidate)
    await flushStorageWrites()
    expect(await readOutboxBatches('ordinary')).toEqual([candidate])

    const afterReload = pendingAtEpoch(7n)
    const submitOps = vi.fn().mockResolvedValue(committedResponse(candidate.batchId))
    const reloaded = createOpsSubmitter({
      pending: () => afterReload,
      storageAccount: () => account,
      client: { submitOps } as never,
    })
    await Promise.all([
      reloaded.restoreOutbox(),
      reloaded.restoreOutbox(),
    ])
    expect(afterReload.state.pendingBatches).toEqual([candidate])
    await reloaded.flush()
    await flushStorageWrites()

    expect(submitOps).toHaveBeenCalledTimes(1)
    expect(submitOps.mock.calls[0]?.[0].batches).toEqual([
      { ...candidate, epoch: 7n },
    ])
    expect(afterReload.state.pendingBatches).toEqual([])
    expect(await readOutboxBatches('ordinary')).toEqual([])
  })

  it('does not restore another account\'s batches', async () => {
    let activeAccount = account
    const ownerPending = pendingAtEpoch(7n)
    const owner = createOpsSubmitter({
      pending: () => ownerPending,
      storageAccount: () => activeAccount,
      client: {
        submitOps: vi.fn(),
      } as never,
    })
    owner.enqueue(durableBatch(ownerPending))
    await owner.restoreOutbox()
    await flushStorageWrites()

    setStorageAccountForTests('other-user')
    const otherAccount = storageAccountFor(TEST_HUB, 'other-user')
    activeAccount = otherAccount
    const otherPending = pendingAtEpoch(7n)
    const submitOps = vi.fn().mockResolvedValue({ results: [] })
    const other = createOpsSubmitter({
      pending: () => otherPending,
      storageAccount: () => activeAccount,
      client: { submitOps } as never,
    })
    await other.restoreOutbox()
    await other.flush()

    expect(submitOps).not.toHaveBeenCalled()
    expect(otherPending.state.pendingBatches).toEqual([])
  })

  function pinFixture() {
    const workspaceId = generateId()
    const pinId = generateId()
    const workerId = generateId()
    const pending = pendingAtEpoch(7n, create(UserCrdtStateSchema, {
      workspaces: {
        [workspaceId]: {
          workspaceId,
          rootNodeId: 'root',
          pins: {
            [pinId]: { workerId },
          },
        },
      },
    }))
    const context = { clock: pending.clock, originClientId: 'client' }
    const add = newBatch([
      addCheckoutPin(context, workspaceId, workerId, generateId()),
    ])
    const remove = newBatch([
      removeCheckoutPin(context, workspaceId, pinId),
    ])
    const submitOps = vi.fn()
    function open(manager = pending, canWriteWorkspace: (id: string) => boolean = () => true) {
      return createOpsSubmitter({
        pending: () => manager,
        storageAccount: () => account,
        canWriteWorkspace,
        client: { submitOps } as never,
      })
    }
    return {
      pending,
      add,
      remove,
      submitOps,
      open,
      workspaceId,
    }
  }

  it('persists each window independently before sending and leaves unresolved edits on disk', async () => {
    const { open, submitOps, add, remove, pending } = pinFixture()
    const a = open()
    const b = open(pendingAtEpoch(7n, pending.state.confirmedState))
    await Promise.all([
      a.restoreOutbox(),
      b.restoreOutbox(),
    ])
    const held = deferred<ReturnType<typeof guardedCommit>>()
    const started = deferred<void>()
    let stored: OpBatch[] = []
    submitOps.mockImplementationOnce(async () => {
      stored = await readOutboxBatches('pin')
      started.resolve()
      return held.promise
    }).mockImplementation(({ batches }: { batches: OpBatch[] }) => guardedCommit(batches[0]!))
    const first = a.enqueueAndWait(add)
    const sending = a.flush()
    await started.promise
    expect(stored).toEqual([
      { ...add, epoch: 7n },
    ])
    const second = b.enqueueAndWait(remove)
    await b.flush()
    expect(await second).toEqual({ kind: 'committed' })
    b.enqueue(durableBatch(pending))
    await b.flush()
    expect(await readOutboxBatches('pin')).toEqual(stored)
    expect(await readOutboxBatches('ordinary')).toEqual([])
    const reloaded = open(pendingAtEpoch(7n, pending.state.confirmedState))
    const previous = submitOps.mock.calls.length
    await reloaded.restoreOutbox()
    await reloaded.flush()
    expect(submitOps).toHaveBeenCalledTimes(previous)
    await reloaded.restoreCheckoutPinBatches()
    await reloaded.flush()
    expect(submitOps).toHaveBeenCalledTimes(previous + 1)
    expect(submitOps.mock.calls[previous]![0].batches).toEqual(stored)
    expect(await readOutboxBatches('pin')).toEqual([])
    held.resolve(guardedCommit(add))
    await sending
    expect(await first).toEqual({ kind: 'committed' })
    expect(await readOutboxBatches('pin')).toEqual([])
  })

  it.each(['add', 'remove'] as const)('restores an exhausted %s once and joins manual retries', async (kind) => {
    const fixture = pinFixture()
    const candidate = fixture[kind]
    candidate.epoch = 7n
    const bytes = toBinary(OpBatchSchema, candidate)
    await stageOutboxBatch(candidate).durable
    const submitter = fixture.open()
    fixture.submitOps.mockRejectedValue(new Error('offline'))
    await submitter.restoreOutbox()
    await submitter.flush()
    expect(fixture.submitOps).not.toHaveBeenCalled()
    await Promise.all([
      submitter.restoreCheckoutPinBatches(),
      submitter.restoreCheckoutPinBatches(),
    ])
    await submitter.flush()
    await vi.runAllTimersAsync()
    expect(fixture.submitOps).toHaveBeenCalledTimes(6)
    expect(submitter.retryablePinEdits()).toEqual([
      { batchId: candidate.batchId, workspaceId: fixture.workspaceId },
    ])
    expect(await readOutboxBatches('pin')).toEqual([candidate])
    fixture.submitOps.mockResolvedValue(guardedCommit(candidate))
    const first = submitter.retryPinEdit(candidate.batchId)
    const second = submitter.retryPinEdit(candidate.batchId)
    expect(first).toBe(second)
    await submitter.flush()
    expect(await first).toEqual({ kind: 'committed' })
    expect(fixture.submitOps).toHaveBeenCalledTimes(7)
    for (const [request] of fixture.submitOps.mock.calls)
      expect(toBinary(OpBatchSchema, request.batches[0])).toEqual(bytes)
    expect(submitter.retryablePinEdits()).toEqual([])
    expect(await readOutboxBatches('pin')).toEqual([])
  })

  it('keeps a pin on a local processing failure and ignores an overlapping restore', async () => {
    const { open, pending, submitOps, add, workspaceId } = pinFixture()
    const submitter = open()
    const delayed = deferred<OpBatch[]>()
    const read = vi.spyOn(outbox, 'readOutboxBatches').mockReturnValueOnce(delayed.promise)
    const restoring = submitter.restoreCheckoutPinBatches()
    submitOps.mockImplementation(({ batches }: { batches: OpBatch[] }) => guardedCommit(batches[0]!))
    const consume = vi.spyOn(pending, 'consumeBatchCommitted').mockImplementationOnce(() => {
      throw new Error('lost local result')
    })
    const first = submitter.enqueueAndWait(add)
    await submitter.flush()
    expect(await first).toEqual({ kind: 'unknown' })
    expect(submitter.retryablePinEdits()).toEqual([
      { batchId: add.batchId, workspaceId },
    ])
    const saved = await readOutboxBatches('pin')
    expect(saved).toHaveLength(1)
    consume.mockRestore()
    const retry = submitter.retryPinEdit(add.batchId)
    await submitter.flush()
    expect(await retry).toEqual({ kind: 'committed' })
    delayed.resolve(saved)
    await restoring
    await submitter.flush()
    expect(submitOps).toHaveBeenCalledTimes(2)
    expect(await readOutboxBatches('pin')).toEqual([])
    read.mockRestore()
  })

  it('rejects an incomplete pin receipt and cancels retry on account replacement', async () => {
    const { open, pending, submitOps, add, workspaceId } = pinFixture()
    const submitter = open()
    const malformed = guardedCommit(add)
    const result = malformed.results[0]!.outcome
    if (result.case !== 'committed')
      throw new Error('Missing test receipt')
    result.value.committed[0]!.canonicalHlc = undefined
    submitOps.mockResolvedValue(malformed)
    const first = submitter.enqueueAndWait(add)
    await submitter.flush()
    await vi.runAllTimersAsync()
    expect(await first).toEqual({ kind: 'unknown' })
    expect(Object.keys(pending.state.confirmedState.workspaces[workspaceId]!.pins)).toHaveLength(1)
    expect(await readOutboxBatches('pin')).toHaveLength(1)
    submitter.endAccount()
    expect(submitter.retryablePinEdits()).toEqual([])
    expect(await submitter.retryPinEdit(add.batchId)).toEqual({ kind: 'unknown' })
    expect(submitOps).toHaveBeenCalledTimes(6)
  })

  it('keeps an unresolved pin when the workspace is archived before a Keep retry', async () => {
    const { open, pending, submitOps, add, workspaceId } = pinFixture()
    let archived = false
    const submitter = open(pending, id => id === workspaceId && !archived)
    submitOps.mockRejectedValue(new Error('Receipt lost'))
    const attempt = submitter.enqueueAndWait(add)
    await submitter.flush()
    await vi.runAllTimersAsync()
    expect(await attempt).toEqual({ kind: 'unknown' })
    expect(submitOps).toHaveBeenCalledTimes(6)
    const stored = await readOutboxBatches('pin')
    expect(stored).toHaveLength(1)

    submitOps.mockResolvedValue(guardedCommit(add))
    archived = true
    const refused = submitter.retryPinEdit(add.batchId)
    await submitter.flush()
    expect(submitOps).toHaveBeenCalledTimes(6)
    expect(await refused).toEqual({ kind: 'unknown' })
    expect(await readOutboxBatches('pin')).toEqual(stored)

    archived = false
    const retried = submitter.retryPinEdit(add.batchId)
    await submitter.flush()
    expect(await retried).toEqual({ kind: 'committed' })
    expect(submitOps.mock.lastCall?.[0].batches).toEqual(stored)
  })

  it('sends an ordinary batch while a pin write in the same flush is pending', async () => {
    const { open, pending, submitOps, add } = pinFixture()
    const submitter = open()
    await submitter.restoreOutbox()
    const pinWrite = deferred<boolean>()
    const storage = vi.spyOn(outbox, 'stageOutboxBatch').mockReturnValueOnce({ durable: pinWrite.promise })
    const ordinary = durableBatch(pending)
    submitOps.mockImplementation(({ batches }: { batches: OpBatch[] }) => guardedCommit(batches[0]!))
    const pin = submitter.enqueueAndWait(add)
    submitter.enqueue(ordinary)
    const sending = submitter.flush()
    try {
      await flushStorageWrites()
      expect(submitOps.mock.calls.map(([request]) => request.batches)).toEqual([
        [ordinary],
      ])
    }
    finally {
      pinWrite.resolve(true)
      await sending
      storage.mockRestore()
    }
    expect(await pin).toEqual({ kind: 'committed' })
    expect(submitOps.mock.calls.map(([request]) => request.batches)).toEqual([
      [ordinary],
      [
        { ...add, epoch: 7n },
      ],
    ])
  })

  it('holds an unstored pin until an explicit retry can save the same batch', async () => {
    const { open, submitOps, add } = pinFixture()
    const write = vi.spyOn(outbox, 'stageOutboxBatch').mockReturnValueOnce({
      durable: Promise.resolve(false),
    })
    const submitter = open()
    const attempt = submitter.enqueueAndWait(add)
    await submitter.flush()
    expect(await attempt).toEqual({ kind: 'unknown' })
    expect(submitOps).not.toHaveBeenCalled()
    submitOps.mockResolvedValue(guardedCommit(add))
    const retry = submitter.retryPinEdit(add.batchId)
    await submitter.flush()
    expect(await retry).toEqual({ kind: 'committed' })
    expect(write).toHaveBeenCalledTimes(2)
    expect(write.mock.calls[0]?.[0]).toEqual(write.mock.calls[1]?.[0])
    write.mockRestore()
  })

  it('merges a concurrent enqueue after restored batches and persists both before submit', async () => {
    const pending = pendingAtEpoch(7n)
    const restored = durableBatch(pending, 'restored-batch', 'window-1')
    restored.epoch = 7n
    expect(await stageOutboxBatch(restored).durable).toBe(true)

    let durableIdsAtSubmit: string[] = []
    let submittedIds: string[] = []
    const submitOps = vi.fn(async (request: { batches: OpBatch[] }) => {
      submittedIds = request.batches.map(batch => batch.batchId)
      durableIdsAtSubmit = (await readOutboxBatches('ordinary')).map(batch => batch.batchId)
      return { results: [] }
    })
    const submitter = createOpsSubmitter({
      pending: () => pending,
      storageAccount: () => account,
      client: { submitOps } as never,
    })

    const restoring = submitter.restoreOutbox()
    submitter.enqueue(durableBatch(pending, 'new-batch', 'window-2'))
    await restoring
    await submitter.flush()

    expect(submitOps).toHaveBeenCalledTimes(1)
    expect(submittedIds).toEqual([
      'restored-batch',
      'new-batch',
    ])
    expect(durableIdsAtSubmit).toEqual([
      'restored-batch',
      'new-batch',
    ])
  })

  it('retries an unset guarded receipt and resolves the original waiter', async () => {
    const pending = pendingAtEpoch(7n)
    const candidate = prepareGuardedClose(pending)
    const submitOps = vi.fn()
      .mockResolvedValueOnce({
        results: [
          create(BatchResultSchema, { batchId: candidate.batchId }),
        ],
      })
      .mockImplementationOnce(async ({ batches }: { batches: OpBatch[] }) => guardedCommit(batches[0]!))
    const submitter = createOpsSubmitter({
      pending: () => pending,
      storageAccount: () => account,
      client: { submitOps } as never,
    })

    const outcome = vi.fn()
    void submitter.enqueueAndWait(candidate).then(outcome)
    await submitter.flush()

    expect(outcome).not.toHaveBeenCalled()
    expect(pending.state.speculativeState.tabs.root?.tombstoneAt).toBeUndefined()

    await vi.advanceTimersByTimeAsync(100)
    await submitter.flush()
    await flushStorageWrites()

    expect(submitOps).toHaveBeenCalledTimes(2)
    expect(outcome).toHaveBeenCalledExactlyOnceWith({ kind: 'committed' })
    expect(pending.state.speculativeState.tabs.root?.tombstoneAt).toBeDefined()
    expect(await readOutboxBatches('ordinary')).toEqual([])
  })

  it.each([
    {
      name: 'a parent edit',
      prepare: (pending: PendingOpsManager) => durableBatch(pending, 'parent-edit'),
      // The edit shows at once. The failed reconnect must not take it away.
      overlayAfterEnqueue: 42,
      overlay: (pending: PendingOpsManager) => pending.state.speculativeState.floatingWindows['window-1']?.x?.value,
    },
    {
      name: 'a guarded close',
      prepare: (pending: PendingOpsManager) => prepareGuardedClose(pending),
      // A close waits for the Hub's receipt and shows nothing before it.
      overlayAfterEnqueue: undefined,
      overlay: (pending: PendingOpsManager) => pending.state.speculativeState.tabs.root?.tombstoneAt,
    },
  ])('keeps $name pending when a sibling needs an epoch refresh and the reconnect fails', async ({ prepare, overlayAfterEnqueue, overlay }) => {
    // The Hub answers with the stale sibling's rejection alone, and the reconnect
    // that the rejection asks for fails. The batch without an answer keeps its
    // transport retry, its durable copy and its waiter, because none of them
    // depends on that reconnect.
    const pending = pendingAtEpoch(7n)
    const candidate = prepare(pending)
    const stale = durableBatch(pending, 'stale-sibling', 'window-2')
    stale.epoch = 6n
    // Each body is read while its request is in flight. The pending manager
    // writes the canonical HLC of a commit onto the operations of an ordinary
    // batch, so a body that is read later differs from the body that was sent.
    const bodies: Uint8Array[] = []
    const submitOps = vi.fn()
      .mockImplementationOnce(async ({ batches }: { batches: OpBatch[] }) => {
        bodies.push(toBinary(OpBatchSchema, batches[0]!))
        return rejectedResponse(stale.batchId, BatchRejectionReason.BATCH_REJECTION_STALE_EPOCH)
      })
      .mockImplementationOnce(async ({ batches }: { batches: OpBatch[] }) => {
        bodies.push(toBinary(OpBatchSchema, batches[0]!))
        return guardedCommit(batches[0]!)
      })
    const submitter = createOpsSubmitter({
      pending: () => pending,
      storageAccount: () => account,
      client: { submitOps } as never,
      reconnect: async () => {
        throw new Error('reconnect failed')
      },
    })

    const settled = vi.fn()
    void submitter.enqueueAndWait(candidate).then(settled)
    submitter.enqueue(stale)
    expect(overlay(pending)).toBe(overlayAfterEnqueue)
    await submitter.flush()
    await flushStorageWrites()

    expect(settled).not.toHaveBeenCalled()
    expect(overlay(pending)).toBe(overlayAfterEnqueue)
    expect(await readOutboxBatches('ordinary')).toEqual([
      expect.objectContaining({ batchId: candidate.batchId, epoch: 7n }),
    ])

    await vi.advanceTimersByTimeAsync(100)
    await submitter.flush()
    await flushStorageWrites()

    expect(submitOps).toHaveBeenCalledTimes(2)
    const resent = submitOps.mock.calls[1]![0].batches as OpBatch[]
    expect(resent.map(batch => batch.batchId)).toEqual([candidate.batchId])
    expect(bodies).toHaveLength(2)
    expect(bodies[1]).toEqual(bodies[0])
    expect(settled).toHaveBeenCalledExactlyOnceWith({ kind: 'committed' })
    expect(await readOutboxBatches('ordinary')).toEqual([])
  })

  it.each([
    { reason: BatchRejectionReason.BATCH_REJECTION_TAB_SUBTREE_CHANGED, unresolved: false },
    { reason: BatchRejectionReason.BATCH_REJECTION_STALE_EPOCH, unresolved: true },
  ])('correlates guarded refusal $reason and retains only an unresolved close', async ({ reason, unresolved }) => {
    const pending = pendingAtEpoch(7n)
    const candidate = prepareGuardedClose(pending)
    const submitted = deferred<OpBatch>()
    const reply = deferred<ReturnType<typeof rejectedResponse>>()
    const submitOps = vi.fn(({ batches }: { batches: OpBatch[] }) => {
      submitted.resolve(batches[0]!)
      return reply.promise
    })
    const submitter = createOpsSubmitter({
      pending: () => pending,
      storageAccount: () => account,
      client: { submitOps } as never,
    })

    const outcome = submitter.enqueueAndWait(candidate)
    const inFlight = submitter.flush()
    const sent = await submitted.promise
    expect(pending.state.speculativeState.tabs.root?.tombstoneAt).toBeUndefined()
    reply.resolve(rejectedResponse(sent.batchId, reason))
    await inFlight
    await flushStorageWrites()

    if (unresolved) {
      await expect(outcome).resolves.toEqual({ kind: 'unknown' })
      expect(await readOutboxBatches('ordinary')).toEqual([sent])
    }
    else {
      await expect(outcome).resolves.toMatchObject({
        kind: 'rejected',
        rejection: { reason },
      })
      expect(await readOutboxBatches('ordinary')).toEqual([])
    }
    expect(pending.state.pendingBatches).toEqual([])
    expect(pending.state.speculativeState.tabs.root?.tombstoneAt).toBeUndefined()
  })

  it('settles the guarded waiter when an epoch rejection cannot be retried', async () => {
    const pending = pendingAtEpoch(7n)
    const candidate = prepareGuardedClose(pending)
    const reason = BatchRejectionReason.BATCH_REJECTION_EPOCH_REQUIRED
    const submitOps = vi.fn().mockResolvedValue(rejectedResponse(candidate.batchId, reason))
    const submitter = createOpsSubmitter({
      pending: () => pending,
      storageAccount: () => account,
      client: { submitOps } as never,
    })

    const outcome = vi.fn()
    void submitter.enqueueAndWait(candidate).then(outcome)
    await submitter.flush()
    await flushStorageWrites()

    expect(outcome).toHaveBeenCalledExactlyOnceWith({
      kind: 'rejected',
      rejection: expect.objectContaining({ reason }),
    })
    expect(pending.state.pendingBatches).toEqual([])
    expect(await readOutboxBatches('ordinary')).toEqual([])
  })

  it('settles the outgoing waiter before a late commit crosses accounts', async () => {
    const pending = pendingAtEpoch(7n)
    const candidate = prepareGuardedClose(pending)
    const started = deferred<OpBatch>()
    const reply = deferred<ReturnType<typeof guardedCommit>>()
    const submitOps = vi.fn(({ batches }: { batches: OpBatch[] }) => {
      started.resolve(batches[0]!)
      return reply.promise
    })
    const [activeAccount, setActiveAccount] = createSignal(account)
    const { submitter, dispose } = createRoot(dispose => ({
      submitter: createOpsSubmitter({
        pending: () => pending,
        storageAccount: activeAccount,
        client: { submitOps } as never,
      }),
      dispose,
    }))

    try {
      const outcome = vi.fn()
      void submitter.enqueueAndWait(candidate).then(outcome)
      const inFlight = submitter.flush()
      const sentBatch = await started.promise

      setStorageAccountForTests('next-user')
      setActiveAccount(storageAccountFor(TEST_HUB, 'next-user'))
      await Promise.resolve()
      const outcomeBeforeReply = outcome.mock.calls.slice()

      reply.resolve(guardedCommit(sentBatch))
      await inFlight

      expect(outcomeBeforeReply).toEqual([
        [
          { kind: 'unknown' },
        ],
      ])
      expect(outcome).toHaveBeenCalledExactlyOnceWith({ kind: 'unknown' })
      expect(pending.state.confirmedState.tabs.root?.tombstoneAt).toBeUndefined()
      expect(await readOutboxBatches('ordinary')).toEqual([])

      setStorageAccountForTests('outbox-user')
      expect(await readOutboxBatches('ordinary')).toEqual([sentBatch])
    }
    finally {
      dispose()
    }
  })

  it.each(['open', 'reloaded'] as const)('recovers the receipt of a committed close with a lost reply on a %s page', async (page) => {
    const pending = pendingAtEpoch(7n)
    const candidate = prepareGuardedClose(pending)
    const canonical = pendingAtEpoch(7n, pending.state.confirmedState)
    const started = deferred<{ wire: Uint8Array, receipt: ReturnType<typeof guardedCommit> }>()
    const reply = deferred<never>()
    const canonicalCommit = vi.fn((wire: Uint8Array) => {
      const request = fromBinary(OpBatchSchema, wire)
      const receipt = guardedCommit(request)
      const outcome = receipt.results[0]!.outcome
      if (outcome.case !== 'committed')
        throw new Error('a canonical commit needs a successful receipt')
      canonical.submit(request)
      canonical.consumeBatchCommitted(request.batchId, outcome.value)
      return receipt
    })
    const retry = vi.fn(async ({ batches }: { batches: OpBatch[] }) => {
      const { wire, receipt } = await started.promise
      expect(batches.map(batch => toBinary(OpBatchSchema, batch))).toEqual([wire])
      return receipt
    })
    const submitOps = vi.fn(({ batches }: { batches: OpBatch[] }) => {
      if (canonicalCommit.mock.calls.length)
        return retry({ batches })
      expect(batches).toHaveLength(1)
      const wire = toBinary(OpBatchSchema, batches[0]!)
      started.resolve({
        wire,
        receipt: canonicalCommit(wire),
      })
      return reply.promise
    })
    const { first, dispose } = createRoot(dispose => ({
      first: createOpsSubmitter({
        pending: () => pending,
        storageAccount: () => account,
        client: { submitOps } as never,
      }),
      dispose,
    }))

    try {
      const authorizeTeardown = vi.fn()
      const outcome = first.enqueueAndWait(candidate)
      void outcome.then((result) => {
        if (result.kind === 'committed')
          authorizeTeardown()
      })
      const inFlight = first.flush()
      const { wire } = await started.promise
      candidate.tabClosePlans[0]?.descendants.pop()
      expect(canonical.state.confirmedState.tabs.root?.tombstoneAt?.physical).toBe(100n)
      expect(canonical.state.confirmedState.tabs.child?.tombstoneAt?.physical).toBe(100n)
      expect(pending.state.speculativeState.tabs.root?.tombstoneAt).toBeUndefined()
      expect(authorizeTeardown).not.toHaveBeenCalled()
      const removed = create(EntityRemovedSchema, {
        entity: {
          case: 'tab',
          value: { tabId: 'child', tabType: TabType.TERMINAL },
        },
      })
      expect(pending.consumeEntityRemoved(removed)).toEqual({ droppedPending: false })
      expect(pending.state.pendingBatches.map(batch => toBinary(OpBatchSchema, batch))).toEqual([wire])
      reply.reject(new Error('commit response lost'))
      await inFlight
      expect(authorizeTeardown).not.toHaveBeenCalled()

      if (page === 'open') {
        await vi.advanceTimersByTimeAsync(100)
        await first.flush()
        await expect(outcome).resolves.toEqual({ kind: 'committed' })
        expect(authorizeTeardown).toHaveBeenCalledTimes(1)
      }
      else {
        dispose()
        await expect(outcome).resolves.toEqual({ kind: 'unknown' })

        const reloaded = pendingAtEpoch(8n, canonical.state.confirmedState)
        expect(reloaded.state.confirmedState.tabs.root?.tombstoneAt?.physical).toBe(100n)
        expect(reloaded.state.confirmedState.tabs.child?.tombstoneAt?.physical).toBe(100n)
        const resubmitter = createOpsSubmitter({
          pending: () => reloaded,
          storageAccount: () => account,
          client: { submitOps: retry } as never,
        })
        await resubmitter.restoreOutbox()
        expect(reloaded.state.pendingBatches.map(batch => toBinary(OpBatchSchema, batch))).toEqual([wire])
        await resubmitter.flush()
        expect(reloaded.state.pendingBatches).toEqual([])
        expect(authorizeTeardown).not.toHaveBeenCalled()
      }
      await flushStorageWrites()
      expect(canonicalCommit).toHaveBeenCalledTimes(1)
      expect(retry).toHaveBeenCalledTimes(1)
      expect(await readOutboxBatches('ordinary')).toEqual([])
    }
    finally {
      dispose()
    }
  })

  it('restores and sends the original parent move after a target was redacted', async () => {
    const pending = pendingAtEpoch(7n)
    pending.state.confirmedState.nodes.destination = create(NodeRecordSchema, { nodeId: 'destination' })
    for (const tabId of ['moved', 'child']) {
      pending.state.confirmedState.tabs[tabId] = create(TabRecordSchema, {
        tabId,
        tabType: TabType.AGENT,
        tileId: { value: 'source' },
        parentTabId: {
          value: tabId === 'child'
            ? 'moved'
            : '',
        },
      })
    }
    const ctx = { originClientId: 'client', clock: pending.clock }
    const candidate = newBatch([
      setTabTileId(ctx, TabType.AGENT, 'moved', 'destination'),
      setTabParent(ctx, TabType.AGENT, 'child', ''),
    ])
    const started = deferred<Uint8Array>()
    const reply = deferred<never>()
    const { first, dispose } = createRoot(dispose => ({
      first: createOpsSubmitter({
        pending: () => pending,
        storageAccount: () => account,
        client: {
          submitOps({ batches }: { batches: OpBatch[] }) {
            started.resolve(toBinary(OpBatchSchema, batches[0]!))
            return reply.promise
          },
        } as never,
      }),
      dispose,
    }))

    first.enqueue(candidate)
    const inFlight = first.flush()
    const wire = await started.promise
    pending.consumeEntityRemoved(create(EntityRemovedSchema, {
      entity: {
        case: 'tab',
        value: { tabId: 'moved', tabType: TabType.AGENT },
      },
    }))
    expect(pending.state.speculativeState.tabs.moved, 'no phantom tab').toBeUndefined()
    expect(pending.state.speculativeState.tabs.child?.parentTabId?.value, 'no companion detach').toBe('moved')
    reply.reject(new Error('move response lost'))
    await inFlight
    dispose()

    const reloaded = pendingAtEpoch(8n, pending.state.confirmedState)
    const retry = vi.fn(async ({ batches }: { batches: OpBatch[] }) => {
      expect(batches.map(batch => toBinary(OpBatchSchema, batch))).toEqual([wire])
      return rejectedResponse(candidate.batchId, BatchRejectionReason.BATCH_REJECTION_FORBIDDEN_WORKSPACE)
    })
    const resubmitter = createOpsSubmitter({
      pending: () => reloaded,
      storageAccount: () => account,
      client: { submitOps: retry } as never,
    })
    await resubmitter.restoreOutbox()
    expect(reloaded.state.speculativeState.tabs.moved).toBeUndefined()
    expect(reloaded.state.speculativeState.tabs.child?.parentTabId?.value).toBe('moved')
    await resubmitter.flush()
    await flushStorageWrites()
    expect(retry).toHaveBeenCalledTimes(1)
    expect(await readOutboxBatches('ordinary')).toEqual([])
  })

  it('keeps a guarded close unresolved when its dedup epoch has expired', async () => {
    const pending = pendingAtEpoch(7n)
    const candidate = prepareGuardedClose(pending)
    candidate.epoch = 7n
    expect(await stageOutboxBatch(candidate).durable).toBe(true)

    const reloaded = pendingAtEpoch(9n)
    const submitOps = vi.fn()
    const submitter = createOpsSubmitter({
      pending: () => reloaded,
      storageAccount: () => account,
      client: { submitOps } as never,
    })
    await submitter.restoreOutbox()
    await submitter.flush()
    await flushStorageWrites()

    expect(submitOps).not.toHaveBeenCalled()
    expect(reloaded.state.pendingBatches).toEqual([])
    expect(await readOutboxBatches('ordinary')).toEqual([candidate])
    expect(showWarnToast).toHaveBeenCalledWith('Some tab close results could not be confirmed. Review the current workspace tabs.')
  })

  it('drops a restored write when the canonical register is newer', async () => {
    const beforeReload = pendingAtEpoch(7n)
    const firstSubmitter = createOpsSubmitter({
      pending: () => beforeReload,
      storageAccount: () => account,
      client: {
        submitOps: vi.fn(),
      } as never,
    })
    firstSubmitter.enqueue(durableBatch(beforeReload))
    await flushStorageWrites()

    const afterReload = pendingAtEpoch(7n)
    afterReload.state.confirmedState.floatingWindows['window-1'] = create(FloatingWindowRecordSchema, {
      windowId: 'window-1',
      x: {
        value: 100,
        hlc: create(HLCSchema, { physical: BigInt(Date.now()) + 1_000_000n, logical: 0n, clientId: 'peer' }),
      },
    })
    const submitOps = vi.fn().mockResolvedValue({ results: [] })
    const reloaded = createOpsSubmitter({
      pending: () => afterReload,
      storageAccount: () => account,
      client: { submitOps } as never,
    })
    await reloaded.restoreOutbox()
    await reloaded.flush()
    await flushStorageWrites()

    expect(submitOps).not.toHaveBeenCalled()
    expect(afterReload.state.pendingBatches).toEqual([])
    expect(await readOutboxBatches('ordinary')).toEqual([])
  })

  it('settles a waiter when epoch-required rejection fails reconnect', async () => {
    const pending = pendingAtEpoch(7n)
    const batch = durableBatch(pending, 'epoch-req')
    const submitOps = vi.fn().mockResolvedValueOnce(
      rejectedResponse(batch.batchId, BatchRejectionReason.BATCH_REJECTION_EPOCH_REQUIRED),
    )
    const submitter = createOpsSubmitter({
      pending: () => pending,
      storageAccount: () => account,
      client: { submitOps } as never,
      reconnect: async () => {
        throw new Error('reconnect failed')
      },
    })

    const settled = vi.fn()
    void submitter.enqueueAndWait(batch).then(settled)
    await submitter.flush()
    await flushStorageWrites()

    expect(settled).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
      kind: 'rejected',
      rejection: expect.objectContaining({ reason: BatchRejectionReason.BATCH_REJECTION_EPOCH_REQUIRED }),
    }))
    expect(pending.state.pendingBatches).toEqual([])
  })

  it('reverts and settles unhandled pending batches when response processing throws', async () => {
    const pending = pendingAtEpoch(7n)
    const first = durableBatch(pending, 'boom-first', 'window-1')
    const second = durableBatch(pending, 'unhandled-second', 'window-2')
    const origConsume = pending.consumeBatchCommitted.bind(pending)
    vi.spyOn(pending, 'consumeBatchCommitted').mockImplementationOnce(() => {
      throw new Error('processing failure')
    }).mockImplementation(origConsume)
    const submitOps = vi.fn().mockResolvedValueOnce({
      results: [
        ...guardedCommit(first).results,
        ...guardedCommit(second).results,
      ],
    })
    const submitter = createOpsSubmitter({
      pending: () => pending,
      storageAccount: () => account,
      client: { submitOps } as never,
    })

    const settledSecond = vi.fn()
    submitter.enqueue(first)
    void submitter.enqueueAndWait(second).then(settledSecond)
    await submitter.flush()
    await flushStorageWrites()

    expect(settledSecond).toHaveBeenCalledExactlyOnceWith({ kind: 'unknown' })
    expect(pending.state.pendingBatches).toEqual([])
  })

  it('keeps another window’s staged ordinary batch durable when this window finishes its own batch', async () => {
    const pending = pendingAtEpoch(7n)
    const windowABatch = durableBatch(pending, 'win-a-batch', 'window-a')
    windowABatch.epoch = 7n
    const windowBBatch = durableBatch(pending, 'win-b-batch', 'window-b')
    const submitOps = vi.fn(async ({ batches }: { batches: OpBatch[] }) => ({
      results: batches.flatMap(b => guardedCommit(b).results),
    }))
    const submitterB = createOpsSubmitter({
      pending: () => pending,
      storageAccount: () => account,
      client: { submitOps } as never,
    })
    await submitterB.restoreOutbox()

    // Window A stages its batch in IndexedDB while Window B is already running.
    expect(await stageOutboxBatch(windowABatch).durable).toBe(true)

    // Window B enqueues and commits its own batch; dropping win-b-batch must not clobber win-a-batch.
    submitterB.enqueue(windowBBatch)
    await submitterB.flush()
    await flushStorageWrites()

    expect(await readOutboxBatches('ordinary')).toEqual([windowABatch])
  })
})
