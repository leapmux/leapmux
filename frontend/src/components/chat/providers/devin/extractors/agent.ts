import type { AgentRequest, AgentRun } from '../../../model/tools/agent'
import type { ACPToolFacts } from '../../acp/extractors/toolCall'
import { pickBoolean, pickString } from '~/lib/jsonPick'

/** The text of a call whose subagent goes on in the background. */
const BACKGROUND_LAUNCH = 'Background subagent started.'

/**
 * The launch of one `run_subagent`.
 *
 * The Worker keys the task of the subagent by the call, because Devin links the call to its subagent nowhere else.
 */
export function devinAgentRequest(input: Record<string, unknown>, title: string, toolCallId: string): AgentRequest {
  const metadata = [
    {
      label: 'Profile',
      value: pickString(input, 'profile'),
    },
    {
      label: 'Background',
      value: pickBoolean(input, 'is_background') === true
        ? 'Yes'
        : '',
    },
    {
      label: 'Resumes',
      value: pickString(input, 'resume'),
    },
  ].filter(entry => entry.value !== '')
  return {
    description: pickString(input, 'title') || title || 'Devin subagent',
    prompt: pickString(input, 'task'),
    ...(metadata.length > 0
      ? { metadata }
      : {}),
    ...(toolCallId
      ? { registryKey: toolCallId }
      : {}),
  }
}

/** The run that one finished `run_subagent` reports. A background call ends when the subagent starts. */
export function devinAgentRun(facts: ACPToolFacts, request: AgentRequest): AgentRun {
  const run = {
    description: request.description,
    ...(request.registryKey !== undefined
      ? { registryKey: request.registryKey }
      : {}),
    agentId: '',
    metadata: [],
  }
  if (facts.status === 'failed' || facts.status === 'cancelled') {
    return {
      ...run,
      outcome: facts.status === 'failed'
        ? 'failed'
        : 'stopped',
      body: facts.text,
    }
  }
  return facts.text.trim() === BACKGROUND_LAUNCH
    ? {
        ...run,
        outcome: 'running',
        statusLabel: 'running in the background',
        body: '',
      }
    : { ...run, outcome: 'completed', body: facts.text }
}
