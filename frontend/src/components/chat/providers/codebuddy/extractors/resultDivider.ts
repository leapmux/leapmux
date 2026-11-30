import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { isObject, pickNumber, pickString } from '~/lib/jsonPick'

/**
 * A CodeBuddy `result` row read into turn-end divider details, or null for another
 * row.
 *
 * CodeBuddy reports an aborted turn as `subtype:"success"` with `is_error:false`
 * and an empty result, and its `total_cost_usd` is always 0. The native `result`
 * row states the turn duration in `duration_ms`. The Worker adds no duration.
 */
export function codebuddyResultDivider(parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  if (!isObject(parsed) || pickString(parsed, 'type') !== 'result')
    return null
  const durationMs = pickNumber(parsed, 'duration_ms')
  if (outcome === 'failed') {
    const firstError = parsed.is_error === true && Array.isArray(parsed.errors)
      ? parsed.errors[0]
      : undefined
    const reason = typeof firstError === 'string'
      ? firstError.trim()
      : ''
    return { durationMs, reason }
  }
  return { durationMs }
}
