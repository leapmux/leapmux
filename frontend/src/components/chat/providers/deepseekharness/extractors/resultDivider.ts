import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { DEEPSEEK_HARNESS_EVENT } from '~/generated/contracts/deepseek-harness-protocol'
import { MESSAGE_METADATA_FIELD } from '~/generated/contracts/worker-vocab'
import { isObject, pickNumber, pickObject, pickString } from '~/lib/jsonPick'
import { deepseekHarnessEventData } from '../protocol'

/**
 * A DeepSeek Harness `turn/end` session event read into turn-end divider details, or null for another row.
 *
 * The native event states no duration. The Worker measures each turn from the times of its native start and end
 * events, and adds the duration to the turn end as its own metadata, which the reader merges into the event.
 */
export function deepseekHarnessResultDivider(parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  const data = deepseekHarnessEventData(parsed, DEEPSEEK_HARNESS_EVENT.TurnEnd)
  if (!data)
    return null
  const reason = pickObject(data, 'reason')
  const kind = pickString(reason, 'kind')
  const durationMs = pickNumber(isObject(parsed)
    ? parsed
    : undefined, MESSAGE_METADATA_FIELD.DurationMs)
  if (outcome === 'interrupted')
    return { durationMs }
  if (outcome === 'failed') {
    return {
      durationMs,
      reason: pickString(pickObject(reason, 'error'), 'message') || kind || 'Native turn failed',
    }
  }
  return {
    durationMs,
    qualifiers: [kind === 'max-tokens' && 'token limit'],
  }
}
