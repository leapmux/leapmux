import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { LETTA_DELTA_FIELD, LETTA_MESSAGE } from '~/generated/contracts/letta-protocol'
import { isObject, pickString } from '~/lib/jsonPick'
import { lettaErrorWords } from './notification'

/**
 * The turn-end divider details of a Letta Code turn.
 *
 * Letta ends a turn with `turn_finished`. The Worker records how the turn ended in the
 * row's completion column; for a failed turn, this reads the error lines from the frame.
 */
export function lettaResultDivider(parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  // The wire discriminator is `type`, not `kind`, on every protocol_v2
  // message. A `turn_finished` read from `kind` is not recognized and the turn
  // end draws nothing.
  if (!isObject(parsed) || pickString(parsed, 'type') !== LETTA_MESSAGE.TurnFinished)
    return null
  if (outcome === 'failed') {
    const [head, ...lines] = lettaErrorWords(pickString(parsed, LETTA_DELTA_FIELD.Error)).split('\n')
    const detail = lines.join('\n').trim()
    return {
      ...(head
        ? { reason: head }
        : {}),
      ...(detail
        ? { detail }
        : {}),
    }
  }
  return {}
}
