import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { CODEWHALE_EVENT, CODEWHALE_TURN_FIELD, CODEWHALE_TURN_STATUS } from '~/generated/contracts/codewhale-protocol'
import { pickNumber, pickObject, pickString } from '~/lib/jsonPick'
import { codewhaleEnvelope } from './toolCommon'

const KNOWN_CODEWHALE_TURN_STATUSES: ReadonlySet<string> = new Set([
  CODEWHALE_TURN_STATUS.Completed,
  CODEWHALE_TURN_STATUS.Interrupted,
  CODEWHALE_TURN_STATUS.Canceled,
  CODEWHALE_TURN_STATUS.Failed,
])

/**
 * A Codewhale turn end as divider details.
 *
 * `turn.completed` is the one event that ends a turn, and its turn record states how
 * the turn ended: `completed`, `failed`, `interrupted` or `canceled`. A failed turn
 * states its reason in `error`. Returns null for any other row, and for a status this
 * build does not know, so the caller draws the raw frame rather than a guess.
 */
export function codewhaleResultDivider(parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  const envelope = codewhaleEnvelope(parsed)
  if (!envelope || envelope.event !== CODEWHALE_EVENT.TurnCompleted)
    return null
  const turn = pickObject(envelope.payload, CODEWHALE_TURN_FIELD.Turn)
  const status = pickString(turn, CODEWHALE_TURN_FIELD.Status)
  if (!KNOWN_CODEWHALE_TURN_STATUSES.has(status))
    return null
  const durationMs = pickNumber(turn, CODEWHALE_TURN_FIELD.DurationMs)
  if (outcome === 'failed') {
    const error = pickString(turn, CODEWHALE_TURN_FIELD.Error).trim()
    // A long error states itself in the detail block, so a provider response body
    // does not stretch the rule.
    const [head = '', ...rest] = error.split('\n')
    const detail = rest.join('\n').trim()
    return {
      durationMs,
      reason: head,
      ...(detail
        ? { detail }
        : {}),
    }
  }
  return { durationMs }
}
