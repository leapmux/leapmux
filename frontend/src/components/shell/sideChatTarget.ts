import type { SourceAgentRankDeps } from './selectionDestination'
import type { SelectionSource } from '~/components/common/selectionDestination'
import type { TargetAgentChoice } from '~/components/review/TargetAgentPicker'
import type { AvailableAgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { AgentTab, Tab } from '~/stores/tab.types'
import { effectiveCurrent, OPTION_ID_MODEL, optionGroup } from '~/components/chat/settingsGroups'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { sortAgentProvidersByName } from '~/lib/agentProviders'
import { getMruProviders } from '~/lib/mruAgentProviders'
import { agentTabTitle } from '~/stores/tab.helpers'
import { effortOptionId } from './agentChoices'
import { onCheckoutOf, rankSourceAgent, withSourceAgent } from './selectionDestination'

export const NO_SIDE_CHAT_AGENT = 'No agent on this Worker can answer side chats.'

/** What answers a question. */
export interface SideChatSettings {
  provider: AgentProvider
  /** The model and the effort, by the ID of the option. */
  options: Readonly<Record<string, string>>
}

/** An agent that a side chat can be about. */
export interface SideChatAgent extends TargetAgentChoice {
  workerId: string
  /** The folders that the agent works in beside its own. */
  additionalDirs: readonly string[]
  /** The provider of the agent can answer. Otherwise another one on its Worker does. */
  answers: boolean
  /** What answers without a choice of the user. Undefined until the Worker listed its providers. */
  settings: SideChatSettings | undefined
}

export interface SideChatAgentRequest {
  /** Where the question comes from. */
  source?: SelectionSource | undefined
  /** The Worker that holds the side chat. Only its agents can answer a follow-up. */
  chatWorkerId?: string | undefined
  /** The agent of the last turn, which a follow-up prefers. */
  lastAgentId?: string | undefined
}

/** The part of an agent tab that says who can answer about it. */
export type SideChatSubject = Pick<AgentTab, 'workerId' | 'agentProvider' | 'supportsSideQuestion'>

export interface SideChatAgents {
  /** Whether a side chat can be about the agent: its own provider or another one on its Worker answers. */
  accepts: (agent: SideChatSubject) => boolean
  /** The agents that the user can choose. */
  agents: (request: SideChatAgentRequest) => SideChatAgent[]
  /** The automatic choice. It never leaves the Worker of the source, or for a follow-up the Worker of the chat. */
  resolve: (request: SideChatAgentRequest) => SideChatAgent | undefined
  /** Why nobody can ask in the active workspace, whoever answers. */
  workspaceRefusal: () => string | undefined
  /** Why the chosen provider cannot answer on a Worker. Undefined also while nobody knows. */
  settingsRefusal: (workerId: string, settings: SideChatSettings) => string | undefined
}

/** Chooses the agent that a side chat is about. The agent needs no writable composer, because its transcript gets nothing. */
export function createSideChatAgents(deps: SourceAgentRankDeps & {
  /** The tabs of the workspace, the most recent first. */
  mruTabs: () => readonly Tab[]
  isWorkerOnline: (workerId: string) => boolean
  isBusy: (agentId: string) => boolean
  branchLabel: (workerId: string, workingDir: string) => string
  /** What the Worker offers. Undefined until something asked it. */
  providers: (workerId: string) => readonly AvailableAgentProvider[] | undefined
  isWorkspaceArchived: () => boolean
}): SideChatAgents {
  const offered = (workerId: string) => deps.providers(workerId)?.filter(record => record.supportsSideQuestion)
  const ownAnswers = (tab: SideChatSubject) => tab.supportsSideQuestion === true
    || offered(tab.workerId ?? '')?.some(record => record.provider === tab.agentProvider) === true
  // Before the Worker lists its providers, nobody knows that none of them can answer.
  const accepts = (tab: SideChatSubject) =>
    Boolean(tab.workerId) && (ownAnswers(tab) || offered(tab.workerId!)?.length !== 0)
  const answers = (tab: Tab): tab is AgentTab =>
    tab.type === TabType.AGENT && accepts(tab) && deps.isWorkerOnline(tab.workerId!)
  const settingsOf = (tab: AgentTab): SideChatSettings | undefined => {
    const provider = tab.agentProvider ?? AgentProvider.UNSPECIFIED
    if (ownAnswers(tab)) {
      const options: Record<string, string> = {}
      for (const id of [OPTION_ID_MODEL, effortOptionId(provider)]) {
        const value = effectiveCurrent(tab.optionValues, optionGroup(tab.optionGroups, id))
        if (value)
          options[id] = value
      }
      return { provider, options }
    }
    const others = offered(tab.workerId ?? '')?.map(record => record.provider) ?? []
    const other = getMruProviders().find(id => others.includes(id)) ?? sortAgentProvidersByName(others)[0]
    return other === undefined ? undefined : { provider: other, options: {} }
  }
  const tabsOn = (workerId: string | undefined) => deps.mruTabs().filter(tab => !workerId || tab.workerId === workerId)
  const describe = (tab: AgentTab): SideChatAgent => ({
    agentId: tab.id,
    workerId: tab.workerId ?? '',
    title: agentTabTitle(tab),
    agentProvider: tab.agentProvider ?? AgentProvider.UNSPECIFIED,
    branchLabel: deps.branchLabel(tab.workerId ?? '', tab.workingDir ?? ''),
    workingDir: tab.workingDir ?? '',
    additionalDirs: tab.additionalDirs ?? [],
    isBusy: deps.isBusy(tab.id),
    answers: ownAnswers(tab),
    settings: settingsOf(tab),
  })

  return {
    accepts,
    agents: request => tabsOn(request.chatWorkerId).filter(answers).map(describe),
    resolve: ({ source, chatWorkerId, lastAgentId }) => {
      // The source agent can be on another Worker, as for a Browser tab. This leaves it out with its checkout,
      // because the same path on another Worker is another checkout.
      const tabs = tabsOn(chatWorkerId ?? source?.workerId)
      const candidates = tabs.filter(answers)
      // The ranks also get the agents that cannot answer: the source agent can be one, and it knows its checkout.
      const target = candidates.find(tab => tab.id === lastAgentId)
        ?? rankSourceAgent(tabs, source, answers, deps)
        ?? candidates.find(onCheckoutOf(withSourceAgent(tabs, source).context, deps.checkout))
        ?? candidates.find(tab => !source?.workerId || tab.workerId === source.workerId)
      return target && describe(target)
    },
    // The Worker refuses a question about an agent of an archived workspace.
    workspaceRefusal: () => deps.isWorkspaceArchived() ? 'Unarchive this workspace to ask.' : undefined,
    settingsRefusal: (workerId, { provider }) => offered(workerId)?.some(record => record.provider === provider) === false
      ? `${agentProviderLabel(provider)} cannot answer on this Worker.`
      : undefined,
  }
}
