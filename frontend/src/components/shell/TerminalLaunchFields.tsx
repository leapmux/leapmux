import type { Component } from 'solid-js'
import type { TabParentOptions } from './TabParentPicker'
import type { LaunchBinding, LaunchEligibilityCheck } from './useLauncher'
import type { TerminalCreationSubmission } from './useTabCreation'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import Layers from 'lucide-solid/icons/layers'
import { createEffect, createMemo, createSignal, on, onCleanup, Show, untrack } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { LabeledField } from '~/components/common/LabeledField'
import { Tooltip } from '~/components/common/Tooltip'
import { BlockedReasonNotice } from '~/components/shell/BlockedReasonNotice'
import { isTerminalCreateDisabled } from '~/components/shell/dialogValidation'
import { WorkerGitOptionsSection } from '~/components/shell/GitOptionsLoader'
import * as footerCss from '~/components/shell/LauncherComposerFooter.css'
import { LauncherContextBar } from '~/components/shell/LauncherContextBar'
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
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { LaunchDirectories, useLaunchLocation } from './LaunchDirectories'
import { formatOptionsHint, LaunchOptionsDisclosure } from './LaunchOptionsDisclosure'
import { TabParentPicker, useLaunchParentDraft } from './TabParentPicker'

export interface TerminalLaunchFieldsProps {
  launch: LaunchBinding
  parentOptions?: TabParentOptions | undefined
  suppressAutoFocus?: (() => boolean) | undefined
  submitBackgroundRef?: ((submit: (() => void) | undefined) => void) | undefined
  onPickerClose?: (() => void) | undefined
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
  onCreate: (input: TerminalCreationSubmission, validate: LaunchEligibilityCheck, options?: { background?: boolean }) => Promise<boolean>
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
  const { submit: { submitting, pending, error, setError, run, formHandler }, gitMode, pathInfo } = dialog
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
  const boundShellState = {
    ...shellState,
    setShell: (choice: string | null) => {
      shellState.setShell(choice)
      const next = choice ?? shellState.defaultShell()
      if (next)
        edit({ shell: next }, true)
    },
  }
  createEffect(on([shellState.shells, shellState.defaultShell], ([shells, defaultShell]) => {
    if (defaultShell && !launch.draft.origin.shell && form.initialShell !== defaultShell)
      edit({ initialShell: defaultShell }, false)
    if (shells.length === 0)
      return
    if (form.shell && shells.includes(form.shell)) {
      if (untrack(shell) !== form.shell)
        shellState.setShell(form.shell)
      return
    }
    const fallback = defaultShell || shells[0] || ''
    if (fallback && form.shell !== fallback)
      edit({ shell: fallback }, false)
  }))
  const title = createTitleState(randomTerminalTitle, form.generatedTitle !== undefined
    ? { value: form.title, generated: form.generatedTitle }
    : undefined)
  createEffect(on(title.value, (value, before) => edit({
    title: value,
    generatedTitle: title.isPristine(),
  }, before !== undefined && !title.isPristine())))

  const canBackgroundLaunch = () => Boolean(launch.draft.workspaceId && !launch.draft.origin.forkId)
  const [createMore, setCreateMore] = createSignal(false)
  const [branchResetNonce, setBranchResetNonce] = createSignal(0)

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

  const submitDisabled = () => pending() || submitting.loading() || formInvalid()

  let launchBtnRef: HTMLButtonElement | undefined
  let didAutoFocus = false
  createEffect(() => {
    if (didAutoFocus || props.suppressAutoFocus?.())
      return
    if (!worker.workersLoaded() || worker.workers().length === 0 || shellState.loading())
      return
    const readyToLaunch = !submitDisabled()
    const needsFolder = !worker.workingDir().trim()
    if (!readyToLaunch && !needsFolder)
      return
    didAutoFocus = true
    queueMicrotask(() => {
      const scope = launchBtnRef?.closest('[data-testid="tab-launcher"], [data-testid="worker-launch-panel"]')
      const target = readyToLaunch
        ? launchBtnRef
        : scope?.querySelector<HTMLElement>('[data-testid="worker-select-menu-trigger"]:not(:disabled)') ?? undefined
      if (!target?.isConnected || (target instanceof HTMLButtonElement && target.disabled))
        return
      const active = document.activeElement
      const insideScope = Boolean(scope && active && scope.contains(active))
      const fromModePill = active instanceof HTMLElement && active.getAttribute('role') === 'radio'
      if (insideScope && active !== target && !fromModePill)
        return
      target.focus()
    })
  })

  const optionsHasError = () => Boolean(parentDraft.issue() || title.error())
  const optionsHint = createMemo(() => formatOptionsHint([
    props.parentOptions && 'parent',
    'title',
    'start dir',
  ]))
  const optionsOverrides = createMemo(() => {
    const items: string[] = []
    if (props.parentOptions && parentDraft.placement() === 'child') {
      const parent = parentDraft.parent()
      items.push(parent
        ? `Child of ${tabDisplayLabel(parent)}`
        : 'Child tab')
    }
    if (!title.isPristine() && title.cleaned())
      items.push(`Title: ${title.cleaned()}`)
    const startDir = form.shellStartDir.trim()
    if (startDir)
      items.push(`Start in: ${startDir}`)
    return items
  })

