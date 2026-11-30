import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { MIMO_EVENT, MIMO_STATUS_TYPE } from '~/generated/contracts/mimo-protocol'
import { pickObject, pickString } from '~/lib/jsonPick'
import { mimoErrorText } from './notification'
import { mimoEvent } from './toolCommon'

/**
 * A MiMo turn end as divider details.
 *
 * The worker persists `session.status` idle for a completed or interrupted turn
 * and `session.error` for a failed or aborted turn. This function returns null
 * for any other row.
 */
export function mimoResultDivider(parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  const event = mimoEvent(parsed)
  if (!event)
    return null
  if (event.type === MIMO_EVENT.SessionStatus) {
    if (pickString(pickObject(event.properties, 'status'), 'type') !== MIMO_STATUS_TYPE.Idle)
      return null
    return {}
  }
  if (event.type === MIMO_EVENT.SessionError) {
    if (outcome === 'failed') {
      const { name, message } = mimoErrorText(event.properties)
      return {
        qualifiers: [name],
        reason: message,
      }
    }
    return {}
  }
  return null
}
