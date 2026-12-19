import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { HERMES_EVENT } from '~/generated/contracts/hermes-protocol'
import { MESSAGE_METADATA_FIELD } from '~/generated/contracts/worker-vocab'
import { isObject, pickNumber, pickString } from '~/lib/jsonPick'
import { hermesEventPayload } from '../protocol'

/**
 * The end of a turn, or of a subagent's whole run, read into the details of the
 * turn-end divider. The Worker measures the duration and merges it into the event.
 *
 * Hermes words a failure for its user in `text`, with the cause and the next step, and
 * gives a short word for the kind of failure. A subagent states its failure in `error`,
 * or in its summary.
 */
export function hermesResultDivider(parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  const payload = hermesEventPayload(parsed, HERMES_EVENT.MessageComplete)
    ?? hermesEventPayload(parsed, HERMES_EVENT.SubagentComplete)
  if (!payload)
    return null
  const durationMs = pickNumber(isObject(parsed)
    ? parsed
    : undefined, MESSAGE_METADATA_FIELD.DurationMs)
  if (outcome !== 'failed')
    return { durationMs }
  const detail = (pickString(payload, 'error') || pickString(payload, 'text') || pickString(payload, 'summary')).trim()
  return {
    durationMs,
    qualifiers: [
      pickString(payload, 'failure_reason'),
    ],
    ...(detail
      ? { detail }
      : {}),
  }
}
