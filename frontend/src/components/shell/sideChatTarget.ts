import type { SourceAgentRankDeps } from './selectionDestination'
import type { SelectionSource } from '~/components/common/selectionDestination'
import type { TargetAgentChoice } from '~/components/review/TargetAgentPicker'
import type { AgentTab, Tab } from '~/stores/tab.types'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { onCheckoutOf, rankSourceAgent } from './selectionDestination'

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
  /** The automatic choice. It never leaves the Worker of the source. */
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
  const candidates = (request: SideChatAgentRequest) => deps.mruTabs().filter(answers).filter(tab => !request.chatWorkerId || tab.workerId === request.chatWorkerId)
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
    agents: request => candidates(request).map(describe),
    resolve: (request) => {
      const tabs = candidates(request)
      const last = tabs.find(tab => tab.id === request.lastAgentId)
      if (last)
        return describe(last)
      const { source } = request
      const ranked = rankSourceAgent(tabs, source, answers, deps)
      if (ranked)
        return describe(ranked)
      const workerId = source?.workerId
      if (!workerId)
        return tabs[0] && describe(tabs[0])
      const target = tabs.find(onCheckoutOf(source, deps.checkout)) ?? tabs.find(tab => tab.workerId === workerId)
      return target && describe(target)
    },
  }
}
