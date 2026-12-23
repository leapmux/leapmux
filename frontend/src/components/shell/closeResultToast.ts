import type { DeletedCommit } from './deletionToast'
import type { WorktreeBranchCleanup } from '~/generated/proto/leapmux/v1/common_pb'
import type { TabCloseOutcome } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { showWarnToast } from '~/components/common/Toast'
import { WorktreeAction, WorktreeRemovalOutcome } from '~/generated/proto/leapmux/v1/common_pb'
import { showDeletionToast } from './deletionToast'

/**
 * Maps the outcome of one REMOVE close, plus whether the worktree was tracked
 * at inspect time, to the info toast to show, or null when the caller must
 * stay silent (a FAILED close already warn-toasted its own git error and path
 * for manual cleanup).
 *
 * Precedence is ground-truth-first: a real REMOVED / STILL_REFERENCED
 * outcome reported by the worker wins over the inspect-time
 * `trackedAtInspect` snapshot, which can be stale — the worktree may have
 * been adopted (gained a DB row) between inspect and confirm. It lives here,
 * beside the close-failure toast, so a hook does not import it from a dialog
 * component -- and so the precedence is unit-testable without rendering.
 */
export function worktreeRemovalToast(
  result: TabCloseOutcome | undefined,
  trackedAtInspect: boolean,
): string | null {
  switch (result?.worktreeRemoval) {
    case WorktreeRemovalOutcome.REMOVED: {
      // The close brought the worktree's ref-count to zero and the worker
      // removed it. A deleted branch is named; a kept one gets its own
      // warning from warnKeptBranch.
      const cleanup = result.branchCleanup
      return cleanup && !cleanup.keptReason
        ? `Worktree and branch ${cleanup.branchName} removed`
        : 'Worktree removed'
    }
    case WorktreeRemovalOutcome.FAILED:
      // The close pipeline already warn-toasted the git error and the
      // worktree path for manual cleanup (toastCloseFailure); don't also
      // claim success.
      return null
    case WorktreeRemovalOutcome.STILL_REFERENCED:
      // The close dropped this tab's link but the worker still counted
      // siblings, so it correctly kept the worktree. Only a tracked worktree
      // can report STILL_REFERENCED (an untracked one degrades REMOVE to
      // KEEP), so this wins over a stale empty-`worktreeId` snapshot: a
      // worktree adopted between inspect and confirm is tracked-and-in-use,
      // not "untracked".
      return 'Worktree still in use elsewhere'
    case WorktreeRemovalOutcome.UNSPECIFIED:
    case undefined:
      break
  }
  if (!result) {
    // The close returned no definitive outcome: its RPC was rejected, there
    // was no worker to reach, the local close threw, or no outcome arrived in
    // time (each already warn-toasted its own detail). The worker may or may
    // not have removed the worktree, so say it couldn't be confirmed.
    return 'Could not confirm the worktree removal'
  }
  if (!trackedAtInspect) {
    // No DB row backed this worktree (created outside LeapMux via `git
    // worktree add`) and nothing removed it, so REMOVE degraded to KEEP
    // server-side and the dir stays on disk — say so rather than claiming
    // a removal.
    return 'Worktree kept: LeapMux does not track it'
  }
  // The close reported neither a removal nor a live reference. The directory
  // remains. Database cleanup cannot complete a requested Git removal.
  return 'Worktree not removed'
}

// toastCloseFailure surfaces a partial tab-close failure. No-op on
// success (empty failureMessage or missing outcome). The backend always
// pairs failureMessage with a failureDetail (err.Error()), but we guard
// against empty detail defensively.
export function toastCloseFailure(result: TabCloseOutcome | undefined): void {
  if (!result || !result.failureMessage)
    return
  showWarnToast(result.failureDetail
    ? `${result.failureMessage}: ${result.failureDetail}`
    : result.failureMessage)
}

// warnKeptBranch warns about the branch of a removed worktree that the
// Worker kept, with the Worker's reason. No-op when the Worker deleted the
// branch or knew no branch.
export function warnKeptBranch(cleanup: WorktreeBranchCleanup | undefined): void {
  if (cleanup?.keptReason)
    showWarnToast(`Kept branch ${cleanup.branchName}. ${cleanup.keptReason}`)
}

// The commit of the branch that the Worker deleted with a worktree. A kept
// branch still holds its commit, so its cleanup carries none.
export function deletedBranchCommit(cleanup: WorktreeBranchCleanup | undefined): DeletedCommit | undefined {
  return cleanup?.deletedCommit
    ? { holder: 'branch', id: cleanup.deletedCommit }
    : undefined
}

// reportWorktreeRemoval reports the outcome of one REMOVE close: the info
// toast of worktreeRemovalToast with the commit of the deleted branch or of
// the removed detached HEAD, and the warning for a kept branch.
export function reportWorktreeRemoval(result: TabCloseOutcome | undefined, trackedAtInspect: boolean): void {
  const message = worktreeRemovalToast(result, trackedAtInspect)
  if (message) {
    showDeletionToast(message, result?.detachedHeadCommit
      ? { holder: 'detached HEAD', id: result.detachedHeadCommit }
      : deletedBranchCommit(result?.branchCleanup))
  }
  if (result?.worktreeRemoval === WorktreeRemovalOutcome.REMOVED)
    warnKeptBranch(result.branchCleanup)
}

// warnWorktreeUnreachable surfaces the "tab closed locally, but no
// worker connection so a REMOVE couldn't reach the worktree" warning.
// No-op for non-REMOVE actions. Centralizes the copy and the REMOVE
// guard for the two paths that close a tab without a worker:
// closeTabOnWorker with no worker to dispatch the close RPC to, and
// handleTabClose after its inspect found the worker offline.
export function warnWorktreeUnreachable(worktreeAction: WorktreeAction): void {
  if (worktreeAction === WorktreeAction.REMOVE)
    showWarnToast('Closed the tab, but could not remove its worktree (no connection to the Worker).')
}
