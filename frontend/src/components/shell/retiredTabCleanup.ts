import type { UseAgentOperationsProps } from './useAgentOperations'
import { forgetAgentAttachments } from '~/components/chat/attachments'
import { forgetAgentScheduleDrafts } from '~/components/chat/composer/scheduleDrafts'

/** The stores that hold the state of one agent tab. */
export type RetiredAgentStores = Pick<
  UseAgentOperationsProps,
  'agentInputQueueStore' | 'agentActivityStore' | 'chatStore' | 'controlStore' | 'releaseAgentComposerActionState'
>

/**
 * Forget the state of the agent tabs that left the layout.
 *
 * `retired` holds every tab that left, and `ended` holds the tabs whose Worker
 * state ends with them (see `endedTabs` of the tab metadata store). A subagent
 * outlives its tab, and the same ID can return to the layout. The Worker sends
 * the prompts and the activity of an agent only when they change, so both stay
 * for a subagent that its Worker still reports. Its schedule draft stays with
 * the text of the same draft.
 *
 * Nothing else reclaims this state, so every path that retires an agent tab
 * must call this function. An ID of another tab type matches no entry.
 */
export function forgetRetiredAgents(stores: RetiredAgentStores, retired: Iterable<string>, ended: Iterable<string>): void {
  for (const agentId of retired) {
    stores.agentInputQueueStore.clearAgent(agentId)
    stores.chatStore.forgetAgent(agentId)
    stores.releaseAgentComposerActionState(agentId)
    forgetAgentAttachments(agentId)
  }
  for (const agentId of ended) {
    stores.controlStore.clearAgent(agentId)
    stores.agentActivityStore.forget(agentId)
    void forgetAgentScheduleDrafts(agentId)
  }
}
