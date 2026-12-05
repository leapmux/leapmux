import type { Component } from 'solid-js'
import type { TabParentOptions } from './TabParentPicker'
import type { TerminalCreationSubmission } from './useTabCreation'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import { createMemo, Show } from 'solid-js'
import { DialogColumns, DialogTopRow, DialogTopSection } from '~/components/common/Dialog'
import { BlockedReasonNotice } from '~/components/shell/BlockedReasonNotice'
import { isTerminalCreateDisabled } from '~/components/shell/dialogValidation'
import { DirectorySelector } from '~/components/shell/DirectorySelector'
import { GitOptions } from '~/components/shell/GitOptions'
import { GitOptionsLoader } from '~/components/shell/GitOptionsLoader'
import { ShellSelector } from '~/components/shell/ShellSelector'
import { TitleInput } from '~/components/shell/TitleInput'
import { WorkerCreationDialogShell } from '~/components/shell/WorkerCreationDialogShell'
import { DialogFormFooter } from '~/components/shell/WorkerDialogShell'
import { WorkerSelector } from '~/components/shell/WorkerSelector'
import { createDirectoryTreeState } from '~/hooks/createDirectoryTreeState'
import { createTitleState } from '~/hooks/createTitleState'
import { useAvailableShells } from '~/hooks/useAvailableShells'
import { GitMode } from '~/hooks/useGitModeState'
import { useWorkerDialog } from '~/hooks/useWorkerDialog'
import { formatErrorMessage } from '~/lib/errors'
import { randomTerminalTitle } from '~/lib/tabTitles'
import { DEFAULT_TERMINAL_COLS, DEFAULT_TERMINAL_ROWS } from '~/lib/terminal'
import { createTabParentDraft, TabParentPicker } from './TabParentPicker'

interface NewTerminalDialogProps {
  parentOptions?: TabParentOptions | undefined
  defaultWorkerId?: string
  defaultWorkingDir?: string
  /**
   * A returned reason disables submit and appears in the dialog. It reports
   * destination readiness before a Worker creation request, including an absent
   * workspace or a tree that has not arrived.
   */
  blockedReason?: () => string | undefined
  /**
   * `seedGitFromActiveTab` says whether the caller may copy the active tab's
   * branch onto the new tab until the worker's first status arrives.
   *
   * Only the plain "use this directory" mode may. Every other mode redirects
   * the terminal into a worktree or onto another branch, where the active tab's
   * branch is the wrong answer for the directory it lands in.
   */
  onCreate: (input: TerminalCreationSubmission) => Promise<boolean>
  onClose: () => void
  repoGitStore: ReturnType<typeof createRepoGitStore>
}

export const NewTerminalDialog: Component<NewTerminalDialogProps> = (props) => {
  const parentDraft = createTabParentDraft(() => props.parentOptions)
  const { submit: { submitting, error, setError, formHandler }, worker, gitMode, pathInfo } = useWorkerDialog({
    submit: { fallback: 'Failed to create terminal' },
    worker: {
      ...(props.defaultWorkerId !== undefined
        ? { preselectedWorkerId: props.defaultWorkerId }
        : {}),
      ...(props.defaultWorkingDir !== undefined
        ? { defaultWorkingDir: props.defaultWorkingDir }
        : {}),
    },
    pathInfo: { remapWorktreeRoot: true },
  })
  const tree = createDirectoryTreeState()
  const shellState = useAvailableShells(
    () => worker.workerId(),
    () => true,
    (err: unknown) => setError(formatErrorMessage(err, 'Failed to load shells')),
    // A later load withdraws the report the failed one wrote. Without this the
    // Refresh-shells button repopulates the menu and arms Create while the
    // banner still reads "Failed to load shells", which is the one state that
    // button exists to leave.
    () => setError(''),
  )
  const { shell } = shellState
  const title = createTitleState(randomTerminalTitle)

  // One memo, two readers (submit gate + notice): `blockedReason` walks
  // the layout tree, and the submit computation re-runs on every field
  // keystroke — the memo keeps those walks to one per actual change.
  const blockedReason = createMemo(() => props.blockedReason?.())

  const submitDisabled = () => {
    if (parentDraft.issue())
      return true
    // Hoisted so the spreads narrow; the state takes no explicit undefined.
    const reason = blockedReason()
    const intent = gitMode.currentIntent()
    return isTerminalCreateDisabled({
      submitting: submitting.loading(),
      ...(reason !== undefined
        ? { blockedReason: reason }
        : {}),
      workerId: worker.workerId(),
      workingDir: worker.workingDir(),
      shell: shell(),
      titleError: title.error(),
      ...(intent !== undefined
        ? { git: intent }
        : {}),
    })
  }

  const handleSubmit = formHandler(submitDisabled, async () => {
    await props.onCreate({
      parentTabId: parentDraft.parentTabId(),
      onParentInvalid: parentDraft.invalidate,
      workerId: worker.workerId(),
      seedGitFromActiveTab: gitMode.gitMode() === GitMode.Current,
      request: {
        cols: DEFAULT_TERMINAL_COLS,
        rows: DEFAULT_TERMINAL_ROWS,
        workingDir: worker.workingDir(),
        shell: shell(),
        title: title.cleaned(),
        gitSetup: gitMode.toGitSetup(),
      },
      onError: error => setError(formatErrorMessage(error, 'Failed to create terminal')),
    })
  })

  return (
    <WorkerCreationDialogShell
      title="New terminal"
      worker={worker}
      submitting={submitting.loading()}
      error={error()}
      onSubmit={handleSubmit}
      onClose={() => props.onClose()}
      setupNotice={<BlockedReasonNotice reason={blockedReason()} />}
      footer={(
        <DialogFormFooter
          submitting={submitting.loading()}
          submitDisabled={submitDisabled()}
          submitLabel="Create"
          submittingLabel="Creating..."
          onClose={() => props.onClose()}
        />
      )}
    >
      <Show when={props.parentOptions}>
        <TabParentPicker draft={parentDraft} disabled={submitting.loading()} />
      </Show>
      <DialogTopSection>
        <DialogTopRow>
          <WorkerSelector state={worker} />
          <ShellSelector state={shellState} />
        </DialogTopRow>
        <TitleInput state={title} />
      </DialogTopSection>
      <BlockedReasonNotice reason={blockedReason()} />
      <DialogColumns
        twoColumn={Boolean(worker.workerId()) && (pathInfo.loading() || pathInfo.showGitOptions())}
        left={<DirectorySelector state={worker} tree={tree} repoGitStore={props.repoGitStore} />}
        right={(
          <Show when={worker.workerId()}>
            <GitOptionsLoader gitInfo={pathInfo}>
              {() => (
                <GitOptions
                  workerId={worker.workerId()}
                  selectedPath={worker.workingDir()}
                  homeDir={worker.getHomeDir()}
                  gitInfo={pathInfo}
                  gitMode={gitMode.gitMode}
                  refreshKey={tree.treeKey()}
                  onGitModeChange={gitMode.handleGitModeChange}
                />
              )}
            </GitOptionsLoader>
          </Show>
        )}
      />
    </WorkerCreationDialogShell>
  )
}
