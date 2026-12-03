import type { AntigravityStep } from './toolCommon'
import { isObject, pickObject, pickString } from '~/lib/jsonPick'
import { antigravityRenderInfo } from './toolCommon'

/** One agent card of a step: the cascade ID of the agent and its title. */
export interface AntigravityAgentCard {
  conversationId: string
  title: string
}

/**
 * The agent cards of a step, in block order: the agents that a `run_workflow` step started, or the workers that a
 * `swarm` step adds or kills.
 *
 * The language server states each such agent only in a card of the step's render info, which it writes for display.
 * The reader skips a block of another shape, which identifies no agent. It also skips a card of the cascade that ran
 * the step, because the step acts on other cascades. `testdata/antigravity_agent_cards_conformance.json` holds this
 * reader and the Worker's to one rule.
 */
export function antigravityAgentCards(step: AntigravityStep): AntigravityAgentCard[] {
  const info = antigravityRenderInfo(step)
  const blocks = Array.isArray(info?.contentBlocks)
    ? info.contentBlocks
    : []
  const ownCascadeId = pickString(pickObject(step.metadata, 'sourceTrajectoryStepInfo'), 'cascadeId')
  const cards: AntigravityAgentCard[] = []
  for (const block of blocks) {
    const agent = isObject(block)
      ? pickObject(block, 'agent')
      : undefined
    const conversationId = pickString(agent, 'conversationId')
    if (conversationId && conversationId !== ownCascadeId) {
      cards.push({
        conversationId,
        title: pickString(agent, 'title').trim(),
      })
    }
  }
  return cards
}
