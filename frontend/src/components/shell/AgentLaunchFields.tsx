import type { Accessor, Component, JSX } from 'solid-js'
import type { AdditionalDirectoryCapability } from './LaunchDirectories'
import type { TabParentOptions } from './TabParentPicker'
import type { LaunchBinding, LaunchEligibilityCheck } from './useLauncher'
import type { AgentCreationSubmission } from './useTabCreation'
import type { AgentProvider, AvailableOptionGroup, PermissionPreset } from '~/generated/proto/leapmux/v1/agent_pb'
import type { SendChord } from '~/lib/editor/keyboardPlugins'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import { createEffect, createMemo, createUniqueId, on, onCleanup, Show, untrack } from 'solid-js'
import { AttachmentStrip } from '~/components/chat/AttachmentStrip'
import { MarkdownEditor } from '~/components/chat/markdownEditor/MarkdownEditor'
import { openAgentRequestOptions, providerFor } from '~/components/chat/providers/registry'
import { resolveStartupOptionValues } from '~/components/chat/providers/startupOptions'
import { OPTION_ID_MODEL, optionGroup } from '~/components/chat/settingsGroups'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { AgentStartupOptions } from '~/components/shell/AgentStartupOptions'
import { BlockedReasonNotice } from '~/components/shell/BlockedReasonNotice'
import { isAgentCreateDisabled } from '~/components/shell/dialogValidation'
import { WorkerGitOptionsSection } from '~/components/shell/GitOptionsLoader'
import { LauncherComposerFooter } from '~/components/shell/LauncherComposerFooter'
import { LauncherContextBar } from '~/components/shell/LauncherContextBar'
import { ResumeSessionField } from '~/components/shell/ResumeSessionField'
import { TitleInput } from '~/components/shell/TitleInput'
import { WorkerLaunchPanel } from '~/components/shell/WorkerLaunchPanel'
import { WorkerSelector } from '~/components/shell/WorkerSelector'
import { UsageLauncherBadge } from '~/components/usage/UsageLauncherBadge'
import { usePreferences } from '~/context/PreferencesContext'
import { createSessionIdState } from '~/hooks/createSessionIdState'
import { useWorkerAgentProviderSelection } from '~/hooks/useAgentProviderSelection'
import { GitMode } from '~/hooks/useGitModeState'
import { formatErrorMessage } from '~/lib/errors'
import { formatShortcut } from '~/lib/shortcuts/display'
import { randomAgentTitle } from '~/lib/tabTitles'
import { hasOpenMenuPopover } from '~/lib/textInputBehavior'
import { projectOptionGroups } from '~/stores/tab.helpers'
import { canLaunchWithAdditionalDirs, LaunchDirectories } from './LaunchDirectories'
import { findFolderCancelButton, formatLauncherSendHint, PROMPT_MAX_HEIGHT_PX, PROMPT_MIN_HEIGHT_PX, useActionRef } from './launcherHelpers'
import { formatOptionsHint, LaunchOptionsPanel, LaunchOptionsToggle } from './LaunchOptionsDisclosure'
import * as css from './TabLauncher.css'
import { TabParentPicker } from './TabParentPicker'
import { useDraftAttachments } from './useDraftAttachments'
import { useWorkerLaunchFieldState } from './useWorkerLaunchFieldState'

function mergeOptionValues(
  initial: Readonly<Record<string, string>> | undefined,
  overrides: Readonly<Record<string, string>>,
): Record<string, string> {
  const merged: Record<string, string> = { ...initial }
  for (const [id, val] of Object.entries(overrides)) {
    if (val === '')
      delete merged[id]
    else
      merged[id] = val
  }
  return merged
}

