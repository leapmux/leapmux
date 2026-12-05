import type { Accessor, Component, JSX } from 'solid-js'
import type { TabParentOptions } from './TabParentPicker'
import type { AgentCreationSubmission } from './useTabCreation'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import { createEffect, createMemo, createSignal, on, Show } from 'solid-js'
import { openAgentRequestOptions, providerFor } from '~/components/chat/providers/registry'
import { resolveStartupOptionValues } from '~/components/chat/providers/startupOptions'
import { DialogColumns, DialogTopRow, DialogTopSection } from '~/components/common/Dialog'
import { AgentProviderSelector } from '~/components/shell/AgentProviderSelector'
import { AgentStartupOptions } from '~/components/shell/AgentStartupOptions'
import { BlockedReasonNotice } from '~/components/shell/BlockedReasonNotice'
import { isAgentCreateDisabled } from '~/components/shell/dialogValidation'
import { DirectorySelector } from '~/components/shell/DirectorySelector'
import { GitOptions } from '~/components/shell/GitOptions'
import { GitOptionsLoader } from '~/components/shell/GitOptionsLoader'
import { ResumeSessionField } from '~/components/shell/ResumeSessionField'
import { TitleInput } from '~/components/shell/TitleInput'
import { WorkerCreationDialogShell } from '~/components/shell/WorkerCreationDialogShell'
import { DialogFormFooter } from '~/components/shell/WorkerDialogShell'
import { WorkerSelector } from '~/components/shell/WorkerSelector'
import { createDirectoryTreeState } from '~/hooks/createDirectoryTreeState'
import { createSessionIdState } from '~/hooks/createSessionIdState'
import { createTitleState } from '~/hooks/createTitleState'
import { useWorkerAgentProviderSelection } from '~/hooks/useAgentProviderSelection'
import { GitMode } from '~/hooks/useGitModeState'
import { useWorkerDialog } from '~/hooks/useWorkerDialog'
import { formatErrorMessage } from '~/lib/errors'
import { randomAgentTitle } from '~/lib/tabTitles'
import { createTabParentDraft, TabParentPicker } from './TabParentPicker'

interface NewAgentDialogProps {
  parentOptions?: TabParentOptions | undefined
  forkHeader?: JSX.Element
  fixedWorkerId?: Accessor<string | undefined>
  defaultWorkerId?: string
  defaultWorkingDir?: string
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
   * actually lands in. This dialog is the only place that knows which mode ran.
   */
  onCreate: (input: AgentCreationSubmission) => Promise<boolean>
  onClose: () => void
  repoGitStore: ReturnType<typeof createRepoGitStore>
}

