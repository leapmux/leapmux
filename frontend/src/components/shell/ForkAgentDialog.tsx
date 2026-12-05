import type { Component } from 'solid-js'
import type { AgentCreationSubmission } from './useTabCreation'
import type { AgentInfo } from '~/generated/proto/leapmux/v1/agent_pb'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { AgentTab, Tab } from '~/stores/tab.types'
import { createMemo, createSignal, onMount } from 'solid-js'
import { workerAgent } from '~/api/workerRpc'
import { PillGroup } from '~/components/common/PillGroup'
import { AgentActivityState, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { NewAgentDialog } from './NewAgentDialog'

export const ForkAgentDialog: Component<{
  source: AgentTab
  tabs: () => readonly Tab[]
  focusedTabId?: string | undefined
  repoGitStore: ReturnType<typeof createRepoGitStore>
  onCreate: (input: AgentCreationSubmission) => Promise<boolean>
  onCancel: () => void
}> = (props) => {
  const [info, setInfo] = createSignal<AgentInfo | null>(null)
  const load = createGuardedFetch<AgentTab, AgentInfo | null>({
    fetch: async (source, signal) => {
      const response = await workerAgent.listAgents(source.workerId ?? '', {
        tabIds: [source.id],
      }, { signal })
      return response.agents.find(agent => agent.id === source.id) ?? null
    },
    applySuccess: setInfo,
    onError: () => setInfo(null),
  })
  onMount(() => {
    void load.run(props.source)
  })
  const [copy, setCopy] = createSignal<'history' | 'settings'>('history')
  const initialOptions = createMemo(() => {
    const source = info()
    return source
      ? Object.fromEntries(source.optionGroups
          .filter(group => group.id && group.currentValue)
          .map(group => [group.id, group.currentValue]))
      : props.source.optionValues
  })
  const historyBlocked = () => {
    if (load.loading())
      return 'Checking whether the source supports history forks.'
    const agent = info()
    if (!agent)
      return 'The source agent is unavailable.'
    if (!agent.supportsFork)
      return 'This agent does not support conversation-history forks.'
    if (agent.status === AgentStatus.STARTING || agent.activityState === AgentActivityState.WORKING || agent.activityState === AgentActivityState.WAITING_FOR_USER)
      return 'Wait for the source agent to finish its work before copying history.'
    return undefined
  }
  const blockedReason = () => copy() === 'history'
    ? historyBlocked()
    : (!info()
        ? 'The source settings could not be loaded.'
        : undefined)
  return (
    <NewAgentDialog
      defaultWorkerId={props.source.workerId ?? ''}
      defaultWorkingDir={props.source.workingDir ?? ''}
      defaultAgentProvider={props.source.agentProvider}
      initialOptions={initialOptions()}
      repoGitStore={props.repoGitStore}
      blockedReason={blockedReason}
      hideWorkerSelector={copy() === 'history'}
      parentOptions={{ tabs: props.tabs, defaultParentId: props.focusedTabId }}
      forkHeader={(
        <section>
          <p>
            Fork from ·
            {tabDisplayLabel(props.source)}
          </p>
          <PillGroup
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
            onSelect={setCopy}
          />
        </section>
      )}
      onCreate={(input) => {
        const source = info()
        if (!source)
          return Promise.resolve(false)
        if (copy() === 'history' && props.source.workerId !== input.workerId) {
          input.onError(new Error('Copy conversation history on the source Worker. Choose Settings only to use another Worker.'))
          return Promise.resolve(false)
        }
        return props.onCreate({
          ...input,
          request: {
            ...input.request,
            agentProvider: source.agentProvider,
            sessionSource: copy() === 'history'
              ? {
                  case: 'forkSource',
                  value: { sourceAgentId: props.source.id },
                }
              : { case: undefined },
          },
        })
      }}
      onClose={props.onCancel}
    />
  )
}
