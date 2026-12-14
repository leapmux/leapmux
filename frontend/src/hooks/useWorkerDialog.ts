import type { WorkerDialogContextOptions } from '~/hooks/createWorkerDialogContext'
import type { UseDialogSubmitOptions } from '~/hooks/useDialogSubmit'
import type { GitModeIntent } from '~/hooks/useGitModeState'
import type { UseGitPathInfoOptions } from '~/hooks/useGitPathInfo'
import { createWorkerDialogContext } from '~/hooks/createWorkerDialogContext'
import { useDialogSubmit } from '~/hooks/useDialogSubmit'
import { useGitModeState } from '~/hooks/useGitModeState'
import { useGitPathInfo } from '~/hooks/useGitPathInfo'

export interface WorkerDialogGitModeOptions {
  /**
   * Initial GitModeIntent. Pass for dialogs that open on a non-default
   * mode (e.g. ChangeBranchDialog defaults to `SwitchBranch`) so the
   * radio paints correctly on first render.
   */
  initialIntent?: GitModeIntent
}

export interface UseWorkerDialogOptions {
  /** Options for the `useDialogSubmit` sub-hook (fallback, formatError, timeoutMs). */
  submit?: UseDialogSubmitOptions
  /**
   * Options for the `createWorkerDialogContext` sub-hook
   * (preselectedWorkerId, defaultWorkingDir, singleWorkerId). `onError`
   * is wired internally to `submit.setError` so the dialog shows
   * fleet-listing failures in the same slot as submit failures.
   */
  worker?: Omit<WorkerDialogContextOptions, 'onError'>
  /** Options for the `useGitModeState` sub-hook. */
  gitMode?: WorkerDialogGitModeOptions
  /** Options for the `useGitPathInfo` sub-hook. */
  pathInfo?: UseGitPathInfoOptions
}

/**
 * Composes the four scaffolding hooks every worker-targeted dialog
 * needs — submit lifecycle, worker/dir selection, git-mode intent, and
 * the git-path probe. Each concern is returned as a sibling so callers
 * read `worker.workerId()` / `gitMode.currentIntent()` / `pathInfo.info()`
 * without spreading sub-hook fields into one ambiguous bag.
 *
 * Tree state (`createDirectoryTreeState`), provider selection
 * (`useAgentProviderSelection`) and shell selection (`useAvailableShells`)
 * stay separate because not every dialog uses them.
 */
export function useWorkerDialog(options: UseWorkerDialogOptions = {}) {
  const submit = useDialogSubmit(options.submit)
  const worker = createWorkerDialogContext({
    ...options.worker,
    onError: submit.setError,
  })
  const gitMode = useGitModeState(options.gitMode?.initialIntent)
  const pathInfo = useGitPathInfo(worker.workerId, worker.workingDir, options.pathInfo)
  return { submit, worker, gitMode, pathInfo }
}

export type WorkerDialog = ReturnType<typeof useWorkerDialog>
