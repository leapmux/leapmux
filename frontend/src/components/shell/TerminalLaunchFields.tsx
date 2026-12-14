import type { Component } from 'solid-js'
import type { TabParentOptions } from './TabParentPicker'
import type { LaunchBinding, LaunchEligibilityCheck } from './useLauncher'
import type { TerminalCreationSubmission } from './useTabCreation'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import Layers from 'lucide-solid/icons/layers'
import { createEffect, createMemo, createUniqueId, on, Show, untrack } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { BlockedReasonNotice } from '~/components/shell/BlockedReasonNotice'
import { isTerminalCreateDisabled } from '~/components/shell/dialogValidation'
import { WorkerGitOptionsSection } from '~/components/shell/GitOptionsLoader'
import { LauncherContextBar } from '~/components/shell/LauncherContextBar'
import { ShellSelector } from '~/components/shell/ShellSelector'
import * as css from '~/components/shell/TabLauncher.css'
import { TitleInput } from '~/components/shell/TitleInput'
import { WorkerLaunchPanel } from '~/components/shell/WorkerLaunchPanel'
import { WorkerSelector } from '~/components/shell/WorkerSelector'
import { useAvailableShells } from '~/hooks/useAvailableShells'
import { GitMode } from '~/hooks/useGitModeState'
import { formatErrorMessage } from '~/lib/errors'
import { isShellCommandIncomplete } from '~/lib/shellCommand'
import { randomTerminalTitle } from '~/lib/tabTitles'
import { DEFAULT_TERMINAL_COLS, DEFAULT_TERMINAL_ROWS } from '~/lib/terminal'
import { LaunchDirectories } from './LaunchDirectories'
import { findFolderCancelButton, formatTerminalCommandHint, hasOpenNonTooltipPopover, useActionRef } from './launcherHelpers'
import { formatOptionsHint, LaunchOptionsPanel, LaunchOptionsToggle } from './LaunchOptionsDisclosure'
import { TabParentPicker } from './TabParentPicker'
import { TerminalCommandInput } from './TerminalCommandInput'
import { useWorkerLaunchFieldState } from './useWorkerLaunchFieldState'

export interface TerminalLaunchFieldsProps {
  launch: LaunchBinding<'terminal'>
  parentOptions?: TabParentOptions | undefined
  suppressAutoFocus?: (() => boolean) | undefined
  submitRef?: ((submit: (() => void) | undefined) => void) | undefined
  submitBackgroundRef?: ((submit: (() => void) | undefined) => void) | undefined
  refreshRef?: ((refresh: (() => Promise<void>) | undefined) => void) | undefined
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
  onCreate: (input: TerminalCreationSubmission, validate: LaunchEligibilityCheck, options?: { background?: boolean, stickyGitKey?: string }) => Promise<boolean>
  repoGitStore: ReturnType<typeof createRepoGitStore>
}

