import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { DROID_NOTIFICATION, DROID_NOTIFICATION_FIELD } from '~/generated/contracts/droid-protocol'
import { isObject, pickString } from '~/lib/jsonPick'

/**
 * The turn-end divider details of a Factory Droid turn.
 *
 * Droid ends a turn with `agent_turn_completed`. The Worker records the outcome in the
 * row's completion column, and the frame carries no extra details to show on the divider.
 */
export function droidResultDivider(parsed: unknown, _outcome: TurnOutcome): TurnEndDetails | null {
  if (!isObject(parsed) || pickString(parsed, DROID_NOTIFICATION_FIELD.Type) !== DROID_NOTIFICATION.AgentTurnCompleted)
    return null
  return {}
}
