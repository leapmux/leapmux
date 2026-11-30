import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { CLINE_EVENT, CLINE_RUN_REASON } from '~/generated/contracts/cline-protocol'
import { isObject, pickNumber, pickObject, pickString } from '~/lib/jsonPick'
import { CLINE_FIELD, clineEnvelope } from '../protocol'

/** The words of a run's reason that the outcome states no word for. */
const REASON_QUALIFIERS: ReadonlyMap<string, string> = new Map([
  [CLINE_RUN_REASON.MaxIterations, 'iteration limit'],
  [CLINE_RUN_REASON.MistakeLimit, 'mistake limit'],
])

/** Whether one event ends a run. */
export function clineEndsRun(event: string): boolean {
  return event === CLINE_EVENT.RunCompleted || event === CLINE_EVENT.RunFailed || event === CLINE_EVENT.RunAborted
}

/**
 * The end event of a run, read into turn-end divider details, or null for another row.
 *
 * Cline ends a run with `run.completed`, `run.failed` or `run.aborted`, and each
 * states its `reason`; a failure states its `error`. The worker keeps the result's
 * text and usage, and adds the turn's duration as `duration_ms`.
 */
export function clineResultDivider(parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  const envelope = clineEnvelope(parsed)
  if (!envelope || !clineEndsRun(envelope.event))
    return null
  const durationMs = pickNumber(isObject(parsed)
    ? parsed
    : undefined, 'duration_ms')
  if (outcome === 'interrupted')
    return { durationMs }
  const reason = pickString(envelope.payload, CLINE_FIELD.Reason)
  const qualifier = REASON_QUALIFIERS.get(reason)
  if (outcome === 'failed') {
    const error = pickString(envelope.payload, CLINE_FIELD.Error) || pickString(pickObject(envelope.payload, CLINE_FIELD.Result), CLINE_FIELD.Text)
    return {
      durationMs,
      qualifiers: [qualifier],
      reason: error,
    }
  }
  return {
    durationMs,
    qualifiers: [qualifier],
  }
}