export const TerminalLaunchFields: Component<TerminalLaunchFieldsProps> = (props) => {
  const launch = untrack(() => props.launch)
  const { form, edit } = launch
  const fieldState = useWorkerLaunchFieldState({
    launch: () => props.launch,
    parentOptions: () => props.parentOptions,
    blockedReason: () => props.blockedReason,
    repoGitStore: () => props.repoGitStore,
    submitFallback: 'Failed to create terminal',
    randomTitle: randomTerminalTitle,
    submitRef: () => props.submitRef,
    submitBackgroundRef: () => props.submitBackgroundRef,
  })
  const {
    parentDraft,
    submitting,
    pending,
    error,
    setError,
    gitMode,
    pathInfo,
    worker,
    tree,
    title,
    canBackgroundLaunch,
    createMore,
    setCreateMore,
    branchResetNonce,
    blockedReason,
    baseOptionsOverrides,
    bindSubmit,
    refreshCommon,
    refreshGitOptionsRef,
  } = fieldState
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
  useActionRef(() => props.refreshRef, async () => {
    await Promise.allSettled([
      refreshCommon(),
      shellState.refresh(),
    ])
  })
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
    shellState.setShell(null)
    const fallback = defaultShell || shells[0] || ''
    if (fallback && form.shell !== fallback)
      edit({ shell: fallback }, false)
  }))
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
  const hasInitialCommand = () => form.initialCommand.trim() !== ''
  const commandIncomplete = () => isShellCommandIncomplete(form.initialCommand, shell())
  const commandHint = createMemo(() => formatTerminalCommandHint({
    hasCommand: hasInitialCommand(),
    incomplete: commandIncomplete(),
  }))

  let commandInputRef: HTMLTextAreaElement | undefined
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
      const scope = commandInputRef?.closest('[data-testid="tab-launcher"], [data-testid="worker-launch-panel"]')
      const target = readyToLaunch
        ? commandInputRef
        : scope?.querySelector<HTMLElement>('[data-testid="worker-select-menu-trigger"]:not(:disabled)') ?? undefined
      if (!target?.isConnected || (target instanceof HTMLButtonElement && target.disabled) || (target instanceof HTMLTextAreaElement && target.disabled))
        return
      const active = document.activeElement
      const insideScope = Boolean(scope && active && scope.contains(active))
      const fromModePill = active instanceof HTMLElement && active.getAttribute('role') === 'radio'
      if (insideScope && active !== target && !fromModePill)
        return
      target.focus()
    })
  })

  const optionsPanelId = createUniqueId()
  const optionsHasError = () => Boolean(parentDraft.issue() || title.error())
  const optionsHint = createMemo(() => formatOptionsHint([
    props.parentOptions && 'parent',
    'title',
  ]))
  const optionsOverrides = baseOptionsOverrides

  const { handleSubmit } = bindSubmit({
    submitDisabled,
    submit: async (_background, createOpts) => {
      const requestedShell = shell()
      const initialCommand = form.initialCommand.trim()
      const validateLocation = worker.captureValidation()
      return props.onCreate({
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
          ...(initialCommand
            ? { initialCommand }
            : {}),
          title: title.cleaned(),
          gitSetup: gitMode.toGitSetup(),
        },
        onError: error => setError(formatErrorMessage(error, 'Failed to create terminal')),
      }, () => untrack(() => validateLocation() ?? parentDraft.issue() ?? blockedReason() ?? (
        formInvalid() || requestedShell !== shell()
          ? 'Review the Terminal options before opening the tab.'
          : undefined
      )), createOpts)
    },
    onBackgroundStarted: () => {
      edit({ initialCommand: '' }, false)
      queueMicrotask(() => commandInputRef?.focus())
    },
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
      || e.keyCode === 229
    ) {
      return
    }
    if (hasOpenNonTooltipPopover() || findFolderCancelButton(document.body))
      return
    const target = e.target
    if (target instanceof HTMLElement) {
      if (target.closest('input, textarea:not([data-testid="terminal-initial-command"]), select, summary, a, [contenteditable="true"], button:not([data-testid="launch-terminal"])'))
        return
      if (target.closest('[data-testid="terminal-initial-command"]')) {
        // An unclosed quote or trailing line continuation leaves the command
        // incomplete, so bare Enter inserts a newline instead of submitting.
        if (commandIncomplete())
          return
        e.preventDefault()
      }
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
            <span class={css.terminalCommandHint} data-testid="terminal-send-hint">
              {commandHint()}
            </span>
            <Show when={canBackgroundLaunch()}>
              <Tooltip text="Launch in background and keep this draft open">
                <button
                  type="button"
                  class={`outline ${css.createMoreToggle}`}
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
              type="submit"
              disabled={submitDisabled()}
              data-testid="launch-terminal"
            >
              {hasInitialCommand()
                ? 'Run in terminal'
                : 'Open terminal'}
            </button>
          </>
        )}
        afterFooter={(
          <LaunchOptionsPanel open={form.optionsOpen} id={optionsPanelId}>
            <Show when={props.parentOptions}><TabParentPicker draft={parentDraft} disabled={submitting.loading()} /></Show>
            <TitleInput state={title} />
          </LaunchOptionsPanel>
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
              branchResetNonce={branchResetNonce}
              refreshRef={refreshGitOptionsRef}
              {...(props.onPickerClose
                ? { onClose: props.onPickerClose }
                : {})}
            />
          </Show>
          <LaunchOptionsToggle
            open={form.optionsOpen}
            onOpenChange={open => edit({ optionsOpen: open }, false)}
            hasError={optionsHasError()}
            overrides={optionsOverrides()}
            defaultHint={optionsHint()}
            controlsId={optionsPanelId}
          />
        </LauncherContextBar>
        <TerminalCommandInput
          value={form.initialCommand}
          shell={shell()}
          disabled={submitting.loading()}
          onInput={value => edit({ initialCommand: value })}
          inputRef={(el) => { commandInputRef = el }}
        />
      </WorkerLaunchPanel>
    </div>
  )
}
