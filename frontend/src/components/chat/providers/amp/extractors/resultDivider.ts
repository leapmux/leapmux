import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { AMP_LINE_TYPE } from '~/generated/contracts/amp-protocol'
import { isObject, pickNumber, pickString } from '~/lib/jsonPick'

/**
 * An Amp `result` row read into turn-end divider details, or null for another row.
 *
 * Amp prints one `result` for each PROCESS, so the worker writes the same shape itself
 * for every turn that ends inside a process. An error states its reason in `error`.
 * The worker measures the turn and adds `duration_ms`.
 */
export function ampResultDivider(parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  if (!isObject(parsed) || pickString(parsed, 'type') !== AMP_LINE_TYPE.Result)
    return null
  const durationMs = pickNumber(parsed, 'duration_ms')
  if (outcome === 'failed') {
    return {
      durationMs,
      reason: pickString(parsed, 'error'),
    }
  }
  return { durationMs }
}
