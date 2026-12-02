import type { ToolMetadataEntry } from '../../../model/toolMetadata'
import type { AgentRequest, AgentResult, AgentRun, AgentRunStatus } from '../../../model/tools/agent'
import type { AntigravityStep } from './toolCommon'
import { isObject, pickObject, pickString } from '~/lib/jsonPick'
import { antigravityReportMarkdown } from './report'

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
  const description = pickString(step.args, 'Description').trim()
  return {
    // A workflow with no description is titled by its kind alone, and the title states the kind once.
    description: description || 'Workflow',
    ...(description
      ? { agentType: 'Workflow' }
      : {}),
    prompt: script,
    promptLabel: 'Script',
    promptFormat: 'pre',
    ...(metadata.length > 0
      ? { metadata }
      : {}),
  }
}

/** One agent card of a `run_workflow` step: the cascade ID of the agent and its title. */
interface WorkflowAgentCard {
  conversationId: string
  title: string
}

/**
 * The agent cards of a `run_workflow` step, in the order that the workflow started the agents.
 *
 * The language server states each workflow agent only in a card of the step's render info, which it writes for
 * display. A block of another shape identifies no agent, so the reader skips it, and so is a card of the cascade that
 * ran the workflow, as the Worker skips it. `testdata/antigravity_workflow_agents_conformance.json` holds this reader
 * and the Worker's to one rule.
 */
function workflowAgentCards(step: AntigravityStep): WorkflowAgentCard[] {
  const info = pickObject(pickObject(pickObject(step.raw, 'generic'), 'result'), 'stepRenderInfo')
  const blocks = Array.isArray(info?.contentBlocks)
    ? info.contentBlocks
    : []
  const ownCascadeId = pickString(pickObject(step.metadata, 'sourceTrajectoryStepInfo'), 'cascadeId')
  const cards: WorkflowAgentCard[] = []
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

/** The entry of one agent in a log line: `: <state> (<cascade ID>)`. */
const WORKFLOW_AGENT_ENTRY = /: (\w+) \(([^()\s]+)\)/g

/**
 * Read what the log of a finished workflow states about each agent, by the cascade ID of the agent.
 *
 * A finished step states its log in its result, one line for each agent:
 * `- [agent:self] <title>: <state> (<cascade ID>): <report>`. The title can hold parentheses, and the report can quote
 * the cascade ID of another agent, so a line belongs to the agent whose entry comes first in it. The first line of each
 * agent wins. The log is read once for all the agents.
 *
 * A report that spans lines keeps its first line here. A message that the script logs can span lines too, and no
 * recording shows the line format of such a message, so the reader never reads a later line into a report. The whole
 * text reaches the row as the launch output.
 */
function workflowAgentLogs(log: string, cascadeIds: ReadonlySet<string>): Map<string, WorkflowAgentLog> {
  const logs = new Map<string, WorkflowAgentLog>()
  for (const line of log.split('\n')) {
    if (!line.startsWith('- [agent:'))
      continue
    for (const entry of line.matchAll(WORKFLOW_AGENT_ENTRY)) {
      const cascadeId = entry[2] ?? ''
      if (!cascadeIds.has(cascadeId))
        continue
      if (!logs.has(cascadeId)) {
        const rest = line.slice(entry.index + entry[0].length)
        logs.set(cascadeId, {
          state: entry[1] ?? '',
          report: rest.startsWith(': ')
            ? rest.slice(2).trim()
            : '',
        })
      }
      break
    }
  }
  return logs
}

/**
 * The report that one log line returns, as Markdown.
 *
 * The workflow runtime writes the result that the agent passed to `finish` as JSON: a quoted string for a string
 * schema, and another value for another schema. It reads as the `finish` call reads the same value. Any other text is
 * the runtime's own prose, such as the reason that an agent failed.
 */
function workflowAgentReport(report: string): string {
  if (!report)
    return ''
  let value: unknown
  try {
    value = JSON.parse(report)
  }
  catch {
    // Not JSON: the runtime's own prose, which reads as it stands.
    return report
  }
  return antigravityReportMarkdown(value, report) ?? ''
}

/**
 * The agents that a finished `run_workflow` step launched, one {@link AgentRun} for each agent card.
 *
 * Each run links the registry row of its agent through the agent's cascade. The log in the step's result `text` states
 * how each agent ended and what it reported. An agent that the log does not state, as in a canceled workflow that
 * wrote no log, states no outcome, and its registry row tracks the state. The step's own text stays beside the runs as
 * the launch output: the verdict, the log and what the script printed.
 *
 * It returns undefined for a step with no agent card.
 */
export function antigravityWorkflowResult(step: AntigravityStep, text: string): AgentResult | undefined {
  const cards = workflowAgentCards(step)
  if (cards.length === 0)
    return undefined
  const logs = workflowAgentLogs(text, new Set(cards.map(card => card.conversationId)))
  const agents = cards.map((card): AgentRun => {
    const entry = logs.get(card.conversationId)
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
  return {
    agents,
    ...(text
      ? { launchOutput: text }
      : {}),
  }
}