export const NewAgentDialog: Component<NewAgentDialogProps> = (props) => {
  const parentDraft = createTabParentDraft(() => props.parentOptions)
  const { submit: { submitting, error, setError, formHandler }, worker, gitMode, pathInfo } = useWorkerDialog({
    submit: { fallback: 'Failed to create agent' },
    worker: {
      fixedWorkerId: () => props.fixedWorkerId?.(),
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

  const providerSelection = useWorkerAgentProviderSelection(worker.workerId)
  const { recordProviderUse, picker } = providerSelection
  const agentProvider = () => props.defaultAgentProvider ?? providerSelection.agentProvider()
  const noProviders = () => props.defaultAgentProvider === undefined
    ? providerSelection.noProviders()
    : !providerSelection.available().includes(props.defaultAgentProvider)

  const [startupChoice, setStartupChoice] = createSignal<{ provider: AgentProvider, values: Record<string, string> }>()
  const startupGroups = createMemo(() => {
    const provider = agentProvider()
    return provider === undefined
      ? []
      : providerFor(provider)?.configuration?.startupOptionGroups ?? []
  })
  const startupValues = () => {
    const choice = startupChoice()
    const initial = Object.fromEntries(startupGroups().flatMap((group) => {
      const value = props.initialOptions?.[group.id]
      return value !== undefined && group.options.some(option => option.value === value)
        ? [
            [group.id, value],
          ]
        : []
    }))
    return choice?.provider === agentProvider()
      ? {
          ...initial,
          ...choice?.values,
        }
      : initial
  }
  const setStartupValue = (id: string, value: string) => {
    const provider = agentProvider()
    if (provider !== undefined) {
      setStartupChoice({
        provider,
        values: {
          ...startupValues(),
          [id]: value,
        },
      })
    }
  }
  // A provider change DISCARDS the choice, so a switch away and back lands on
  // the new provider's defaults: each group belongs to one provider, and a
  // restored pick would answer a question that provider never asked.
  createEffect(on(agentProvider, (_provider, prev) => {
    if (prev !== undefined)
      setStartupChoice(undefined)
  }))

  const sessionId = createSessionIdState(agentProvider)
  const title = createTitleState(randomAgentTitle)

  // One memo, two readers (submit gate + notice): `blockedReason` walks
  // the layout tree, and the submit computation re-runs on every field
  // keystroke — the memo keeps those walks to one per actual change.
  const blockedReason = createMemo(() => props.blockedReason?.())

  const submitDisabled = () => {
    if (parentDraft.issue())
      return true
    // Hoisted so the spread narrows; the state takes no explicit undefined.
    const reason = blockedReason()
    return isAgentCreateDisabled({
      submitting: submitting.loading(),
      ...(reason !== undefined
        ? { blockedReason: reason }
        : {}),
      workerId: worker.workerId(),
      workingDir: worker.workingDir(),
      noProviders: noProviders(),
      sessionIdError: sessionId.error(),
      titleError: title.error(),
      git: gitMode.currentIntent(),
    })
  }

  const handleSubmit = formHandler(submitDisabled, async () => {
    const provider = agentProvider()
    // submitDisabled already guards on noProviders(), so reaching here
    // with provider===undefined would be a UI bug; throw explicitly so
    // an undefined value never silently rides the wire as proto enum 0.
    if (provider === undefined)
      throw new Error('No agent provider available')
    await props.onCreate({
      parentTabId: parentDraft.parentTabId(),
      onParentInvalid: parentDraft.invalidate,
      workerId: worker.workerId(),
      seedGitFromActiveTab: gitMode.gitMode() === GitMode.Current,
      request: {
        agentProvider: provider,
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
    })
  })

  return (
    <WorkerCreationDialogShell
      title={props.forkHeader ? 'Fork agent' : 'New agent'}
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
          submitLabel={props.forkHeader ? 'Fork agent' : 'Create'}
          submittingLabel="Creating..."
          onClose={() => props.onClose()}
        />
      )}
    >
      {props.forkHeader}
      <Show when={props.parentOptions}>
        <TabParentPicker draft={parentDraft} disabled={submitting.loading()} />
      </Show>
      <DialogTopSection>
        <DialogTopRow>
          <Show when={!props.fixedWorkerId?.()}><WorkerSelector state={worker} /></Show>
          <Show when={!props.forkHeader}><AgentProviderSelector {...picker} /></Show>
        </DialogTopRow>
        <TitleInput state={title} />
        <AgentStartupOptions groups={startupGroups()} selected={startupValues()} onChange={setStartupValue} disabled={submitting.loading()} />
      </DialogTopSection>
      <BlockedReasonNotice reason={blockedReason()} />
      <DialogColumns
        left={<DirectorySelector state={worker} tree={tree} repoGitStore={props.repoGitStore} />}
        right={(
          <>
            <Show when={!props.forkHeader}>
              <ResumeSessionField
                state={sessionId}
                workerId={worker.workerId()}
                workingDir={worker.workingDir()}
                agentProvider={agentProvider()}
              />
            </Show>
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
          </>
        )}
      />
    </WorkerCreationDialogShell>
  )
}