  const submitTerminal = async (backgroundOverride?: boolean) => {
    const requestedShell = shell()
    const validateLocation = worker.captureValidation()
    const background = Boolean((backgroundOverride ?? createMore()) && canBackgroundLaunch())
    const started = await props.onCreate({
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
    )), background
      ? { background: true }
      : undefined)
    if (background && started) {
      title.regenerate()
      setBranchResetNonce(n => n + 1)
      queueMicrotask(() => launchBtnRef?.focus())
    }
  }

  const handleSubmit = async (e: Event) => {
    e.preventDefault()
    if (submitDisabled())
      return
    if (createMore() && canBackgroundLaunch()) {
      setError(null)
      try {
        await submitTerminal(true)
      }
      catch (err) {
        setError(formatErrorMessage(err, 'Failed to create terminal'))
      }
      return
    }
    await formHandler(submitDisabled, () => submitTerminal(false))(e)
  }

  createEffect(() => {
    const register = props.submitBackgroundRef
    if (!register)
      return
    register(() => {
      if (submitDisabled())
        return
      if (canBackgroundLaunch()) {
        setError(null)
        void submitTerminal(true).catch(err => setError(formatErrorMessage(err, 'Failed to create terminal')))
        return
      }
      void run(() => submitTerminal(false))
    })
    onCleanup(() => register(undefined))
  })

  const handleKeyDown = (e: KeyboardEvent) => {
    if (
      e.key !== 'Enter'
      || e.metaKey
      || e.ctrlKey
      || e.altKey
      || e.shiftKey
      || e.defaultPrevented
      || e.isComposing
    ) {
      return
    }
    if (document.querySelector('[popover]:popover-open:not([role="tooltip"])') || document.querySelector('[data-cancel-folder-selection]'))
      return
    const target = e.target
    if (target instanceof HTMLElement) {
      if (target.closest('input, textarea, select, summary, a, [contenteditable="true"], button:not([data-testid="launch-terminal"])'))
        return
    }
    if (!submitDisabled()) {
      e.preventDefault()
      void handleSubmit(e)
    }
  }

  return (
    <div style={{ display: 'contents' }} onKeyDown={handleKeyDown}>
      <WorkerLaunchPanel
        title="New terminal"
        worker={worker}
        submitting={submitting.loading()}
        error={error()}
        onSubmit={handleSubmit}
        setupNotice={<BlockedReasonNotice reason={blockedReason()} />}
        footer={(
          <>
            <Show when={canBackgroundLaunch()}>
              <Tooltip text="Launch in background and keep this draft open">
                <button
                  type="button"
                  class={footerCss.createMoreBtn}
                  data-testid="launcher-create-more"
                  aria-pressed={createMore()
                    ? 'true'
                    : 'false'}
                  aria-label="Create more"
                  onClick={() => setCreateMore(v => !v)}
                >
                  <Icon icon={Layers} size="xs" />
                  <span>Create more</span>
                </button>
              </Tooltip>
            </Show>
            <button
              ref={(el) => { launchBtnRef = el }}
              type="submit"
              disabled={submitDisabled()}
              data-testid="launch-terminal"
            >
              Open terminal
            </button>
          </>
        )}
      >
        <BlockedReasonNotice reason={blockedReason()} />
        <LauncherContextBar>
          <WorkerSelector
            state={worker}
            variant="chip"
            {...(props.onPickerClose
              ? { onClose: props.onPickerClose }
              : {})}
          />
          <ShellSelector
            state={boundShellState}
            variant="chip"
            {...(props.onPickerClose
              ? { onClose: props.onPickerClose }
              : {})}
          />
          <LaunchDirectories
            binding={props.launch}
            location={worker}
            tree={tree}
            repoGitStore={props.repoGitStore}
            layout="chip"
            {...(props.onPickerClose
              ? { onClose: props.onPickerClose }
              : {})}
          />
          <Show when={worker.workingDir()}>
            <WorkerGitOptionsSection
              worker={worker}
              pathInfo={pathInfo}
              gitMode={gitMode}
              tree={tree}
              variant="chip"
              branchResetNonce={branchResetNonce}
              {...(props.onPickerClose
                ? { onClose: props.onPickerClose }
                : {})}
            />
          </Show>
          <LaunchOptionsDisclosure
            variant="chip"
            open={form.optionsOpen}
            onOpenChange={open => edit({ optionsOpen: open }, false)}
            hasError={optionsHasError()}
            overrides={optionsOverrides()}
            defaultHint={optionsHint()}
          >
            <Show when={props.parentOptions}><TabParentPicker draft={parentDraft} disabled={submitting.loading()} /></Show>
            <TitleInput state={title} />
            <LabeledField label="Start shell in">
              <input type="text" aria-label="Start shell in" value={form.shellStartDir} onInput={event => edit({ shellStartDir: event.currentTarget.value })} />
            </LabeledField>
          </LaunchOptionsDisclosure>
        </LauncherContextBar>
      </WorkerLaunchPanel>
    </div>
  )
}
