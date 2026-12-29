import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { TabCloseOutcome } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { workerTab } from '~/api/workerRpc'
import { showWarnToast } from '~/components/common/Toast'
import { WorktreeAction } from '~/generated/proto/leapmux/v1/common_pb'
import { awaitTabCloseOutcome } from '~/lib/tabCloseOutcomes'
import { toastCloseFailure, warnWorktreeUnreachable } from './closeResultToast'

/**
 * What the user answered about the worktree of a tab that closes. A REMOVE
 * carries the commit that the user reviewed (`''` for an unborn HEAD): the
 * Worker removes the worktree only while HEAD still points at it.
 */
export type WorktreeCloseChoice
  = | { action: WorktreeAction.UNSPECIFIED }
    | { action: WorktreeAction.KEEP }
    | { action: WorktreeAction.REMOVE, expectedHeadCommit: string, force?: boolean, reviewedForceReasons?: readonly string[] }

/** The user gave no answer, so the worktree stays for now. */
export const NO_WORKTREE_CHOICE: WorktreeCloseChoice = { action: WorktreeAction.UNSPECIFIED }

/**
 * The user answered that the worktree stays. The Worker then never deletes it
 * in its cleanup of old Automation runs, so a close without such an answer
 * must use `NO_WORKTREE_CHOICE`.
 */
export const KEEP_WORKTREE: WorktreeCloseChoice = { action: WorktreeAction.KEEP }

/**
 * Send the close of one tab to the worker that hosts it, and wait for its
 * outcome.
 *
 * Every tab type closes through this one sequence, after the caller has
 * removed the tab locally: the tab leaves the screen at once, and the worker
 * close runs behind it. The caller keeps the local cleanup that its tab type
 * needs.
 *
 * The worker acknowledges the request at once and closes the tab in the
 * background. It reports the outcome as the private event TabCloseFinished,
 * which carries the close_id of this request. The waiter is registered before
 * the request, so an outcome that arrives before the reply is not lost.
 *
 * Resolves with the outcome, or with undefined when no outcome came:
 * - With no worker to send the close to, a REMOVE cannot reach the worktree,
 *   so a warning says so instead of letting the caller assume a removal.
 * - A rejected RPC shows `failLabel` with the error.
 * - The worker reported no outcome within the client's wait.
 *
 * The delete-branch flow reads that undefined as an unknown worktree outcome.
 * The type the request sends is a fallback only: the worker reads the kind of
 * the tab from the row that it deletes.
 */
export async function closeTabOnWorker(
  workerId: string,
  tab: { type: TabType, id: string },
  worktree: WorktreeCloseChoice,
  failLabel: string,
): Promise<TabCloseOutcome | undefined> {
  if (!workerId) {
    warnWorktreeUnreachable(worktree.action)
    return undefined
  }
  const waiter = awaitTabCloseOutcome(workerId)
  try {
    await workerTab.closeTab(workerId, {
      tab: { tabType: tab.type, tabId: tab.id },
      worktreeAction: worktree.action,
      closeId: waiter.closeId,
      // The pin, force flag, and reviewed force reasons go with a REMOVE only,
      // also when the pin is '' (an unborn HEAD).
      ...(worktree.action === WorktreeAction.REMOVE
        ? {
            expectedHeadCommit: worktree.expectedHeadCommit,
            forceWorktreeRemoval: Boolean(worktree.force),
            ...(worktree.force && worktree.reviewedForceReasons?.length
              ? {
                  reviewedForceReasons: [...worktree.reviewedForceReasons],
                }
              : {}),
          }
        : {}),
    })
  }
  catch (err) {
    waiter.cancel()
    showWarnToast(failLabel, err)
    return undefined
  }
  const outcome = await waiter.outcome
  toastCloseFailure(outcome)
  return outcome
}
