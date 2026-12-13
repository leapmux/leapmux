import type { Accessor, Component, JSX } from 'solid-js'
import type { AdditionalDirectoryCapability } from './LaunchDirectories'
import type { TabParentOptions } from './TabParentPicker'
import type { LaunchBinding, LaunchEligibilityCheck } from './useLauncher'
import type { AgentCreationSubmission } from './useTabCreation'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import { createEffect, createMemo, on, Show, untrack } from 'solid-js'
import { openAgentRequestOptions, providerFor } from '~/components/chat/providers/registry'
import { resolveStartupOptionValues } from '~/components/chat/providers/startupOptions'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { AgentProviderSelector } from '~/components/shell/AgentProviderSelector'
import { AgentStartupOptions } from '~/components/shell/AgentStartupOptions'
import { BlockedReasonNotice } from '~/components/shell/BlockedReasonNotice'
import { isAgentCreateDisabled } from '~/components/shell/dialogValidation'
import { WorkerGitOptionsSection } from '~/components/shell/GitOptionsLoader'
import { ResumeSessionField } from '~/components/shell/ResumeSessionField'
import { TitleInput } from '~/components/shell/TitleInput'
import { WorkerLaunchPanel } from '~/components/shell/WorkerLaunchPanel'
import { WorkerSelector } from '~/components/shell/WorkerSelector'
import { createDirectoryTreeState } from '~/hooks/createDirectoryTreeState'
import { createSessionIdState } from '~/hooks/createSessionIdState'
import { createTitleState } from '~/hooks/createTitleState'
import { useWorkerAgentProviderSelection } from '~/hooks/useAgentProviderSelection'
import { GitMode } from '~/hooks/useGitModeState'
import { useWorkerDialog } from '~/hooks/useWorkerDialog'
import { formatErrorMessage } from '~/lib/errors'
import { randomAgentTitle } from '~/lib/tabTitles'
import { canLaunchWithAdditionalDirs, LaunchDirectories, useLaunchLocation } from './LaunchDirectories'
import * as css from './TabLauncher.css'
import { TabParentPicker, useLaunchParentDraft } from './TabParentPicker'

export interface AgentLaunchFieldsProps {
  launch: LaunchBinding
  parentOptions?: TabParentOptions | undefined
  forkHeader?: JSX.Element
  promptSlot?: JSX.Element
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
  onCreate: (input: AgentCreationSubmission, validate: LaunchEligibilityCheck) => Promise<boolean>
  onClose: () => void
  repoGitStore: ReturnType<typeof createRepoGitStore>
}

