import type { Component } from 'solid-js'
import type { LaunchBinding, LaunchEligibilityCheck } from './useLauncher'
import type { AgentCreationSubmission } from './useTabCreation'
import type { AgentInfo } from '~/generated/proto/leapmux/v1/agent_pb'
import type { GetAgentSettings } from '~/lib/completion/agentSettings'
import type { PickerMode } from '~/lib/shortcuts/commands'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { AgentTab, Tab } from '~/stores/tab.types'
import GitFork from 'lucide-solid/icons/git-fork'
import { createEffect, createMemo, createSignal, on, untrack } from 'solid-js'
import { workerAgent } from '~/api/workerRpc'
import { Icon } from '~/components/common/Icon'
import { PillGroup } from '~/components/common/PillGroup'
import { AgentActivityState, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { GitMode } from '~/hooks/useGitModeState'
import { cleanPath, detectFlavor, pathEq } from '~/lib/paths'
import { shallowEqual } from '~/lib/shallowEqual'
import { activityInterruptsWork } from '~/stores/agentActivity.store'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { canParentTab } from '~/stores/tab.types'
import { AgentLaunchFields } from './AgentLaunchFields'
import { useActionRef } from './launcherHelpers'
import * as css from './TabLauncher.css'

export interface ForkLaunchFieldsProps {
  launch: LaunchBinding<'agent'>
  blockedReason?: () => string | undefined
  editorDisabled?: boolean | undefined
  editorDisabledPlaceholder?: string | undefined
  suppressAutoFocus?: (() => boolean) | undefined
  settingsRef?: ((settings: GetAgentSettings | undefined) => void) | undefined
  characterPickerRef?: ((open: ((mode: PickerMode) => void) | undefined) => void) | undefined
  focusPromptRef?: ((focus: (() => void) | undefined) => void) | undefined
  writePromptRef?: ((write: ((markdown: string) => boolean | void) | undefined, read?: () => string) => void) | undefined
  submitRef?: ((submit: (() => void) | undefined) => void) | undefined
  refreshRef?: ((refresh: (() => Promise<void>) | undefined) => void) | undefined
  onPickerClose?: (() => void) | undefined
  source: AgentTab
  sourceActivity: AgentActivityState | undefined
  tabs: () => readonly Tab[]
  focusedTabId?: string | undefined
  repoGitStore: ReturnType<typeof createRepoGitStore>
  onCreate: (input: AgentCreationSubmission, validate: LaunchEligibilityCheck, options?: { stickyGitKey?: string }) => Promise<boolean>
}

export const ForkLaunchFields: Component<ForkLaunchFieldsProps> = (props) => {
  const sourceProbe = createMemo(() => ({
    id: props.source.id,
    workerId: props.source.workerId,
    status: props.source.agentStatus,
    resumeHandle: props.source.resumeHandle,
    publishedActivity: props.sourceActivity,
  }), undefined, { equals: shallowEqual })
  type SourceProbe = ReturnType<typeof sourceProbe>
  const [snapshot, setSnapshot] = createSignal<{ probe: SourceProbe, info: AgentInfo | null }>()
  const info = () => {
    const latest = snapshot()
    const source = sourceProbe()
    return latest?.probe.id === source.id && latest.probe.workerId === source.workerId
      ? latest.info
      : null
  }
  const load = createGuardedFetch<SourceProbe, AgentInfo | null>({
    fetch: async ({ id, workerId }, signal) => {
      if (!workerId)
        return null
      const response = await workerAgent.listAgents(workerId, {
        tabIds: [id],
      }, { signal })
      return response.agents.find(agent => agent.id === id && agent.workerId === workerId) ?? null
    },
    applySuccess: (info, probe) => setSnapshot({ probe, info }),
    onError: (_error, probe) => setSnapshot({ probe, info: null }),
  })
  createEffect(on(sourceProbe, probe => void load.run(probe)))
  let refreshAgentFields: (() => Promise<void>) | undefined
  useActionRef(() => props.refreshRef, async () => {
    const tasks: Promise<unknown>[] = [
      load.run(untrack(sourceProbe)),
    ]
    if (refreshAgentFields)
      tasks.push(refreshAgentFields())
    await Promise.allSettled(tasks)
  })
  const [copy, setCopy] = createSignal<'history' | 'settings'>(untrack(() => props.launch.form.history ? 'history' : 'settings'))
  const initialOptions = createMemo(() => {
    const source = info()
    return source
      ? Object.fromEntries(source.optionGroups
          .filter(group => group.id && group.currentValue)
          .map(group => [group.id, group.currentValue]))
      : props.source.optionValues
  })
  const historyBlocked = createMemo(() => {
    const probe = sourceProbe()
    if (!probe.workerId)
      return 'The source agent is unavailable.'
    if (probe.status === AgentStatus.STARTING)
      return 'Wait for the source agent to finish its work before copying history.'
    const latest = snapshot()
    if (latest?.probe !== probe || load.loading())
      return 'Checking the source agent’s current activity.'
    const source = latest.info
    if (!source)
      return 'The source agent is unavailable.'
    if (!source.supportsFork)
      return source.forkCapabilities?.unavailableReason || 'This agent does not support conversation-history forks.'
    const policy = source.forkCapabilities
    const form = props.launch.form
    const target = form.git?.mode === GitMode.UseWorktree
      ? form.git.useWorktreePath
      : form.workingDir
    const flavor = detectFlavor(source.workingDir)
    if (policy && (form.git?.mode === GitMode.CreateWorktree
      ? !policy.newWorktree
      : !policy.differentDirectory && target && !pathEq(cleanPath(target, flavor), cleanPath(source.workingDir, flavor), flavor))) {
      return 'This agent can copy history only in the source directory. Choose Settings only to change directories.'
    }
    if (source.status === AgentStatus.STARTING || activityInterruptsWork(source.activityState))
      return 'Wait for the source agent to finish its work before copying history.'
    if (source.activityState !== AgentActivityState.IDLE)
      return 'The source agent’s current activity is unavailable.'
    return undefined
  })
  const blockedReason = () => props.blockedReason?.() || (copy() === 'history'
    // The history belongs to a folder on the Worker of the source, and a scratch folder is new.
    ? (props.launch.draft.scratch
        ? 'A copy of the conversation history cannot start in a scratch folder.'
        : historyBlocked())
    : (!info()
        ? 'The source settings could not be loaded.'
        : undefined))
  const defaultParentId = () => {
    if (props.focusedTabId) {
      const focused = props.tabs().find(tab => tab.id === props.focusedTabId)
      if (focused && canParentTab(focused))
        return focused.id
    }
    return props.source.id
  }
  return (
    <AgentLaunchFields
      launch={props.launch}
      editorDisabled={props.editorDisabled}
      editorDisabledPlaceholder={props.editorDisabledPlaceholder}
      suppressAutoFocus={props.suppressAutoFocus}
      characterPickerRef={props.characterPickerRef}
      settingsRef={props.settingsRef}
      focusPromptRef={props.focusPromptRef}
      writePromptRef={props.writePromptRef}
      submitRef={props.submitRef}
      refreshRef={(fn) => { refreshAgentFields = fn }}
      onPickerClose={props.onPickerClose}
      defaultAgentProvider={info()?.agentProvider ?? props.source.agentProvider}
      initialOptions={initialOptions()}
      initialRoleId={props.source.roleId}
      initialWithoutWorkspaceMemory={props.source.withoutWorkspaceMemory}
      repoGitStore={props.repoGitStore}
      blockedReason={blockedReason}
      fixedWorkerId={() => copy() === 'history'
        ? props.source.workerId
        : undefined}
      parentOptions={{
        tabs: props.tabs,
        get defaultParentId() { return defaultParentId() },
      }}
      formTitle="Fork Agent"
      directorySupport={props.launch.form.history
        ? 'fork'
        : undefined}
      providerLocked
      // The menu offers one program, so it needs only the models of this one.
      onRefreshProviders={refreshSelected => void refreshSelected()}
      resumable={false}
      header={(
        <section class={css.forkCard}>
          <p class={css.forkTitle}>
            <Icon icon={GitFork} size="xs" />
            {`Fork from · ${tabDisplayLabel(props.source)}`}
          </p>
          <PillGroup<'history' | 'settings'>
            label="Copy"
            options={[
              {
                key: 'history',
                label: 'Conversation history',
                ...(historyBlocked()
                  ? {
                      disabledReason: historyBlocked()!,
                    }
                  : {}),
              },
              { key: 'settings', label: 'Settings only' },
            ]}
            selectedKey={copy()}
            onSelect={(value) => {
              props.launch.edit({
                history: value === 'history',
                additionalDirs: [],
                resume: '',
              })
              props.launch.setScratch(false)
              setCopy(value)
            }}
          />
        </section>
      )}
      onCreate={(input, validate, opts) => {
        const source = info()
        if (blockedReason())
          return Promise.resolve(false)
        const payload = {
          ...input,
          request: {
            ...input.request,
            launch: {
              ...input.request.launch,
              ...(source
                ? { agentProvider: source.agentProvider }
                : {}),
            },
            sessionSource: copy() === 'history'
              ? {
                  case: 'forkSource' as const,
                  value: { sourceAgentId: props.source.id },
                }
              : { case: undefined },
          },
        }
        return opts?.stickyGitKey
          ? props.onCreate(payload, validate, { stickyGitKey: opts.stickyGitKey })
          : props.onCreate(payload, validate)
      }}
    />
  )
}
