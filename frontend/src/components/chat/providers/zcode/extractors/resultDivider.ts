import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { ZCODE_EVENT, ZCODE_FAILED_RESULT, ZCODE_RESULT } from '~/generated/contracts/zcode-protocol'
import { pickNumber, pickObject, pickString } from '~/lib/jsonPick'
import { zcodeRecoveryEvidence } from './recoveryEvidence'
import { zcodeEnvelope } from './toolCommon'

/**
 * Reason text for each ZCode failed `resultType`.
 *
 * Each states a limit the turn reached rather than an error it hit, which is why
 * the reason reads as a sentence: the reader must know what to raise.
 */
const ZCODE_FAILED_RESULT_REASONS: ReadonlyMap<string, string> = new Map([
  [ZCODE_RESULT.ErrorMaxTurns, 'reached the turn limit'],
  [ZCODE_RESULT.ErrorMaxToolCalls, 'reached the tool-call limit'],
  [ZCODE_RESULT.ErrorMaxBudget, 'reached the budget limit'],
  [ZCODE_RESULT.ErrorDuringExecution, 'stopped during execution'],
])

/**
 * A ZCode turn end as divider details.
 *
 * The two ends carry different shapes: `turn.completed` states a `resultType` and a
 * millisecond `duration`, while `turn.failed` states an `error` object. Returns null
 * for any other row so the caller falls back to the raw-JSON renderer.
 */
export function zcodeResultDivider(parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  if (zcodeRecoveryEvidence(parsed))
    return {}
  const envelope = zcodeEnvelope(parsed)
  if (!envelope)
    return null
  const payload = envelope.payload

  if (envelope.type === ZCODE_EVENT.TurnCompleted) {
    const durationMs = pickNumber(payload, 'duration')
    const resultType = pickString(payload, 'resultType')
    if (outcome === 'failed' && ZCODE_FAILED_RESULT.has(resultType)) {
      const reason = ZCODE_FAILED_RESULT_REASONS.get(resultType)
      return {
        durationMs,
        ...(reason
          ? { reason }
          : {}),
      }
    }
    return { durationMs }
  }

  if (envelope.type === ZCODE_EVENT.TurnFailed) {
    if (outcome === 'interrupted')
      return {}
    const error = pickObject(payload, 'error')
    const message = pickString(error, 'message')
    const code = pickString(error, 'code') || pickString(error, 'type')
    const detail = pickString(error, 'detail')
    return {
      qualifiers: [code],
      reason: message,
      // `detail` is the app-server's long-form explanation (a provider response body,
      // a stack). It goes in the detail block rather than the label so a multi-line
      // value does not stretch the rule.
      ...(detail
        ? { detail }
        : {}),
    }
  }

  return null
}