export const AgentLaunchFields: Component<AgentLaunchFieldsProps> = (props) => {
  const launch = untrack(() => props.launch)
  const { form, edit } = launch
  const parentDraft = useLaunchParentDraft(launch, () => props.parentOptions)
  const dialog = useWorkerDialog({
    submit: { fallback: 'Failed to create agent' },
    worker: {
      get exact() { return form.directoryChoice !== 'suggested' || !!launch.draft.origin.exact || form.edited },
      fixedWorkerId: () => props.fixedWorkerId?.(),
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
    const support = providerSelection.directorySupport(agentProvider())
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
    ...form.options,
  })
  const setStartupValue = (id: string, value: string) => edit({
    options: {
      ...startupValues(),
      [id]: value,
    },
  })

  const sessionId = createSessionIdState(agentProvider)
  sessionId.setValue(form.resume)
  createEffect(on(sessionId.value, resume => edit({ resume }), { defer: true }))
  createEffect(on(() => form.resume, value => sessionId.setValue(value), { defer: true }))
  // Resume handles and startup options belong to the selected provider.
  createEffect(on(agentProvider, (provider) => {
    if (provider === undefined)
      return
    const previous = form.lastProvider
    edit({
      lastProvider: provider,
      ...(previous !== undefined && previous !== provider
        ? { resume: '', options: {} }
        : {}),
    }, false)
  }))
  const title = createTitleState(randomAgentTitle, form.generatedTitle !== undefined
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
      scratch: form.scratch,
      invalidDirectories: (form.additionalDirs.length > 0 && !canLaunchWithAdditionalDirs(additionalDirectoryCapability())) || (!!props.fixedWorkerId?.() && form.scratch),
      sessionIdError: sessionId.error(),
      titleError: title.error(),
      git: gitMode.currentIntent(),
    })
  }

  const submitDisabled = () => submitting.loading() || formInvalid()

  const handleSubmit = formHandler(submitDisabled, async () => {
    const provider = agentProvider()
    // submitDisabled already guards on noProviders(), so reaching here
    // with provider===undefined would be a UI bug; throw explicitly so
    // an undefined value never silently rides the wire as proto enum 0.
    if (provider === undefined)
      throw new Error('No agent provider available')
    const validateLocation = worker.captureValidation()
    await props.onCreate({
      parentTabId: parentDraft.parentTabId(),
      onParentInvalid: parentDraft.invalidate,
      workerId: worker.workerId(),
      seedGitFromActiveTab: gitMode.gitMode() === GitMode.Current,
      request: {
        agentProvider: provider,
        scratch: form.scratch,
        additionalDirs: [...form.additionalDirs],
        ...(form.prompt.trim()
          ? { initialMessage: form.prompt }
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
        ...openAgentRequestOptions(provider),
        options: {
          ...openAgentRequestOptions(provider).options,
          ...props.initialOptions,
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
    )))
  })

  return (
    <>
      {props.forkHeader}
      {props.promptSlot}
      <WorkerLaunchPanel
        title={props.forkHeader ? 'Fork agent' : 'New agent'}
        worker={worker}
        submitting={submitting.loading()}
        error={error()}
        onSubmit={handleSubmit}
        setupNotice={<BlockedReasonNotice reason={blockedReason()} />}
        footer={(
          <>
            <button type="button" class="outline" onClick={() => props.onClose()}>Cancel</button>
            <button type="submit" disabled={submitDisabled()} data-testid="launch-agent">
              {form.prompt.trim()
                ? 'Send'
                : 'Open without sending'}
            </button>
          </>
        )}
      >
        <div class={css.choices}>
          <Show when={!props.fixedWorkerId?.()}><WorkerSelector state={worker} /></Show>
          <Show when={!props.forkHeader}>
            <AgentProviderSelector
              {...picker}
              value={agentProvider}
              onChange={provider => edit({ provider })}
            />
          </Show>
        </div>
        <Show when={unavailableProvider()}>
          {provider => <p class={css.alertBanner} role="alert">{`${agentProviderLabel(provider())} is unavailable on this Worker.`}</p>}
        </Show>
        <BlockedReasonNotice reason={blockedReason()} />
        <LaunchDirectories binding={props.launch} location={worker} tree={tree} repoGitStore={props.repoGitStore} agent additionalDirectoryCapability={additionalDirectoryCapability()} retryProviderDiscovery={picker.onRefresh} />
        <details class={css.disclosure} open={form.optionsOpen} onToggle={event => edit({ optionsOpen: event.currentTarget.open }, false)}>
          <summary>Options</summary>
          <div class={css.disclosureBody}>
            <Show when={props.parentOptions}><TabParentPicker draft={parentDraft} disabled={submitting.loading()} /></Show>
            <TitleInput state={title} />
            <AgentStartupOptions groups={startupGroups()} selected={startupValues()} onChange={setStartupValue} disabled={submitting.loading()} />
            <Show when={!props.forkHeader && !form.scratch}>
              <ResumeSessionField state={sessionId} workerId={worker.workerId()} workingDir={worker.workingDir()} agentProvider={agentProvider()} />
            </Show>
          </div>
        </details>
        <Show when={!form.scratch && form.directoryChoice !== 'retained' && worker.workingDir()}>
          <WorkerGitOptionsSection worker={worker} pathInfo={pathInfo} gitMode={gitMode} tree={tree} />
        </Show>
      </WorkerLaunchPanel>
    </>
  )
}
