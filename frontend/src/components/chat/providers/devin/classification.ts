import { ACP_STOP_REASON } from '~/generated/contracts/acp-protocol'
import { DEVIN_METHOD, DEVIN_STOP_CAUSE } from '~/generated/contracts/devin-protocol'
import { pickObject, pickString } from '~/lib/jsonPick'

/** The stop reasons of the Agent Client Protocol that a cause of Devin equals. */
const STOP_REASON_OF_CAUSE: ReadonlyMap<string, string> = new Map<string, string>([
  [DEVIN_STOP_CAUSE.Complete, ACP_STOP_REASON.EndTurn],
  [DEVIN_STOP_CAUSE.Cancelled, ACP_STOP_REASON.Cancelled],
])

/**
 * The stop reason of a turn that an `agent_stopped` line ends, or undefined for any other frame.
 *
 * Devin starts turns by itself: after a background subagent, for each round of a goal, and for a steer that reached an idle
 * session. The Worker stores the line as the end of such a turn, and as the end of a prompt that failed. Any cause besides
 * the two in the table states a failure, so the divider shows its own word.
 */
export function devinAgentTurnEnd(parent: Record<string, unknown>): string | undefined {
  if (parent.method !== DEVIN_METHOD.AgentStopped)
    return undefined
  const cause = pickString(pickObject(parent, 'params'), 'cause')
  return STOP_REASON_OF_CAUSE.get(cause) ?? cause
}
