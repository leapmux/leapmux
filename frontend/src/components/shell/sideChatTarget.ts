import type { SourceAgentRankDeps } from './selectionDestination'
import type { SelectionSource } from '~/components/common/selectionDestination'
import type { TargetAgentChoice } from '~/components/review/TargetAgentPicker'
import type { AgentTab, Tab } from '~/stores/tab.types'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { onCheckoutOf, rankSourceAgent, withSourceAgent } from './selectionDestination'

/** An agent that can answer in a side chat. */
export interface SideChatAgent extends TargetAgentChoice {
  workerId: string
}

export interface SideChatAgentRequest {
  /** Where the question comes from. */
  source?: SelectionSource | undefined
  /** The Worker that holds the side chat. Only its agents can answer a follow-up. */
  chatWorkerId?: string | undefined
  /** The agent of the last turn, which a follow-up prefers. */
  lastAgentId?: string | undefined
}

export interface SideChatAgents {
  /** The agents that the user can choose. */
  agents: (request: SideChatAgentRequest) => SideChatAgent[]
  /** The automatic choice. It never leaves the Worker of the source, or for a follow-up the Worker of the chat. */
  resolve: (request: SideChatAgentRequest) => SideChatAgent | undefined
}

/** Chooses the agent that answers in a side chat. The agent needs no writable composer, because its transcript gets nothing. */
export function createSideChatAgents(deps: SourceAgentRankDeps & {
  /** The tabs of the workspace, the most recent first. */
  mruTabs: () => readonly Tab[]
  isWorkerOnline: (workerId: string) => boolean
  isBusy: (agentId: string) => boolean
  branchLabel: (workerId: string, workingDir: string) => string
}): SideChatAgents {
  const answers = (tab: Tab): tab is AgentTab =>
    tab.type === TabType.AGENT && tab.supportsSideQuestion === true
    && Boolean(tab.workerId) && deps.isWorkerOnline(tab.workerId!)
  const tabsOn = (workerId: string | undefined) => deps.mruTabs().filter(tab => !workerId || tab.workerId === workerId)
  const describe = (tab: AgentTab): SideChatAgent => ({
    agentId: tab.id,
    workerId: tab.workerId ?? '',
    title: tab.title?.trim() || agentProviderLabel(tab.agentProvider),
    agentProvider: tab.agentProvider ?? AgentProvider.UNSPECIFIED,
    branchLabel: deps.branchLabel(tab.workerId ?? '', tab.workingDir ?? ''),
    workingDir: tab.workingDir ?? '',
    isBusy: deps.isBusy(tab.id),
  })

  return {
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
  }
}
