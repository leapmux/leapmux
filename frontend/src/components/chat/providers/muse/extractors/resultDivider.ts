import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { MUSE_METHOD, MUSE_TURN_OUTCOME } from '~/generated/contracts/muse-protocol'
import { isObject, pickNumber, pickObject, pickString } from '~/lib/jsonPick'

export function museResultDivider(payload: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  if (!isObject(payload) || payload.method !== MUSE_METHOD.TurnCompleted)
    return null
  const params = pickObject(payload, 'params')
  const nativeOutcome = pickString(params, 'terminal')
  const durationMs = pickNumber(params, 'durationMs')
  const reason = pickString(pickObject(params, 'error'), 'message') || pickString(params, 'reason')
  if (outcome === 'ended') {
    return {
      durationMs,
      reason: nativeOutcome === MUSE_TURN_OUTCOME.Completed
        ? reason
        : `Unknown Muse outcome: ${nativeOutcome}`,
    }
  }
  return { durationMs, reason }
}
