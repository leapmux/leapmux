import type { Accessor } from 'solid-js'
import type { TabCloseOutcome } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { createSignal } from 'solid-js'
import { channelManager } from '~/api/workerRpc'
import { TAB_CLOSE_CLIENT_WAIT_MS } from '~/generated/contracts/tab-close'
import { sameKeys } from '~/lib/sameKeys'

/**
 * The waiters for the outcome of a background tab close.
 *
 * `CloseTab` replies before the close ends. The Worker reports the outcome as
 * the private event `TabCloseFinished`, which carries the `close_id` of the
 * request. A caller registers a waiter here before it sends the request, so an
 * outcome that arrives before the reply is not lost. The bootstrap of a new
 * subscription replays every outcome that the Worker still keeps, including
 * outcomes of earlier closes of the same tab. Their `close_id` differs, so they
 * match no waiter.
 */

interface TabCloseWaiter {
  workerId: string
  settle: (outcome: TabCloseOutcome | undefined) => void
}

const waiters = new Map<string, TabCloseWaiter>()

const [pendingWorkers, setPendingWorkers] = createSignal<ReadonlySet<string>>(new Set(), { equals: sameKeys })

function publishPendingWorkers(): void {
  setPendingWorkers(new Set([
    ...waiters.values(),
  ].map(waiter => waiter.workerId)))
}

export interface TabCloseOutcomeWaiter {
  /** The `close_id` to send with the `CloseTab` request. */
  closeId: string
  /**
   * Resolves with the outcome that the Worker reported. Resolves `undefined`
   * when no outcome arrives within `TAB_CLOSE_CLIENT_WAIT_MS`, on `cancel()`,
   * or when the identity of the page's channels ends, as at a sign-out. A
   * Worker restart loses the outcome, so the wait has a limit. A reconnect
   * does not end the wait: the bootstrap of the new subscription replays the
   * outcome.
   */
  outcome: Promise<TabCloseOutcome | undefined>
  /** Stops waiting, for a request that the Worker refused. */
  cancel: () => void
}

/** Registers a waiter for the outcome of one close on `workerId`. */
export function awaitTabCloseOutcome(workerId: string): TabCloseOutcomeWaiter {
  const closeId = crypto.randomUUID()
  // The identity signal only. The scope's own signal also aborts when the
  // channel pool closes, which a WebSocket reconnect does, and the outcome
  // still arrives on the next subscription.
  const signal = channelManager.captureOpenScope().identity?.signal
  let settle: (outcome: TabCloseOutcome | undefined) => void = () => {}
  const outcome = new Promise<TabCloseOutcome | undefined>((resolve) => {
    let timer: ReturnType<typeof setTimeout> | undefined
    const onAbort = () => settle(undefined)
    const waiter: TabCloseWaiter = {
      workerId,
      settle: value => settle(value),
    }
    settle = (value) => {
      if (waiters.get(closeId) !== waiter)
        return
      waiters.delete(closeId)
      clearTimeout(timer)
      signal?.removeEventListener('abort', onAbort)
      publishPendingWorkers()
      resolve(value)
    }
    waiters.set(closeId, waiter)
    publishPendingWorkers()
    timer = setTimeout(onAbort, TAB_CLOSE_CLIENT_WAIT_MS)
    if (signal?.aborted)
      onAbort()
    else
      signal?.addEventListener('abort', onAbort, { once: true })
  })
  return {
    closeId,
    outcome,
    cancel: () => settle(undefined),
  }
}

/**
 * Resolves the waiter of `closeId` on `workerId` with `outcome`. An outcome
 * that no waiter of that Worker holds is dropped: a replay, or the close of
 * another client.
 */
export function deliverTabCloseOutcome(workerId: string, closeId: string, outcome: TabCloseOutcome): void {
  const waiter = waiters.get(closeId)
  if (waiter?.workerId === workerId)
    waiter.settle(outcome)
}

/**
 * The Workers that hold a waiter. The private event streams stay open for each
 * of them, because the close of a Worker's last tab would otherwise close the
 * stream that must deliver its outcome.
 */
export function pendingTabCloseWorkers(): Accessor<ReadonlySet<string>> {
  return pendingWorkers
}
