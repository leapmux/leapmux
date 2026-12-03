import type { AgentRequest, AgentResult, AgentRun } from '../../../model/tools/agent'
import type { MessageRequest } from '../../../model/tools/message'
import type { AntigravityStep } from './toolCommon'
import { ANTIGRAVITY_SWARM_ACTION, ANTIGRAVITY_TOOL } from '~/generated/contracts/antigravity-protocol'
import { isObject, pickObject, pickString } from '~/lib/jsonPick'
import { antigravityAgentCards } from './agentCards'
import { antigravityToolName } from './toolCommon'

/** Whether the step acts on a native swarm through the `swarm` tool: it titles the swarm, or adds or kills a worker. */
export function antigravityRunsSwarm(step: AntigravityStep): boolean {
  return antigravityToolName(step) === ANTIGRAVITY_TOOL.Swarm
}

/** The action of a swarm step, such as `add`, or an empty string for arguments that state none. */
function swarmAction(step: AntigravityStep): string {
  return pickString(step.args, 'action').trim()
}

/**
 * The title that the language server renders for a finished swarm step: its title prefix, a space, and the texts of
 * its title parts, such as `Spawned worker @prober`. A step with no render info has no title.
 */
function swarmRenderTitle(step: AntigravityStep): string {
  const info = pickObject(pickObject(pickObject(step.raw, 'generic'), 'result'), 'stepRenderInfo')
  const parts = Array.isArray(info?.titleParts)
    ? info.titleParts
    : []
  const text = parts.map(part => isObject(part)
    ? pickString(part, 'text')
    : '').join('').trim()
  return [
    pickString(info, 'titlePrefix').trim(),
    text,
  ].filter(Boolean).join(' ')
}

/**
 * The launch that a swarm step states. The language server's own title states what the step did, and an `add` states
 * the brief that the worker receives. A step that the language server has not rendered yet is titled by its action.
 */
export function antigravitySwarmRequest(step: AntigravityStep): AgentRequest {
  const action = swarmAction(step)
  const rendered = swarmRenderTitle(step)
  const brief = action === ANTIGRAVITY_SWARM_ACTION.Add
    ? pickString(step.args, 'brief').trim()
    : ''
  return {
    // A title of the fallback states the kind already, so the kind is stated once.
    description: rendered || (action
      ? `Swarm ${action}`
      : 'Swarm'),
    ...(rendered
      ? { agentType: 'Swarm' }
      : {}),
    prompt: brief,
    ...(brief
      ? { promptLabel: 'Brief' }
      : {}),
  }
}

/**
 * The workers that a finished swarm step states, one {@link AgentRun} for each agent card, linked to the worker's
 * registry row through its cascade, so each card opens the worker's tab.
 *
 * An `add` states no outcome, because the worker's row tracks it. A `kill` states each worker as stopped. A step with no
 * card, such as a `title` or a `status`, returns undefined and keeps its native text. `failureText` is the text of a
 * step that failed, which stays beside the runs; a step that did not fail passes an empty string, because its text
 * only repeats the cards.
 */
export function antigravitySwarmResult(step: AntigravityStep, failureText: string): AgentResult | undefined {
  const cards = antigravityAgentCards(step)
  if (cards.length === 0)
    return undefined
  const killed = swarmAction(step) === ANTIGRAVITY_SWARM_ACTION.Kill
  const agents = cards.map((card): AgentRun => ({
    description: card.title,
    registryKey: card.conversationId,
    agentId: card.conversationId,
    ...(killed
      ? { statusLabel: 'killed' }
      : {}),
    outcome: killed
      ? 'stopped'
      : 'unknown',
    metadata: [],
    body: '',
  }))
  return {
    agents,
    ...(failureText
      ? { launchOutput: failureText }
      : {}),
  }
}

/** A post to a swarm's board: its text, and its channel as `#<channel>` when the post states one. */
export function antigravityPostMessageRequest(args: Record<string, unknown>): MessageRequest {
  const channel = pickString(args, 'channel').trim().replace(/^#+/, '')
  return {
    ...(channel
      ? { to: `#${channel}` }
      : {}),
    text: pickString(args, 'text'),
  }
}
