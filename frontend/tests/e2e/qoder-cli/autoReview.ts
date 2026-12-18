import type { MockModelRule, MockModelToolCall } from '../helpers/mockModelScript'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { escapeRegExp } from '../../../src/lib/regexp'
import { bashToolCall } from '../helpers/providerToolCalls'

/** The policy prefix of Qoder's native LLM classifier in qodercli 1.1.86 and 1.1.111. */
export const QODER_REVIEWER_POLICY = 'You are a security monitor for an autonomous AI coding agent.'

/** Answer Qoder's classifier without consuming an ordinary conversation step. */
export function qoderAutoReviewRule(name: string, shouldBlock: boolean, reason: string): MockModelRule {
  if (!name.trim() || !reason.trim())
    throw new Error('A Qoder reviewer rule requires a name and reason.')
  return {
    name,
    when: { system: `^${escapeRegExp(QODER_REVIEWER_POLICY)}(?:\n|$)` },
    respond: {
      text: JSON.stringify({ shouldBlock, reason }),
    },
  }
}

/**
 * A Qoder Bash call that the Auto mode reviewer decides. Qoder 1.1.111 sends a Bash call in Auto mode to the reviewer
 * only in these cases, and runs any other command with no review:
 *
 * - The call states `risk: true`, which this call does.
 * - The command matches the danger list, such as `rm`, `chmod`, or `git reset`.
 * - A permission rule, a hook, or a safety check asks for the call.
 */
export function qoderReviewedBashCall(id: string, command: string): MockModelToolCall {
  const call = bashToolCall(AgentProvider.QODER, id, command)
  return {
    ...call,
    arguments: { ...call.arguments, risk: true },
  }
}
