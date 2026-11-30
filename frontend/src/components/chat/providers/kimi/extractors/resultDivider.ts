import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { KIMI_CONVERSATION_FIELD, KIMI_CONVERSATION_STATUS, KIMI_CONVERSATION_TURN_KIND } from '~/generated/contracts/kimi-protocol'
import { pickNumber, pickObject, pickString } from '~/lib/jsonPick'
import { kimiConversationRow, kimiTurnIsBlocked } from '../conversation'

/** Read a completed, cancelled or failed native turn into divider details. */
export function kimiResultDivider(parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  const conversation = kimiConversationRow(parsed)
  if (conversation?.kind === 'turn' && (conversation.turn[KIMI_CONVERSATION_FIELD.Kind] !== KIMI_CONVERSATION_TURN_KIND.Agent || kimiTurnIsBlocked(conversation.turn)))
    return null
  if (conversation?.kind === 'turn' && conversation.turn[KIMI_CONVERSATION_FIELD.Status] === KIMI_CONVERSATION_STATUS.Ended) {
    const durationMs = pickNumber(conversation.turn, KIMI_CONVERSATION_FIELD.DurationMS)
    if (outcome === 'failed') {
      return {
        durationMs,
        reason: pickString(pickObject(conversation.turn, KIMI_CONVERSATION_FIELD.Error), 'message'),
      }
    }
    return { durationMs }
  }
  return null
}