function applyOptionOverride(
  baseGroups: AvailableOptionGroup[],
  currentOverrides: Readonly<Record<string, string>>,
  baselineInitial: Readonly<Record<string, string>> | undefined,
  groupId: string,
  value: string,
): Record<string, string> {
  const next: Record<string, string> = { ...currentOverrides }
  // Resolve non-fork baselines without overlaying currentOverrides[id] onto
  // currentValue: model reads directly from baseGroups, while model-dependent
  // sub-groups project only the active model override so their catalog
  // currentValue stays untouched.
  const baselineFor = (id: string): string | undefined => {
    if (baselineInitial !== undefined)
      return baselineInitial[id]
    if (id === OPTION_ID_MODEL)
      return optionGroup(baseGroups, OPTION_ID_MODEL)?.currentValue
    const activeModel = next[OPTION_ID_MODEL]
    const baselineGroups = activeModel
      ? projectOptionGroups(baseGroups, { [OPTION_ID_MODEL]: activeModel })
      : baseGroups
    return optionGroup(baselineGroups, id)?.currentValue
  }
  const writeGroup = (id: string, val: string) => {
    const baseline = baselineFor(id)
    if (!val) {
      if (baselineInitial?.[id])
        next[id] = ''
      else
        delete next[id]
      return
    }
    if (baseline !== undefined && val === baseline)
      delete next[id]
    else
      next[id] = val
  }

  const beforeGroups = projectOptionGroups(baseGroups, mergeOptionValues(baselineInitial, next))
  writeGroup(groupId, value)

  const chosenGroup = optionGroup(beforeGroups, groupId)
  const chosenOption = chosenGroup?.options.find(o => o.id === value)
  for (const effect of chosenOption?.clears ?? [])
    writeGroup(effect.groupId, effect.value)

  if (groupId === OPTION_ID_MODEL) {
    const mergedAfter = mergeOptionValues(baselineInitial, next)
    const afterGroups = projectOptionGroups(baseGroups, mergedAfter)
    const byId = new Map(afterGroups.map(g => [g.id, g]))
    for (const [id, val] of Object.entries(mergedAfter)) {
      if (id === OPTION_ID_MODEL)
        continue
      const group = byId.get(id)
      if (!group || !group.options.some(o => o.id === val)) {
        if (baselineInitial?.[id])
          next[id] = ''
        else
          delete next[id]
      }
    }
  }
  return next
}

export interface AgentLaunchFieldsProps {
  launch: LaunchBinding<'agent'>
  parentOptions?: TabParentOptions | undefined
  forkHeader?: JSX.Element
  editorDisabled?: boolean | undefined
  editorDisabledPlaceholder?: string | undefined
  suppressAutoFocus?: (() => boolean) | undefined
  focusPromptRef?: ((focus: (() => void) | undefined) => void) | undefined
  writePromptRef?: ((write: ((markdown: string) => void) | undefined) => void) | undefined
  submitRef?: ((submit: (() => void) | undefined) => void) | undefined
  submitBackgroundRef?: ((submit: (() => void) | undefined) => void) | undefined
  refreshRef?: ((refresh: (() => Promise<void>) | undefined) => void) | undefined
  onPickerClose?: (() => void) | undefined
  fixedWorkerId?: Accessor<string | undefined>
  defaultAgentProvider?: AgentProvider | undefined
  initialOptions?: Readonly<Record<string, string>> | undefined
  /**
   * When this returns a string, no tab can be placed right now (no
   * workspace, or its tree has not arrived): submit is disabled and the
   * string is shown as the reason before creation is submitted.
   */
  blockedReason?: () => string | undefined
  /**
   * `seedGitFromActiveTab` says whether the caller may copy the active tab's
   * branch onto the new tab while the worker's own status is on its way.
   *
   * Only the plain "use this directory" mode may. Every other mode redirects
   * the agent -- a new or existing worktree, or a different branch -- so the
   * active tab's branch would be the wrong answer for the directory the agent
   * actually lands in. The launch form supplies the selected mode.
   */
  onCreate: (input: AgentCreationSubmission, validate: LaunchEligibilityCheck, options?: { background?: boolean, stickyGitKey?: string }) => Promise<boolean>
  repoGitStore: ReturnType<typeof createRepoGitStore>
}

