import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { COMMAND_CODE_METHOD } from '~/generated/contracts/commandcode-protocol'
import { MESSAGE_METADATA_FIELD } from '~/generated/contracts/worker-vocab'
import { isObject, pickNumber, pickObject, pickString } from '~/lib/jsonPick'
import { commandCodeError } from '../protocol'

/**
 * A Command Code `turn/completed` row read into turn-end divider details, or null for another row.
 *
 * The native frame states no duration. The Worker measures each turn and adds the duration to the turn end as its own
 * metadata, which the reader merges into the frame.
 */
export function commandCodeResultDivider(parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  if (!isObject(parsed) || parsed.method !== COMMAND_CODE_METHOD.TurnCompleted)
    return null
  const params = pickObject(parsed, 'params')
  const reason = pickString(params, 'stopReason')
  const durationMs = pickNumber(parsed, MESSAGE_METADATA_FIELD.DurationMs)
  if (outcome === 'interrupted')
    return { durationMs }
  if (outcome === 'failed') {
    return {
      durationMs,
      reason: commandCodeError(params?.error),
    }
  }
  return {
    durationMs,
    qualifiers: [reason === 'max_turns' && 'turn limit'],
  }
}
