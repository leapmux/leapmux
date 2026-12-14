import type { Component } from 'solid-js'
import type { BranchGitState } from '~/generated/proto/leapmux/v1/git_pb'
import { Show } from 'solid-js'
import { workerGit } from '~/api/workerRpc'
import { Spinner } from '~/components/common/Spinner'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { useDialogSubmit } from '~/hooks/useDialogSubmit'

interface PushBranchButtonProps {
  workerId: string
  /**
   * Directory to push from.
   *
   * A dir rather than an anchor tab, because the tab was only ever a way to
   * look one up on the worker -- and for a FILE tab that lookup goes through
   * `worker_tab_payloads`, a row the client writes fire-and-forget and a peer's
   * close hard-deletes, so it could be gone while the tab was still on screen.
   * Callers pass a dir they already hold locally (a tab's `workingDir`, or the
   * one the inspect response echoed back), so the push depends on no worker row
   * at all. The worker still refuses a dir the caller has no open tab in.
   */
  workingDir: string | (() => string)
  /**
   * Fresh inspect snapshot. Drives the button label only
   * ("Commit and Push" vs. "Push"). The server-side push always re-probes
   * the dirty tree and push configuration because a terminal or IDE
   * can mutate state between inspect and push, and trusting a cached
   * snapshot there was the source of past bugs.
   */
  gitState: BranchGitState | undefined
  /**
   * Called after the push succeeds. Use it to refresh any local
   * inspect/state so the dialog reflects the post-push status.
   */
  onPushed: () => Promise<void> | void
  /** Reports a push from dispatch through the post-push refresh. */
  onPendingChange?: (pending: boolean) => void
  /** Set to true while a sibling action is in flight. */
  disabled?: boolean
}

export const PushBranchButton: Component<PushBranchButtonProps> = (props) => {
  // useDialogSubmit owns the spinner + try/catch/finally. The `onError`
  // callback receives the raw `err` so the toast helper can extract its
  // own message — the dialog has no inline error slot for this button.
  const { submitting, pending, run } = useDialogSubmit({
    onError: err => showWarnToast('Failed to push branch', err),
  })

  const handleClick = () => {
    if (props.disabled)
      return
    const resolveWorkingDir = props.workingDir
    const workingDir = typeof resolveWorkingDir === 'function'
      ? resolveWorkingDir()
      : resolveWorkingDir
    if (!workingDir)
      return
    void run(async () => {
      const setPending = props.onPendingChange
      setPending?.(true)
      try {
        await workerGit.pushBranch(props.workerId, { workingDir })
        await props.onPushed()
        showInfoToast('Branch pushed successfully')
      }
      finally {
        setPending?.(false)
      }
    })
  }

  return (
    <button type="button" onClick={handleClick} disabled={pending() || props.disabled}>
      {props.gitState?.hasUncommittedChanges ? 'Commit and Push' : 'Push'}
      <Show when={submitting.loading()}><Spinner /></Show>
    </button>
  )
}
