import type { Component } from 'solid-js'
import type { TabParentOptions } from './TabParentPicker'
import type { LaunchBinding, LaunchEligibilityCheck } from './useLauncher'
import type { TerminalCreationSubmission } from './useTabCreation'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import { createEffect, createMemo, on, Show, untrack } from 'solid-js'
import { LabeledField } from '~/components/common/LabeledField'
import { BlockedReasonNotice } from '~/components/shell/BlockedReasonNotice'
import { isTerminalCreateDisabled } from '~/components/shell/dialogValidation'
import { WorkerGitOptionsSection } from '~/components/shell/GitOptionsLoader'
import { ShellSelector } from '~/components/shell/ShellSelector'
import { TitleInput } from '~/components/shell/TitleInput'
import { WorkerLaunchPanel } from '~/components/shell/WorkerLaunchPanel'
import { WorkerSelector } from '~/components/shell/WorkerSelector'
import { createDirectoryTreeState } from '~/hooks/createDirectoryTreeState'
import { createTitleState } from '~/hooks/createTitleState'
import { useAvailableShells } from '~/hooks/useAvailableShells'
import { GitMode } from '~/hooks/useGitModeState'
import { useWorkerDialog } from '~/hooks/useWorkerDialog'
import { formatErrorMessage } from '~/lib/errors'
import { randomTerminalTitle } from '~/lib/tabTitles'
import { DEFAULT_TERMINAL_COLS, DEFAULT_TERMINAL_ROWS } from '~/lib/terminal'
import { LaunchDirectories, useLaunchLocation } from './LaunchDirectories'
import * as css from './TabLauncher.css'
import { TabParentPicker, useLaunchParentDraft } from './TabParentPicker'

export interface TerminalLaunchFieldsProps {
  launch: LaunchBinding
  parentOptions?: TabParentOptions | undefined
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
  onCreate: (input: TerminalCreationSubmission, validate: LaunchEligibilityCheck) => Promise<boolean>
  onClose: () => void
  repoGitStore: ReturnType<typeof createRepoGitStore>
}

export const TerminalLaunchFields: Component<TerminalLaunchFieldsProps> = (props) => {
  const launch = untrack(() => props.launch)
  const { form, edit } = launch
  const parentDraft = useLaunchParentDraft(launch, () => props.parentOptions)
  const dialog = useWorkerDialog({
    submit: { fallback: 'Failed to create terminal' },
    worker: {
      get exact() { return form.directoryChoice !== 'suggested' || !!launch.draft.origin.exact || form.edited },
      preselectedWorkerId: form.workerId,
      defaultWorkingDir: form.workingDir,
    },
    ...(form.git
      ? {
          gitMode: { initialIntent: form.git },
        }
      : {}),
    pathInfo: {
      remapWorktreeRoot: true,
      canRemapWorktreeRoot: () => form.directoryChoice === 'suggested',
    },
  })
  const { submit: { submitting, error, setError, formHandler }, gitMode, pathInfo } = dialog
  const worker = useLaunchLocation(launch, dialog)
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
  createEffect(on(shellState.shells, (shells) => {
    if (shells.includes(form.shell))
      shellState.setShell(form.shell)
  }))
  createEffect(on(shell, (choice) => {
    if (choice)
      edit({ shell: choice }, false)
  }))
  const title = createTitleState(randomTerminalTitle, form.generatedTitle !== undefined
    ? { value: form.title, generated: form.generatedTitle }
    : undefined)
  createEffect(on(title.value, (value, before) => edit({
    title: value,
    generatedTitle: title.isPristine(),
  }, before !== undefined)))

  // One memo, two readers (submit gate + notice): `blockedReason` walks
  // the layout tree, and the submit computation re-runs on every field
  // keystroke — the memo keeps those walks to one per actual change.
  const blockedReason = createMemo(() => props.blockedReason?.())

  const formInvalid = () => {
    if (parentDraft.issue())
      return true
    // Hoisted so the spreads narrow; the state takes no explicit undefined.
    const reason = blockedReason()
    const intent = gitMode.currentIntent()
    return isTerminalCreateDisabled({
      submitting: !worker.isWorkerOnline(),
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

  const submitDisabled = () => submitting.loading() || formInvalid()

  const handleSubmit = formHandler(submitDisabled, async () => {
    const requestedShell = shell()
    const validateLocation = worker.captureValidation()
    await props.onCreate({
      parentTabId: parentDraft.parentTabId(),
      onParentInvalid: parentDraft.invalidate,
      workerId: worker.workerId(),
      seedGitFromActiveTab: gitMode.gitMode() === GitMode.Current,
      request: {
        cols: DEFAULT_TERMINAL_COLS,
        rows: DEFAULT_TERMINAL_ROWS,
        workingDir: worker.workingDir(),
        ...(form.checkoutPinId
          ? { checkoutPinId: form.checkoutPinId }
          : {}),
        shell: requestedShell,
        shellStartDir: form.shellStartDir,
        title: title.cleaned(),
        gitSetup: gitMode.toGitSetup(),
      },
      onError: error => setError(formatErrorMessage(error, 'Failed to create terminal')),
    }, () => untrack(() => validateLocation() ?? parentDraft.issue() ?? blockedReason() ?? (
      formInvalid() || requestedShell !== shell()
        ? 'Review the Terminal options before opening the tab.'
        : undefined
    )))
  })

  return (
    <WorkerLaunchPanel
      title="New terminal"
      worker={worker}
      submitting={submitting.loading()}
      error={error()}
      onSubmit={handleSubmit}
      setupNotice={<BlockedReasonNotice reason={blockedReason()} />}
      footer={(
        <>
          <button type="button" class="outline" onClick={() => props.onClose()}>Cancel</button>
          <button type="submit" disabled={submitDisabled()} data-testid="launch-terminal">Open terminal</button>
        </>
      )}
    >
      <div class={css.choices}>
        <WorkerSelector state={worker} />
        <ShellSelector state={shellState} />
      </div>
      <BlockedReasonNotice reason={blockedReason()} />
      <LaunchDirectories binding={props.launch} location={worker} tree={tree} repoGitStore={props.repoGitStore} />
      <details class={css.disclosure} open={form.optionsOpen} onToggle={event => edit({ optionsOpen: event.currentTarget.open }, false)}>
        <summary>Options</summary>
        <div class={css.disclosureBody}>
          <Show when={props.parentOptions}><TabParentPicker draft={parentDraft} disabled={submitting.loading()} /></Show>
          <TitleInput state={title} />
          <LabeledField label="Start shell in">
            <input type="text" aria-label="Start shell in" value={form.shellStartDir} onInput={event => edit({ shellStartDir: event.currentTarget.value })} />
          </LabeledField>
        </div>
      </details>
      <Show when={!form.scratch && worker.workingDir()}>
        <WorkerGitOptionsSection worker={worker} pathInfo={pathInfo} gitMode={gitMode} tree={tree} />
      </Show>
    </WorkerLaunchPanel>
  )
}
