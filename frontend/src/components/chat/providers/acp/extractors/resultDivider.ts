import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { ACP_STOP_REASON } from '~/generated/contracts/acp-protocol'
import { isObject, pickString } from '~/lib/jsonPick'
import { unwrapACPResult } from '../resultWrapper'

/**
 * ACP result_divider details (turn completion). Null for a non-object message.
 *
 * The turn fields come through the shared unwrap, so this reads a native result
 * envelope and a flat answer the same way. The classifier reads `stopReason`
 * through that same unwrap, which keeps the two from disagreeing about which
 * object holds it.
 */
export function acpResultDivider(parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  const result = unwrapACPResult(parsed)
  if (!result)
    return null
  // pickString (not a raw cast) so a non-string stopReason degrades to '' rather
  // than coercing a number/object into the label; matches the other hooks.
  return acpStopReasonDivider(pickString(result, 'stopReason'), outcome)
}

/**
 * The divider details of a turn that ended for `reason`, in the protocol's stop-reason words.
 *
 * A provider that ends a turn it started by itself with a frame of its own states
 * the same words there, so its divider reads the same as the divider of a prompt.
 */
export function acpStopReasonDivider(reason: string, outcome: TurnOutcome): TurnEndDetails {
  if (outcome === 'ended' && reason && reason !== ACP_STOP_REASON.EndTurn && reason !== ACP_STOP_REASON.Cancelled) {
    return {
      qualifiers: [reason],
    }
  }
  return {}
}

/**
 * The `extractDivider` hook of one provider.
 *
 * A provider that ends a turn it started by itself with a frame of its own reads
 * that frame's stop reason; every other frame is the protocol's prompt response.
 */
export function acpDividerReader(agentTurnEnd?: (parent: Record<string, unknown>) => string | undefined) {
  return (parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null => {
    const reason = agentTurnEnd && isObject(parsed)
      ? agentTurnEnd(parsed)
      : undefined
    return reason !== undefined
      ? acpStopReasonDivider(reason, outcome)
      : acpResultDivider(parsed, outcome)
  }
}
