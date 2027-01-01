import type { SideChatsStore } from '~/stores/sideChats.store'
import { create } from '@bufbuild/protobuf'
import { SideChatSourceKind, SideChatSourceSchema } from '~/generated/proto/leapmux/v1/agent_pb'

/** What `/btw` needs from the agent that it asks. */
export interface BtwAgent {
  agentId: string
  agentTitle: string
  workerId: string
  workingDir?: string | undefined
}

/**
 * Opens a side chat above the composer of an agent, and asks `question` when there is one. Returns whether it
 * opened at once. `onOpened` also runs when the user first had to agree to lose the text of the chat before.
 */
export function openBtwSideChat(store: SideChatsStore, agent: BtwAgent, question = '', onOpened?: () => void): boolean {
  return store.openComposer({
    agentId: agent.agentId,
    source: create(SideChatSourceSchema, {
      subject: { case: 'unanchored', value: { kind: SideChatSourceKind.BTW, label: `/btw in ${agent.agentTitle}` } },
      workerId: agent.workerId,
    }),
    origin: { workerId: agent.workerId, agentId: agent.agentId, workingDir: agent.workingDir },
    question,
    ...(onOpened ? { onOpened } : {}),
  })
}
