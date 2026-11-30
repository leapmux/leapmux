import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { isObject, pickNumber, pickString, stringArray } from '~/lib/jsonPick'

/**
 * A Qoder `result` row read into turn-end divider details, or null for another
 * row.
 *
 * A failed turn states the CLI's explanation in `errors`. The divider shows
 * it unless the SDK already emitted a synthetic assistant with that explanation.
 *
 * `total_cost_usd` is always 0. The native `result` row states the turn
 * duration in `duration_ms`. The Worker adds no duration.
 */
export function qoderResultDivider(parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  if (!isObject(parsed) || pickString(parsed, 'type') !== 'result')
    return null
  const durationMs = pickNumber(parsed, 'duration_ms')
  if (outcome === 'failed') {
    // `stringArray`, never a cast: `errors` arrives off the wire, and a value
    // that is not a string must not reach the detail as "[object Object]".
    // SDK model usage includes its synthetic assistant when that row already carries the error.
    const hasSyntheticAssistant = isObject(parsed.modelUsage) && isObject(parsed.modelUsage['<synthetic>'])
    const detail = hasSyntheticAssistant
      ? ''
      : stringArray(parsed.errors).join('\n').trim()
    // `detail` must be absent (never '') so the shared renderer skips the block.
    return {
      durationMs,
      ...(detail
        ? { detail }
        : {}),
    }
  }
  return { durationMs }
}
