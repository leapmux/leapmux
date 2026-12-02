import type { ToolMetadataEntry } from '../../../model/toolMetadata'
import type { AgentRequest, AgentResult, AgentRun, AgentRunStatus } from '../../../model/tools/agent'
import type { AntigravityStep } from './toolCommon'
import { isObject, pickObject, pickString } from '~/lib/jsonPick'

/**
 * The launch that a `run_workflow` step states: its goal, and the script that it runs.
 *
 * The script is inline (`Script`) or a file (`ScriptPath`). It is Python, so it reads as preformatted text.
 */
export function antigravityWorkflowRequest(step: AntigravityStep): AgentRequest {
  const script = pickString(step.args, 'Script')
  const scriptPath = pickString(step.args, 'ScriptPath')
  const cwd = pickString(step.args, 'Cwd')
  const metadata: ToolMetadataEntry[] = []
  if (!script && scriptPath)
    metadata.push({ label: 'Script file', value: scriptPath, path: true })
  if (cwd)
    metadata.push({ label: 'Working directory', value: cwd, path: true })
  return {
    description: pickString(step.args, 'Description').trim() || 'Workflow',
    agentType: 'workflow',
    prompt: script,
    promptLabel: 'Script',
    promptFormat: 'pre',
    ...(metadata.length > 0
      ? { metadata }
      : {}),
  }
}

/** One agent card of a `run_workflow` step: the cascade of the agent and its title. */
interface WorkflowAgentCard {
  conversationId: string
  title: string
}

/**
 * The agent cards of a `run_workflow` step, in the order that the workflow started the agents.
 *
 * The language server states each workflow agent only in a card of the step's render info, which it writes for
 * display. A block of another shape names no agent, so the reader skips it.
 */
function workflowAgentCards(step: AntigravityStep): WorkflowAgentCard[] {
  const info = pickObject(pickObject(pickObject(step.raw, 'generic'), 'result'), 'stepRenderInfo')
  const blocks = Array.isArray(info?.contentBlocks)
    ? info.contentBlocks
    : []
  const cards: WorkflowAgentCard[] = []
  for (const block of blocks) {
    const agent = isObject(block)
      ? pickObject(block, 'agent')
      : undefined
    const conversationId = pickString(agent, 'conversationId')
    if (conversationId) {
      cards.push({
        conversationId,
        title: pickString(agent, 'title').trim(),
      })
    }
  }
  return cards
}

/**
 * How one log line states the state of an agent, in the words of the workflow runtime.
 *
 * A Map, because the key is a word off the wire: an object literal would answer an `Object.prototype` member such as
 * `constructor` with an inherited function.
 */
const WORKFLOW_AGENT_OUTCOMES: ReadonlyMap<string, AgentRunStatus> = new Map<string, AgentRunStatus>([
  ['done', 'completed'],
  ['error', 'failed'],
  ['running', 'running'],
  ['canceled', 'stopped'],
  ['cancelled', 'stopped'],
])

/** What the log of a workflow states about one agent. */
interface WorkflowAgentLog {
  state: string
  report: string
}

/**
 * Read what the log of a finished workflow states about the agent of the cascade `conversationId`.
 *
 * A finished step states its log in its result, one line for each agent:
 * `- [agent:self] <title>: <state> (<conversation>): <report>`. The title can hold parentheses, so the line is found by
 * the conversation, which no title holds.
 */
function workflowAgentLog(log: string, conversationId: string): WorkflowAgentLog | undefined {
  const marker = ` (${conversationId})`
  for (const line of log.split('\n')) {
    const at = line.indexOf(marker)
    if (at < 0)
      continue
    const state = /(\w+)$/.exec(line.slice(0, at))?.[1] ?? ''
    const rest = line.slice(at + marker.length)
    return {
      state,
      report: rest.startsWith(': ')
        ? rest.slice(2).trim()
        : '',
    }
  }
  return undefined
}

/**
 * The report that one log line returns, as Markdown.
 *
 * The workflow runtime writes the result that the agent passed to `finish` as JSON: a quoted string for a string
 * schema, and an object or an array for another schema. Any other text is the runtime's own prose, such as the reason
 * that an agent failed.
 */
function workflowAgentReport(report: string): string {
  if (!report)
    return ''
  try {
    const value: unknown = JSON.parse(report)
    if (typeof value === 'string')
      return value
    if (value !== null && typeof value === 'object')
      return `\`\`\`json\n${JSON.stringify(value, null, 2)}\n\`\`\``
  }
  catch {
    // Not JSON: the runtime's own prose, which reads as it stands.
  }
  return report
}

/**
 * The agents that a finished `run_workflow` step launched, one {@link AgentRun} for each agent card.
 *
 * Each run links the registry row of its agent through the agent's cascade. The log in the step's result states how
 * each agent ended and what it reported. An agent that the log does not state, as in a canceled workflow that wrote no
 * log, states no outcome, and its registry row tracks the state.
 *
 * It returns undefined for a step with no agent card.
 */
export function antigravityWorkflowResult(step: AntigravityStep, log: string): AgentResult | undefined {
  const cards = workflowAgentCards(step)
  if (cards.length === 0)
    return undefined
  const agents = cards.map((card): AgentRun => {
    const entry = workflowAgentLog(log, card.conversationId)
    const outcome = entry
      ? WORKFLOW_AGENT_OUTCOMES.get(entry.state.toLowerCase()) ?? 'unknown'
      : 'unknown'
    return {
      description: card.title,
      registryKey: card.conversationId,
      agentId: card.conversationId,
      ...(entry && outcome === 'unknown' && entry.state
        ? { statusLabel: entry.state }
        : {}),
      outcome,
      metadata: [],
      body: workflowAgentReport(entry?.report ?? ''),
    }
  })
  return { agents }
}
