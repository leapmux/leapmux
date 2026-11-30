import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { PI_EVENT, PI_ROLE, PI_STOP_REASON } from '~/generated/contracts/pi-protocol'
import { isObject, pickNumber, pickString } from '~/lib/jsonPick'

function lastAssistantMessage(messages: unknown): Record<string, unknown> | null {
  if (!Array.isArray(messages))
    return null
  for (let i = messages.length - 1; i >= 0; i--) {
    const msg = messages[i]
    if (isObject(msg) && pickString(msg, 'role') === PI_ROLE.Assistant)
      return msg
  }
  return null
}

/**
 * Read a Pi agent_end into turn-end divider details from its last assistant message.
 * Return null for every other event.
 *
 * Pi reports no duration. The Worker supplies duration_ms.
 * An absent duration shows no time. A zero duration shows "(0ms)".
 */
export function piResultDivider(parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  if (!isObject(parsed) || pickString(parsed, 'type') !== PI_EVENT.AgentEnd)
    return null

  const durationMs = pickNumber(parsed, 'duration_ms')
  if (outcome === 'interrupted')
    return { durationMs }

  const assistant = lastAssistantMessage(parsed.messages)
  const stopReason = assistant
    ? pickString(assistant, 'stopReason')
    : ''
  if (outcome === 'failed') {
    const errorMessage = assistant
      ? pickString(assistant, 'errorMessage')
      : ''
    return { durationMs, reason: errorMessage }
  }
  return {
    durationMs,
    qualifiers: [stopReason === PI_STOP_REASON.Length && 'length limit'],
  }
}