export const AgentLaunchFields: Component<AgentLaunchFieldsProps> = (props) => {
  const prefs = usePreferences()
  const enterSends = () => prefs.enterKeyMode() === 'enter-sends'
  const launch = untrack(() => props.launch)
  const { form, edit } = launch
  const fieldState = useWorkerLaunchFieldState({
    launch: () => props.launch,
    parentOptions: () => props.parentOptions,
    blockedReason: () => props.blockedReason,
    repoGitStore: () => props.repoGitStore,
    fixedWorkerId: () => props.fixedWorkerId?.(),
    submitFallback: 'Failed to create agent',
    randomTitle: randomAgentTitle,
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
    keepDraft,
    setKeepDraft,
    branchResetNonce,
    blockedReason,
    baseOptionsOverrides,
    bindSubmit,
    refreshCommon,
    refreshGitOptionsRef,
  } = fieldState

  const providerSelection = useWorkerAgentProviderSelection(worker.workerId)
  const { recordProviderUse, picker } = providerSelection
  const requestedProvider = () => props.defaultAgentProvider ?? form.provider
  const agentProvider = createMemo(() => requestedProvider() ?? providerSelection.agentProvider())
  providerSelection.setAgentProvider(form.lastProvider)
  createEffect(on(worker.workerId, () => providerSelection.setAgentProvider(form.lastProvider), { defer: true }))
  const noProviders = () => {
    const provider = agentProvider()
    return provider === undefined || !providerSelection.available().includes(provider)
  }
  const unavailableProvider = () => picker.availableProviders !== undefined && noProviders()
    ? requestedProvider()
    : undefined
  const additionalDirectoryCapability = (): AdditionalDirectoryCapability => {
    const support = providerSelection.providerRecord(agentProvider())
    if (!support)
      return picker.loading ? 'checking' : 'unknown'
    const supported = props.forkHeader && form.history
      ? support.supportsAdditionalDirsOnFork
      : form.resume
        ? support.supportsAdditionalDirsOnResume
        : support.supportsAdditionalDirs
    if (!supported)
      return 'unsupported'
    return support.checksAdditionalDirsAtStart ? 'startup' : 'supported'
  }
  const startupGroups = createMemo(() => {
    const provider = agentProvider()
    return provider === undefined
      ? []
      : providerFor(provider)?.configuration?.startupOptionGroups ?? []
  })
  const startupValues = () => ({
    ...Object.fromEntries(startupGroups().flatMap((group) => {
      const value = props.initialOptions?.[group.id]
      return value !== undefined && group.options.some(option => option.value === value)
        ? [
            [group.id, value],
          ]
        : []
    })),
    ...form.startupOptions,
  })
  const setStartupValue = (id: string, value: string) => {
    const group = startupGroups().find(g => g.id === id)
    const baseline = props.initialOptions?.[id] ?? group?.defaultValue
    const next = { ...form.startupOptions }
    if (baseline !== undefined && value === baseline)
      delete next[id]
    else
      next[id] = value
    edit({ startupOptions: next })
  }

  const catalog = createMemo(() => providerSelection.providerCatalog(agentProvider()))
  const rawOptionGroups = createMemo(() => catalog()?.optionGroups ?? [])
  const permissionPresets = createMemo(() => catalog()?.permissionPresets ?? [])
  const effectiveOptionValues = createMemo<Record<string, string>>(() =>
    mergeOptionValues(props.initialOptions, form.options),
  )
  const projectedOptionGroups = createMemo(() =>
    projectOptionGroups(rawOptionGroups(), effectiveOptionValues()),
  )

  const handleSelectProviderModel = (provider: AgentProvider, modelId: string | undefined) => {
    const switched = provider !== agentProvider()
    const targetBaseGroups = providerSelection.providerCatalog(provider)?.optionGroups ?? []
    const baselineInitial = switched ? undefined : props.initialOptions
    let nextOptions: Record<string, string> = switched
      ? {}
      : { ...form.options }
    if (modelId !== undefined)
      nextOptions = applyOptionOverride(targetBaseGroups, nextOptions, baselineInitial, OPTION_ID_MODEL, modelId)
    edit({
      provider,
      lastProvider: provider,
      ...(switched
        ? { resume: '', startupOptions: {} }
        : {}),
      options: nextOptions,
    })
  }

  const handleOptionChange = (groupId: string, value: string) => {
    edit({
      options: applyOptionOverride(rawOptionGroups(), form.options, props.initialOptions, groupId, value),
    })
  }

  const handleApplyPermissionPreset = (preset: PermissionPreset) => {
    let next: Record<string, string> = { ...form.options }
    for (const [id, val] of Object.entries(preset.options))
      next = applyOptionOverride(rawOptionGroups(), next, props.initialOptions, id, val)
    edit({ options: next })
  }

  const sessionId = createSessionIdState(agentProvider)
  sessionId.setValue(form.resume)
  createEffect(on(sessionId.value, resume => edit({ resume }), { defer: true }))
  createEffect(on(() => form.resume, value => sessionId.setValue(value), { defer: true }))
  // Resume handles, startup options, and pre-launch overrides belong to the selected provider.
  createEffect(on(agentProvider, (provider) => {
    if (provider === undefined)
      return
    const previous = form.lastProvider
    edit({
      lastProvider: provider,
      ...(previous !== undefined && previous !== provider
        ? { resume: '', options: {}, startupOptions: {} }
        : {}),
    }, false)
  }))
  const draftAttachments = useDraftAttachments({
    draftId: () => launch.draft.id,
    provider: agentProvider,
    prompt: () => form.prompt,
    metadata: () => form.attachments,
    onMetadataChange: (attachments, user) => edit({ attachments }, user),
  })

  const formInvalid = () => {
    if (parentDraft.issue())
      return true
    if (draftAttachments.incompatibleAttachments().length > 0 || draftAttachments.payloadError())
      return true
    // Hoisted so the spread narrows; the state takes no explicit undefined.
    const reason = blockedReason()
    return isAgentCreateDisabled({
      submitting: !worker.isWorkerOnline(),
      ...(reason !== undefined
        ? { blockedReason: reason }
        : {}),
      workerId: worker.workerId(),
      workingDir: worker.workingDir(),
      noProviders: noProviders(),
      scratch: launch.draft.scratch,
      invalidDirectories: (form.additionalDirs.length > 0 && !canLaunchWithAdditionalDirs(additionalDirectoryCapability())) || (!!props.fixedWorkerId?.() && launch.draft.scratch),
      sessionIdError: sessionId.error(),
      titleError: title.error(),
      git: gitMode.currentIntent(),
    })
  }

  const submitDisabled = () => pending() || submitting.loading() || formInvalid()

  const optionsHasError = () => Boolean(parentDraft.issue() || title.error() || sessionId.error())
  const optionsHint = createMemo(() => formatOptionsHint([
    props.parentOptions && 'parent',
    'title',
    startupGroups().length > 0 && 'startup',
    !props.forkHeader && !launch.draft.scratch && 'resume',
  ]))
  const optionsOverrides = createMemo(() => {
    const items = baseOptionsOverrides()
    const selected = startupValues()
    for (const group of startupGroups()) {
      const value = selected[group.id]
      if (value !== undefined && value !== group.defaultValue) {
        const optionLabel = group.options.find(option => option.value === value)?.label ?? value
        items.push(`${group.label}: ${optionLabel}`)
      }
    }
    if (!props.forkHeader && !launch.draft.scratch && sessionId.trimmed())
      items.push('Resuming session')
    return items
  })

  let composing = false
  let readPrompt: (() => string) | undefined
  let writePrompt: ((markdown: string) => void) | undefined
  let focusPrompt: (() => void) | undefined
  let refreshSessions: (() => Promise<void>) | undefined
  let refreshScratch: (() => Promise<void>) | undefined

  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  const refreshProvidersAndSelectedCatalog = async () => {
    await picker.onRefresh()
    if (disposed)
      return
    const provider = untrack(agentProvider)
    if (provider !== undefined && untrack(() => providerSelection.providerRecord(provider)?.supportsCatalogRefresh))
      await picker.onRefreshProviderCatalog(provider)
  }

  const refreshAll = async () => {
    const tasks: Promise<unknown>[] = [
      refreshCommon(),
      refreshProvidersAndSelectedCatalog(),
    ]
    if (refreshSessions)
      tasks.push(refreshSessions())
    if (refreshScratch)
      tasks.push(refreshScratch())
    await Promise.allSettled(tasks)
  }

  useActionRef(() => props.refreshRef, refreshAll)

  const syncPrompt = () => {
    if (!readPrompt || props.editorDisabled)
      return
    const text = readPrompt()
    if (text !== form.prompt)
      edit({ prompt: text })
  }

  const { triggerSubmit, handleSubmit } = bindSubmit({
    submitDisabled,
    canStickGitMode: () => !launch.draft.scratch && form.directoryChoice !== 'retained',
    submit: async (_background, createOpts) => {
      syncPrompt()
      const provider = agentProvider()
      // submitDisabled already guards on noProviders(), so reaching here
      // with provider===undefined would be a UI bug; throw explicitly so
      // an undefined value never silently rides the wire as proto enum 0.
      if (provider === undefined)
        throw new Error('No agent is available')
      const protoAttachments = draftAttachments.toProtoAttachments()
      const validateLocation = worker.captureValidation()
      return props.onCreate({
        parentTabId: parentDraft.parentTabId(),
        onParentInvalid: parentDraft.invalidate,
        workerId: worker.workerId(),
        seedGitFromActiveTab: gitMode.gitMode() === GitMode.Current,
        request: {
          agentProvider: provider,
          scratch: launch.draft.scratch,
          additionalDirs: [...form.additionalDirs],
          ...(form.prompt.trim()
            ? { initialMessage: form.prompt }
            : {}),
          ...(protoAttachments.length > 0
            ? { initialAttachments: protoAttachments }
            : {}),
          // The CLEANED title: the worker applies the same rule to whatever
          // arrives, so sending the raw text would show one title here and store
          // another until the next refresh replaced it. The default came from the
          // same pool the worker would have drawn from.
          title: title.cleaned(),
          // Whether the user kept that default. Only this side can answer it --
          // the pre-filled `Agent <Name>` is indistinguishable from a typed one on
          // the wire -- and the worker records it so plan-mode auto-rename
          // overwrites a suggestion and never a title somebody chose.
          titleAutoGenerated: title.isPristine(),
          workingDir: worker.workingDir(),
          ...(form.checkoutPinId
            ? { checkoutPinId: form.checkoutPinId }
            : {}),
          options: {
            ...openAgentRequestOptions(provider).options,
            ...mergeOptionValues(props.initialOptions, form.options),
            ...resolveStartupOptionValues(startupGroups(), startupValues()),
          },
          gitSetup: gitMode.toGitSetup(),
          ...(sessionId.trimmed()
            ? {
                sessionSource: {
                  case: 'resumeSessionId' as const,
                  value: sessionId.trimmed(),
                },
              }
            : {}),
        },
        onCommitted: () => recordProviderUse(provider),
        onError: error => setError(formatErrorMessage(error, 'Failed to create agent')),
      }, () => untrack(() => validateLocation() ?? parentDraft.issue() ?? blockedReason() ?? (
        formInvalid() || agentProvider() !== provider
          ? 'Review the Agent options before opening the tab.'
          : undefined
      )), createOpts)
    },
    onBackgroundStarted: () => {
      writePrompt?.('')
      draftAttachments.clear()
      queueMicrotask(() => focusPrompt?.())
    },
  })

  onCleanup(() => {
    composing = false
    syncPrompt()
    readPrompt = undefined
    writePrompt = undefined
    focusPrompt = undefined
    props.focusPromptRef?.(undefined)
    props.writePromptRef?.(undefined)
  })

  const handleEditorSend = (markdown: string, chord: SendChord) => {
    if (composing || findFolderCancelButton(document.body) || hasOpenMenuPopover())
      return false
    if (markdown !== form.prompt)
      edit({ prompt: markdown })
    const backgroundFromChord = chord === 'alternate' && prefs.enterKeyMode() === 'cmd-enter-sends'
    triggerSubmit(backgroundFromChord ? true : undefined)
    // Never let MarkdownEditor clear the prompt on foreground submit; failed
    // launches must leave the user's typed text intact.
    return false
  }

  const sendHint = () => formatShortcut(enterSends()
    ? 'Enter'
    : '$mod+Enter')
  const sendHintTooltip = () => formatLauncherSendHint(enterSends())

  const optionsPanelId = createUniqueId()
  const showSetupFallback = () => worker.workersLoaded() && worker.workers().length === 0

  return (
    <>
      {props.forkHeader}
      <WorkerLaunchPanel
        title={props.forkHeader ? 'Fork Agent' : 'New Agent'}
        worker={worker}
        submitting={submitting.loading()}
        error={error()}
        onSubmit={handleSubmit}
        setupNotice={<BlockedReasonNotice reason={blockedReason()} />}
      >
        <Show when={unavailableProvider()}>
          {provider => <p class={css.alertBanner} role="alert">{`${agentProviderLabel(provider())} is unavailable on this Worker.`}</p>}
        </Show>
        <BlockedReasonNotice reason={blockedReason()} />
        <LauncherContextBar>
          <Show when={!props.fixedWorkerId?.()}>
            <WorkerSelector
              state={worker}
              variant="chip"
              {...(props.onPickerClose
                ? { onClose: props.onPickerClose }
                : {})}
            />
          </Show>
          <LaunchDirectories
            binding={props.launch}
            location={worker}
            tree={tree}
            repoGitStore={props.repoGitStore}
            agent
            additionalDirectoryCapability={additionalDirectoryCapability()}
            retryProviderDiscovery={picker.onRefresh}
            refreshScratchRef={(fn) => { refreshScratch = fn }}
            {...(props.onPickerClose
              ? { onClose: props.onPickerClose }
              : {})}
          />
          <Show when={!launch.draft.scratch && form.directoryChoice !== 'retained' && worker.workingDir()}>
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
          <UsageLauncherBadge
            provider={agentProvider()}
            workerId={worker.workerId() || undefined}
            onlyWhenConstrained
            variant="chip"
          />
        </LauncherContextBar>
      </WorkerLaunchPanel>
      <div
        class={css.composerField}
        onCompositionStart={() => { composing = true }}
        onCompositionEnd={() => { composing = false }}
      >
        <AttachmentStrip
          attachments={draftAttachments.attachments}
          onRemove={draftAttachments.removeAttachment}
        />
        <Show when={draftAttachments.incompatibleAttachments().length > 0}>
          <div class={css.alertBanner} role="alert" data-testid="launcher-incompatible-attachments">
            <span>
              {`${draftAttachments.incompatibleAttachments().length === 1
                ? '1 attached file is'
                : `${draftAttachments.incompatibleAttachments().length} attached files are`} unsupported by ${agentProvider() !== undefined
                ? agentProviderLabel(agentProvider()!)
                : 'the selected agent'}.`}
            </span>
            <button
              type="button"
              class={`outline ${css.compactActionButton}`}
              onClick={draftAttachments.removeUnsupported}
            >
              Remove Unsupported
            </button>
          </div>
        </Show>
        <Show when={draftAttachments.payloadError()}>
          {message => <p class={css.alertBanner} role="alert" data-testid="launcher-attachment-payload-error">{message()}</p>}
        </Show>
        <MarkdownEditor
          surface="launcher"
          ariaLabel="Agent prompt"
          disabled={props.editorDisabled ?? false}
          {...(props.editorDisabledPlaceholder !== undefined
            ? { disabledPlaceholder: props.editorDisabledPlaceholder }
            : {})}
          {...(props.suppressAutoFocus !== undefined
            ? { suppressAutoFocus: props.suppressAutoFocus }
            : {})}
          initialMarkdown={untrack(() => form.prompt)}
          minHeight={PROMPT_MIN_HEIGHT_PX}
          maxHeight={PROMPT_MAX_HEIGHT_PX}
          placeholder="What would you like to do?"
          allowEmptySend={!submitDisabled()}
          attachments={{
            onPaste: files => void draftAttachments.addFiles(files, true),
            onDrop: dt => void draftAttachments.addDroppedDataTransfer(dt),
          }}
          onDocChange={(hasText) => {
            if (hasText !== (form.prompt.trim().length > 0))
              syncPrompt()
          }}
          onMarkdownChange={(markdown) => {
            // Match the editor's synchronous read and send. The delayed
            // serializer includes a final newline even for a single line.
            const prompt = markdown.trim()
            if (!props.editorDisabled && prompt !== form.prompt)
              edit({ prompt })
          }}
          onSend={handleEditorSend}
          actions={{
            layout: 'fullWidth',
            node: () => (
              <LauncherComposerFooter
                provider={agentProvider}
                modelPicker={{
                  catalogs: providerSelection.allProviderCatalogs,
                  availableProviders: () => picker.availableProviders,
                  loading: () => picker.loading,
                  // The menu of a fork offers one provider, so it needs only that catalog.
                  onRefresh: () => void (props.forkHeader
                    ? refreshProvidersAndSelectedCatalog()
                    : picker.onRefreshWithCatalogs()),
                  refreshingProvider: picker.refreshingProvider,
                  onRefreshProviderCatalog: provider => void picker.onRefreshProviderCatalog(provider),
                  disabled: Boolean(props.forkHeader),
                  workerId: () => worker.workerId() || undefined,
                  onSelect: handleSelectProviderModel,
                }}
                optionGroups={projectedOptionGroups}
                optionValues={effectiveOptionValues}
                permissionPresets={permissionPresets}
                onOptionChange={handleOptionChange}
                onApplyPermissionPreset={handleApplyPermissionPreset}
                onAttachFiles={files => void draftAttachments.addFiles(files)}
                attachAccept={draftAttachments.acceptAttribute()}
                attachDisabled={props.editorDisabled}
                showKeepDraft={canBackgroundLaunch()}
                keepDraft={keepDraft()}
                onKeepDraftChange={setKeepDraft}
                hasContent={form.prompt.trim() !== '' || draftAttachments.attachments().length > 0}
                submitDisabled={submitDisabled()}
                submitting={submitting.loading()}
                sendHint={sendHint()}
                sendHintTooltip={sendHintTooltip()}
                onSubmit={() => triggerSubmit()}
                onPickerClose={props.onPickerClose}
              />
            ),
          }}
          imperative={{
            contentRef: (get, set) => {
              readPrompt = get
              writePrompt = set
              props.writePromptRef?.(set)
            },
            focusRef: (focus) => {
              focusPrompt = focus
              props.focusPromptRef?.(focus)
            },
          }}
        />
      </div>
      <Show when={!showSetupFallback()}>
        <form
          aria-label="Agent options"
          class={css.form}
          onSubmit={e => void handleSubmit(e)}
          aria-busy={submitting.loading()}
        >
          <LaunchOptionsPanel open={form.optionsOpen} id={optionsPanelId}>
            <Show when={props.parentOptions}><TabParentPicker draft={parentDraft} disabled={submitting.loading()} /></Show>
            <TitleInput state={title} />
            <AgentStartupOptions groups={startupGroups()} selected={startupValues()} onChange={setStartupValue} disabled={submitting.loading()} />
            <Show when={!props.forkHeader && !launch.draft.scratch}>
              <ResumeSessionField
                state={sessionId}
                workerId={worker.workerId()}
                workingDir={worker.workingDir()}
                agentProvider={agentProvider()}
                refreshRef={(fn) => { refreshSessions = fn }}
              />
            </Show>
          </LaunchOptionsPanel>
        </form>
      </Show>
    </>
  )
}
